package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

func TestNativeProgressLive(t *testing.T) {
	data := make([]byte, chunkSize+1234)
	rand.Read(data)
	path := t.TempDir() + "/game.pak"
	if e := os.WriteFile(path, data, 0600); e != nil {
		t.Fatal(e)
	}
	info, _ := os.Stat(path)
	prev, v, prevTracker := blockHashes, currentZip, tracker
	defer func() { blockHashes, currentZip, tracker = prev, v, prevTracker }()
	currentZip = nil
	tracker = &activity{}
	blockHashes = []string{fmt.Sprintf("%x", sha256.Sum256(data[:chunkSize])), fmt.Sprintf("%x", sha256.Sum256(data[chunkSize:]))}
	h := downloadTest(path, "sample", info, fmt.Sprintf("%x", sha256.Sum256(data)))
	var slow atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sample/data" && r.Header.Get("Range") == "bytes=8388608-8389841" {
			slow.Store(true)
			time.Sleep(2300 * time.Millisecond)
		}
		h.ServeHTTP(w, r)
	}))
	defer srv.Close()
	old := http.DefaultTransport
	http.DefaultTransport = srv.Client().Transport
	defer func() { http.DefaultTransport = old }()
	out := t.TempDir()
	ch := make(chan error, 1)
	go func() { ch <- nativeReceive(context.Background(), srv.URL+"/sample/", out) }()
	var live bool
	for i := 0; i < 40; i++ {
		var state State
		state.Link = "link"
		tracker.snapshot(&state)
		if slow.Load() && state.Users == 1 && state.Report.Phase == "Downloading" && state.Report.Done == chunkSize {
			live = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if e := <-ch; e != nil {
		t.Fatal(e)
	}
	var state State
	state.Link = "link"
	tracker.snapshot(&state)
	if !live || state.Users != 0 || state.Report.Phase != "Completed" || state.Report.Done != int64(len(data)) {
		t.Fatal(live, state.Report, state.Users)
	}
	got, _ := os.ReadFile(out + "/game.pak")
	if !bytes.Equal(got, data) {
		t.Fatal("content mismatch")
	}
}
func TestNoStagedBytes(t *testing.T) {
	w := httptest.NewRecorder()
	p := &publication{}
	prev := sent.Load()
	defer sent.Store(prev)
	m := meter{guarded{true, w, p, nil}}
	m.Write([]byte("staged"))
	if sent.Load() != prev {
		t.Fatal("counted staged bytes")
	}
	m = meter{guarded{false, w, p, nil}}
	m.Write([]byte("live"))
	if sent.Load() != prev+4 {
		t.Fatal("live bytes not counted")
	}
}
