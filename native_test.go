package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

func TestNativeResume(t *testing.T) {
	d := t.TempDir()
	out := t.TempDir()
	block := bytes.Repeat([]byte("x"), chunkSize)
	data := append(append(append([]byte{}, block...), block...), 123)
	hash := func(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
	path := d + "/sample"
	if e := os.WriteFile(path, data, 0600); e != nil {
		t.Fatal(e)
	}
	info, _ := os.Stat(path)
	old, v := blockHashes, currentZip
	defer func() { blockHashes, currentZip = old, v }()
	currentZip = nil
	blockHashes = []string{hash(block), hash(block), hash(data[len(data)-1:])}
	handler := downloadTest(path, "key", info, hash(data))
	var calls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/key/data" {
			calls.Add(1)
		}
		handler.ServeHTTP(w, r)
	}))
	defer srv.Close()
	transport := http.DefaultTransport
	http.DefaultTransport = srv.Client().Transport
	defer func() { http.DefaultTransport = transport }()
	if e := os.WriteFile(out+"/sample.magis-"+hash(data)[:16]+".partial", append(block, 0), 0600); e != nil {
		t.Fatal(e)
	}
	if e := nativeReceive(context.Background(), srv.URL+"/key/", out); e != nil {
		t.Fatal(e)
	}
	got, e := os.ReadFile(out + "/sample")
	if e != nil || !bytes.Equal(got, data) || calls.Load() != 1 {
		t.Fatal(e, calls.Load())
	}
	if nativeReceive(context.Background(), srv.URL+"/key/", out) == nil {
		t.Fatal("overwrite")
	}
}
func TestPace(t *testing.T) {
	var p pacing
	p.observe(time.Millisecond)
	p.observe(time.Second)
	d := p.delay
	p.observe(time.Millisecond)
	if d == 0 || p.delay >= d {
		t.Fatal(p)
	}
}

func BenchmarkNative(b *testing.B) {
	data := make([]byte, 128<<20)
	hash := func(v []byte) string { return fmt.Sprintf("%x", sha256.Sum256(v)) }
	old, v := blockHashes, currentZip
	defer func() { blockHashes, currentZip = old, v }()
	currentZip = nil
	blockHashes = nil
	for i := 0; i < len(data); i += chunkSize {
		data[i] = byte(i / chunkSize)
		blockHashes = append(blockHashes, hash(data[i:i+chunkSize]))
	}
	path := b.TempDir() + "/file"
	if e := os.WriteFile(path, data, 0600); e != nil {
		b.Fatal(e)
	}
	info, _ := os.Stat(path)
	srv := httptest.NewTLSServer(downloadTest(path, "key", info, hash(data)))
	defer srv.Close()
	transport := http.DefaultTransport
	http.DefaultTransport = srv.Client().Transport
	defer func() { http.DefaultTransport = transport }()
	out := b.TempDir()
	b.SetBytes(int64(len(data)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if e := nativeReceive(context.Background(), srv.URL+"/key/", out); e != nil {
			b.Fatal(e)
		}
		os.Remove(out + "/file")
	}
}
