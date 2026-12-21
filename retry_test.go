package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

func TestRouteRefresh(t *testing.T) {
	old := retryPeriod
	retryPeriod = 30 * time.Millisecond
	testAdapter = &loopAdapter{}
	defer func() { testAdapter = nil; retryPeriod = old }()
	data := bytes.Repeat([]byte("test"), 65536)
	path := t.TempDir() + "/game.bin"
	os.WriteFile(path, data, 0600)
	info, _ := os.Stat(path)
	key := token()
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	p := &publication{savedShare: savedShare{Key: key}, handler: downloadTest(path, key, info, hash)}
	links[key] = p
	defer delete(links, key)
	var count atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/"+key+"/quic" && count.Add(1) <= 6 {
			http.Error(w, "blocked", 503)
			return
		}
		routeShare(w, r)
	}))
	defer srv.Close()
	orig := http.DefaultTransport
	http.DefaultTransport = srv.Client().Transport
	defer func() { http.DefaultTransport = orig }()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	r := &route{}
	client := &http.Client{Transport: r, Timeout: 5 * time.Second}
	base := srv.URL + "/" + key + "/"
	r.start(ctx, client, base)
	defer r.stop()
	check := func() {
		req, _ := http.NewRequestWithContext(ctx, "GET", base+"data", nil)
		req.Header.Set("Range", fmt.Sprintf("bytes=0-%d", len(data)-1))
		res, e := client.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		b, e := io.ReadAll(res.Body)
		if e != nil || !bytes.Equal(b, data) {
			t.Fatal("block mismatch", e)
		}
	}
	check()
	for {
		nativeJob.Lock()
		s := nativeJob.Status
		nativeJob.Unlock()
		if s.Refresh {
			if count.Load() != 6 || s.Route != "WebRTC" {
				t.Fatal(count.Load(), s)
			}
			break
		}
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(150 * time.Millisecond)
	if count.Load() != 6 {
		t.Fatal("excess attempts")
	}
	nativeAPI(httptest.NewRecorder(), httptest.NewRequest("POST", "/", nil), "native-refresh")
	for r.paths.quic.Load() == nil {
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(time.Millisecond * 10)
	}
	check()
	if count.Load() != 7 || p.latest.Load() == nil || *p.latest.Load() != "Direct QUIC · Original" {
		t.Fatal(count.Load())
	}
}

func TestDiagnosticsStall(t *testing.T) {
	journal.Lock()
	old := journal.path
	logfile := t.TempDir() + "/transferlog.txt"
	journal.path = logfile
	journal.Unlock()
	defer func() { journal.Lock(); journal.path = old; journal.Unlock() }()
	d := &diagnostics{since: time.Now().Add(-16 * time.Second)}
	d.finish(false)
	d.block(1000, 2000, time.Second, 2*time.Second, 3*time.Millisecond, 2*time.Millisecond)
	d.finish(true)
	b, e := os.ReadFile(logfile)
	if e != nil || !bytes.Contains(b, []byte("STALL")) || !bytes.Contains(b, []byte("avg_wait_headers=1000ms avg_receive=2000ms")) {
		t.Fatal(string(b), e)
	}
}
