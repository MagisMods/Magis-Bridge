package main

import (
	"compress/flate"
	"context"
	"encoding/json"
	"errors"
	"github.com/klauspost/compress/zstd"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var estimating = make(chan struct{}, 1)

type projection struct{ Direct, Zip, Zstd, Store, Files, Sample int64 }

func estimate(w http.ResponseWriter, r *http.Request) {
	select {
	case estimating <- struct{}{}:
		defer func() { <-estimating }()
	default:
		http.Error(w, "An estimate is already running.", 409)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	path := r.FormValue("src")
	if !filepath.IsAbs(path) {
		http.Error(w, "Choose a file or folder first.", 400)
		return
	}
	p, e := project(ctx, path)
	if e != nil {
		http.Error(w, "Could not estimate this selection. Check access, links and scan time.", 400)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(p)
}
func project(ctx context.Context, path string) (projection, error) {
	var p projection
	type sample struct {
		path string
		size int64
	}
	var choices [16]sample
	var weights [16]int64
	var entries, zipHeaders, tarHeaders int64
	e := filepath.WalkDir(path, func(name string, d os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		i, e := d.Info()
		if e != nil {
			return e
		}
		entries++
		rel, _ := filepath.Rel(filepath.Dir(path), name)
		zipHeaders += int64(110 + 2*len(rel))
		tarHeaders += 512
		if i.IsDir() {
			return nil
		}
		if !i.Mode().IsRegular() {
			return errors.New("special file")
		}
		p.Files++
		n := i.Size()
		p.Direct += n
		tarHeaders += (512 - n%512) % 512
		if n == 0 {
			return nil
		}
		k := 0
		for k < 7 && n > int64(4096)<<(2*k) {
			k++
		}
		if strings.Contains("|.mp4|.mkv|.mov|.zip|.7z|.rar|.jpg|.jpeg|.png|.webp|.mp3|.flac|.gz|.zst|", "|"+strings.ToLower(filepath.Ext(name))+"|") {
			k += 8
		}
		weights[k] += n
		if n > choices[k].size {
			choices[k] = sample{name, n}
		}
		return nil
	})
	if e != nil {
		return p, e
	}
	enc, e := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithEncoderLevel(zstd.SpeedFastest))
	if e != nil {
		return p, e
	}
	defer enc.Close()
	p.Store = p.Direct + zipHeaders + 22
	p.Zip = zipHeaders + 22
	p.Zstd = 64 + (tarHeaders+1024)/10
	for k, c := range choices {
		if c.size == 0 {
			continue
		}
		if ctx.Err() != nil {
			return p, ctx.Err()
		}
		f, e := os.Open(c.path)
		if e != nil {
			return p, e
		}
		n := min(int64(256<<10), c.size)
		data := make([]byte, n)
		_, e = f.ReadAt(data, (c.size-n)/2)
		f.Close()
		if e != nil {
			return p, e
		}
		p.Sample += n
		packed := enc.EncodeAll(data, nil)
		p.Zstd += int64(float64(weights[k]) * float64(len(packed)) / float64(n))
		if k >= 8 {
			p.Zip += weights[k]
			continue
		}
		var count byteCount
		z, _ := flate.NewWriter(&count, flate.BestSpeed)
		z.Write(data)
		z.Close()
		p.Zip += int64(float64(weights[k]) * float64(count) / float64(n))
	}
	return p, nil
}

type byteCount int64

func (c *byteCount) Write(b []byte) (int, error) { *c += byteCount(len(b)); return len(b), nil }

var _ io.Writer = (*byteCount)(nil)

var diskAvailable = func(string) (uint64, bool) { return 0, false }
