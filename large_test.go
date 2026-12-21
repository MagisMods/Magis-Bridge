package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// Exercise 64-bit HTTP offsets using only the requested synthetic blocks.
// Never truncate a real file to 1 TB: Windows may allocate the full size.
func TestOneTerabyteRanges(t *testing.T) {
	const size int64 = 1000000000000
	path := t.TempDir() + "/small.bin"
	if err := os.WriteFile(path, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	tail := []byte("Magis Bridge end of 1 TB test")
	blocks := make([]string, (size+chunkSize-1)/chunkSize)
	parts := []extent{}
	for _, n := range []int{0, int(size / 2 / chunkSize), len(blocks) - 2, len(blocks) - 1} {
		start := int64(n) * chunkSize
		data := make([]byte, min(int64(chunkSize), size-start))
		if n == len(blocks)-1 {
			copy(data[len(data)-len(tail):], tail)
		}
		blocks[n] = fmt.Sprintf("%x", sha256.Sum256(data))
		parts = append(parts, extent{start: start, end: start + int64(len(data)), data: data})
	}
	v := &virtualZip{slots: make(chan struct{}, 6), size: size, modified: time.Now(), blocks: blocks, parts: parts}
	previous := currentZip
	currentZip = v
	defer func() { currentZip = previous }()
	h := downloadTest("a.zip", "large", info, "")
	for _, pos := range []int64{0, size / 2, size - 64, int64(len(blocks)-1)*chunkSize - 32} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/large/data", nil)
		r.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", pos, pos+63))
		h.ServeHTTP(w, r)
		if w.Code != 206 || w.Body.Len() != 64 || w.Header().Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", pos, pos+63, size) || pos == size-64 && !bytes.HasSuffix(w.Body.Bytes(), tail) {
			t.Fatal(pos, w.Code, w.Body.Len())
		}
	}
}
func TestTracker(t *testing.T) {
	a := &activity{}
	out := State{Link: "test"}
	for i, x := range []string{"Downloading", "Downloading", "Stopped", "Completed"} {
		id := []string{"one", "two", "one", "two"}[i]
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(fmt.Sprintf(`{"Job":"%s","Phase":"%s","Seq":%d}`, id, x, i)))
		r.Header.Set("Content-Type", "application/json")
		a.receive(httptest.NewRecorder(), r)
		a.snapshot(&out)
		if out.Users != []int{1, 2, 1, 0}[i] {
			t.Fatal(out.Users)
		}
	}
}
