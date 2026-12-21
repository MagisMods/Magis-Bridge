package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

func TestFastPath(t *testing.T) {
	root := t.TempDir()
	copyDir := t.TempDir()
	out := t.TempDir()
	data := make([]byte, 4*chunkSize+2000)
	for i := range data {
		data[i] = byte(i/chunkSize + 1)
	}
	rand.Read(data[2*chunkSize : 3*chunkSize])
	if e := os.WriteFile(root+"/data.pak", data, 0600); e != nil {
		t.Fatal(e)
	}
	v, e := prepareFolder(root, nil)
	if e != nil {
		t.Fatal(e)
	}
	if e = recheck(v, nil); e != nil {
		t.Fatal(e)
	}
	old := currentZip
	currentZip = v
	defer func() { currentZip = old }()
	info, _ := os.Stat(root)
	h := downloadTest("bundle.zip", "secret", info, fmt.Sprintf("%x", v.whole.Sum(nil)))
	var calls, compressed, active, peak atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/secret/data" {
			h.ServeHTTP(w, r)
			return
		}
		n := active.Add(1)
		defer active.Add(-1)
		for q := peak.Load(); q < n && !peak.CompareAndSwap(q, n); q = peak.Load() {
		}
		time.Sleep(15 * time.Millisecond)
		count := calls.Add(1)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		for k, v := range rec.Header() {
			w.Header()[k] = v
		}
		if rec.Header().Get("X-Magis-Codec") == "zstd" {
			compressed.Add(1)
		}
		if count == 1 {
			rec.Body.Bytes()[0] ^= 1
		}
		w.WriteHeader(rec.Code)
		io.Copy(w, rec.Body)
	}))
	defer srv.Close()
	saved, pp := http.DefaultTransport, peerPath
	http.DefaultTransport = srv.Client().Transport
	defer func() { http.DefaultTransport = saved; peerPath = pp }()
	peerPath = func(context.Context, *url.URL) *http.Transport {
		return &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) { return nil, fmt.Errorf("peer offline") }}
	}
	link := srv.URL + "/secret/"
	if e = nativeReceive(context.Background(), link, out); e != nil {
		t.Fatal(e)
	}
	if peak.Load() < 3 || compressed.Load() == 0 || int(calls.Load()) != len(v.blocks)+1 || nativeJob.Status.Route != "HTTPS fallback" {
		t.Fatal(peak.Load(), compressed.Load(), calls.Load(), nativeJob.Status)
	}
	data[chunkSize+500] ^= 1
	if e = os.WriteFile(copyDir+"/data.pak", data, 0600); e != nil {
		t.Fatal(e)
	}
	calls.Store(100)
	second := t.TempDir()
	if e = nativeReceive(context.Background(), link, second, copyDir); e != nil {
		t.Fatal(e)
	}
	if calls.Load() != 101 {
		t.Fatal("unexpected network requests", calls.Load())
	}
	a, _ := os.ReadFile(copyDir + "/data.pak")
	if !bytes.Equal(a, data) {
		t.Fatal("existing game modified")
	}
	a, _ = os.ReadFile(second + "/bundle.zip")
	if fmt.Sprintf("%x", sha256.Sum256(a)) != fmt.Sprintf("%x", v.whole.Sum(nil)) {
		t.Fatal("bad zip")
	}
	before, _ := os.Stat(root + "/data.pak")
	os.WriteFile(root+"/data.pak", data, 0600)
	os.Chtimes(root+"/data.pak", before.ModTime(), before.ModTime())
	if recheck(v, nil) == nil {
		t.Fatal("changed file accepted")
	}
}
