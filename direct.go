package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"time"
)

const stunEndpoint = "stun:stun.cloudflare.com:3478"

var sessions = make(chan struct{}, 64)
var chunks = make(chan struct{}, 6)

type requestBlock struct {
	Path       string
	Start, End int64
	ID         int
	Job        string
	Auth       string
	Compress   bool
}
type blockReply struct {
	ID           int
	Range, Codec string
	Length       int
	Error        bool
}

func (p *publication) indicate(route, codec string) {
	if codec == "" {
		codec = "Original"
	} else {
		codec = "Zstandard"
	}
	v := route + " · " + codec
	prev := p.latest.Swap(&v)
	if prev == nil || !strings.HasPrefix(*prev, route+" · ") {
		writeLog("ROUTE", p.Name, route)
	}
	if prev != nil && *prev != v {
		p.switches.Add(1)
	}
}
func (p *publication) block(ctx context.Context, q requestBlock, route string) (blockReply, []byte) {
	fail := blockReply{ID: q.ID, Error: true}
	if p.stopped.Load() || q.Start < 0 || q.Start >= 1<<40 || q.End < q.Start || q.Start/chunkSize != q.End/chunkSize || len(q.Job) > 50 {
		return fail, nil
	}
	if q.Path != "data" {
		i, e := strconv.Atoi(strings.TrimPrefix(q.Path, "file/"))
		if e != nil || i < 0 || q.Path != "file/"+strconv.Itoa(i) {
			return fail, nil
		}
	}
	select {
	case chunks <- struct{}{}:
		defer func() { <-chunks }()
	case <-ctx.Done():
		return fail, nil
	}
	r, _ := http.NewRequestWithContext(ctx, "GET", "https://local/"+p.Key+"/"+q.Path, nil)
	r.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", q.Start, q.End))
	if q.Compress {
		r.Header.Set("X-Magis-Accept", "zstd")
	}
	if q.Job != "" {
		r.Header.Set("X-Magis-Job", q.Job)
	}
	w := httptest.NewRecorder()
	w.Body.Grow(int(q.End-q.Start+1) + bytes.MinRead) // one buffer instead of a growing one
	began := time.Now()
	p.handler.ServeHTTP(guarded{true, w, p, nil}, r)
	if !q.Compress && w.Code == 206 {
		p.measure(w.Body.Len(), w.Body.Len(), time.Since(began), 0)
	}
	codec := w.Header().Get("X-Magis-Codec")
	rng := w.Header().Get("Content-Range")
	if codec == "zstd" && w.Code == 200 {
		rng = w.Header().Get("X-Magis-Range")
	} else if w.Code != 206 {
		return fail, nil
	}
	if p.stopped.Load() || w.Body.Len() > chunkSize {
		return fail, nil
	}
	p.indicate(route, codec)
	return blockReply{q.ID, rng, codec, w.Body.Len(), false}, w.Body.Bytes()
}
func (p *publication) endSession() { p.direct.Add(-1); <-sessions }
func (p *publication) signal(w http.ResponseWriter, r *http.Request, kind string) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != "POST" || r.Header.Get("X-Magis-Direct") != "1" {
		http.Error(w, "Method", 405)
		return
	}
	if p.direct.Load() >= 48 {
		http.Error(w, "Busy", 503)
		return
	}
	select {
	case sessions <- struct{}{}:
		p.direct.Add(1)
	default:
		http.Error(w, "Busy", 503)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	var response any
	var err error
	if kind == "tsquic" {
		response, err = p.tailnetAnswer()
	} else if kind == "rtc" {
		response, err = p.webAnswer(ctx, json.NewDecoder(r.Body))
	} else {
		response, err = p.quicAnswer(ctx, json.NewDecoder(r.Body))
	}
	if err != nil {
		p.endSession()
		http.Error(w, "Direct unavailable", 503)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}
