package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStream(t *testing.T) {
	root := t.TempDir()
	p := root + "/a.bin"
	b := bytes.Repeat([]byte("abcde"), 4000000)
	os.WriteFile(p, b, 0600)
	os.Mkdir(root+"/empty", 0700)
	os.WriteFile(root+"/z", nil, 0600)
	v, e := prepareFolder(root, nil)
	if e != nil {
		t.Fatal(e)
	}
	zr, e := zip.NewReader(&zipSource{v: v}, v.size)
	if e != nil {
		t.Fatal(e)
	}
	if len(zr.File) != 4 {
		t.Fatal(len(zr.File))
	}
	r, e := zr.File[1].Open()
	if e != nil {
		t.Fatal(e)
	}
	out, e := io.ReadAll(r)
	if e != nil || !bytes.Equal(out, b) {
		t.Fatal("invalid ZIP")
	}
	currentZip = v
	defer func() { currentZip = nil }()
	i, _ := os.Stat(root)
	h := downloadTest("game.zip", "key", i, fmt.Sprintf("%x", v.whole.Sum(nil)))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/key/data", nil))
	if !bytes.Equal(v.whole.Sum(nil), sum(w.Body.Bytes())) {
		t.Fatal("invalid hash")
	}
	req := httptest.NewRequest("GET", "/key/data", nil)
	req.Header.Set("Range", "bytes=8388601-8388666")
	part := httptest.NewRecorder()
	h.ServeHTTP(part, req)
	if part.Code != 206 || !bytes.Equal(part.Body.Bytes(), w.Body.Bytes()[8388601:8388667]) {
		t.Fatal("range")
	}
	files, _ := os.ReadDir(filepath.Dir(p))
	if len(files) != 3 {
		t.Fatal("extra files")
	}
	st, _ := os.Stat(p)
	b[0]++
	os.WriteFile(p, b, 0600)
	os.Chtimes(p, time.Now(), st.ModTime())
	if _, e := v.readBlock(0); e == nil {
		t.Fatal("silent change missed")
	}
}
func sum(b []byte) []byte { x := sha256.Sum256(b); return x[:] }
func TestStreamLarge(t *testing.T) {
	root := t.TempDir()
	f, _ := os.Create(root + "/large")
	f.Truncate(1<<32 + 123)
	f.Close()
	v, e := prepareFolder(root, nil)
	if e != nil {
		t.Fatal(e)
	}
	zr, e := zip.NewReader(&zipSource{v: v}, v.size)
	if e != nil || zr.File[1].UncompressedSize64 != 1<<32+123 {
		t.Fatal("ZIP64")
	}
}
func TestScreens(t *testing.T) {
	if os.Getenv("DEMO") == "" {
		return
	}
	root := t.TempDir() + "/Game Backup"
	os.MkdirAll(root+"/Content", 0700)
	os.MkdirAll(root+"/Settings", 0700)
	for p, n := range map[string]int{"Content/Audio.pak": 2600000, "Content/Textures.pak": 18000000, "Content/World.pak": 7300000, "Settings/Graphics.ini": 1250, "Readme.txt": 950} {
		os.WriteFile(root+"/"+p, bytes.Repeat([]byte{byte(n)}, n), 0600)
	}
	v, e := prepareFolder(root, nil)
	if e != nil {
		t.Fatal(e)
	}
	currentZip = v
	i, _ := os.Stat(root)
	srv := httptest.NewServer(downloadTest("Game Backup.zip", "key", i, fmt.Sprintf("%x", v.whole.Sum(nil))))
	defer srv.Close()
	os.WriteFile("demo.url", []byte(srv.URL+"/key/"), 0600)
	time.Sleep(240 * time.Second)
}
