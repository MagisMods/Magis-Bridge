package main

import (
	"archive/zip"
	"crypto/rand"
	"crypto/sha256"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBasic(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	os.Mkdir(src+"/empty", 0700)
	os.WriteFile(src+"/ü.txt", []byte("hello"), 0600)
	for _, mode := range []string{"auto", "all", "store", "zstd"} {
		p, e := pack(src, dst, mode, nil)
		if e != nil {
			t.Fatal(e)
		}
		i, _ := os.Stat(p)
		h := downloadTest(p, "key", i, s.Hash)
		for _, u := range []string{"/key/data", "/other/data"} {
			r := httptest.NewRequest("GET", u, nil)
			r.Header.Set("Range", "bytes=2-8")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if u == "/key/data" && (w.Code != 206 || w.Body.Len() != 7) || u == "/other/data" && w.Code != 404 {
				t.Fatal(w.Code)
			}
		}
		os.Truncate(p, 3)
		if verify(p, mode == "zstd", nil, nil) == nil {
			t.Fatal("corrupt archive accepted")
		}
	}
	c := make(chan struct{})
	close(c)
	if _, e := pack(src, dst, "zstd", c); e == nil {
		t.Fatal("cancel")
	}
	if _, e := pack(src, src, "auto", nil); e == nil {
		t.Fatal("recursive")
	}
}
func TestBench(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	b := make([]byte, 1<<20)
	f, _ := os.Create(src + "/game.bin")
	for j := 0; j < 512; j++ {
		rand.Read(b[:1<<19])
		f.Write(b)
	}
	f.Close()
	for _, mode := range []string{"zstd", "auto", "store"} {
		start := time.Now()
		p, e := pack(src, dst, mode, nil)
		if e != nil {
			t.Fatal(e)
		}
		i, _ := os.Stat(p)
		t.Log(mode, time.Since(start), i.Size())
		os.Remove(p)
	}
}
func TestLarge(t *testing.T) {
	src := t.TempDir() + "/large"
	f, _ := os.Create(src)
	f.Truncate(1<<32 + 123)
	f.Close()
	for _, m := range []string{"zstd", "auto"} {
		p, e := pack(src, t.TempDir(), m, nil)
		if e != nil {
			t.Fatal(e)
		}
		if m == "auto" {
			z, e := zip.OpenReader(p)
			if e != nil || z.File[0].UncompressedSize64 != 1<<32+123 {
				t.Fatal("ZIP64")
			}
			z.Close()
		}
	}
}
func TestPage(t *testing.T) {
	if os.Getenv("PAGE") == "" {
		return
	}
	p := filepath.Join(t.TempDir(), "sample.bin")
	b := make([]byte, 23<<20)
	rand.Read(b)
	os.WriteFile(p, b, 0600)
	i, _ := os.Stat(p)
	h := sha256.Sum256(b)
	digest(p, nil)
	srv := httptest.NewServer(downloadTest(p, "key", i, ""))
	defer srv.Close()
	io.WriteString(os.Stdout, srv.URL+"/key/\n")
	os.WriteFile("expected", h[:], 0600)
	time.Sleep(60 * time.Second)
}

func downloadTest(path, key string, info os.FileInfo, hash string) http.Handler {
	return download(path, savedShare{Key: key, Hash: hash}, info)
}

func init() { startTunnel = func(*http.Server, string) {} }
