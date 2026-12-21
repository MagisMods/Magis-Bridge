package main

import (
	"bytes"
	"fmt"
	"github.com/klauspost/compress/zstd"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"
)

var codingSlots = make(chan struct{}, 2)

// Setting up a compressor costs more than using it on a small piece, so one of
// each serves the whole app. Both are safe to share for single blocks.
var encoder = sync.OnceValue(func() *zstd.Encoder {
	e, _ := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(2), zstd.WithEncoderLevel(zstd.SpeedFastest), zstd.WithWindowSize(1<<20))
	return e
})
var decoder = sync.OnceValue(func() *zstd.Decoder {
	d, _ := zstd.NewReader(nil, zstd.WithDecoderConcurrency(0), zstd.WithDecoderMaxMemory(chunkSize), zstd.WithDecodeAllCapLimit(true))
	return d
})

func encodeBlock(b []byte) ([]byte, bool) {
	if len(b) < 32768 {
		return b, false
	}
	select {
	case codingSlots <- struct{}{}:
		defer func() { <-codingSlots }()
	default:
		return b, false
	}
	enc := encoder()
	if enc == nil {
		return b, false
	}
	if len(b) > 128<<10 {
		sample := b[len(b)/2 : len(b)/2+65536]
		if len(enc.EncodeAll(sample, nil)) > len(sample)*95/100 {
			return b, false
		}
	}
	compressed := enc.EncodeAll(b, nil)
	if len(compressed)*100 >= len(b)*95 {
		return b, false
	}
	return compressed, true
}

var readSlots = make(chan struct{}, 4)

func adaptive(w http.ResponseWriter, r *http.Request, src io.ReaderAt, size int64) bool {
	if r.Method != "GET" || r.Header.Get("X-Magis-Accept") != "zstd" {
		return false
	}
	var start, end int64
	if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &start, &end); err != nil || start < 0 || start%chunkSize != 0 || start >= size || end != min(start+chunkSize, size)-1 {
		return false
	}
	select {
	case readSlots <- struct{}{}:
		defer func() { <-readSlots }()
	case <-r.Context().Done():
		return true
	}
	readStart := time.Now()
	whole := transferBuffers.Get().(*[]byte)
	defer transferBuffers.Put(whole)
	b := (*whole)[:end-start+1]
	if _, e := src.ReadAt(b, start); e != nil {
		http.Error(w, "Source changed", 409)
		return true
	}
	readTime := time.Since(readStart)
	encodeStart := time.Now()
	out, z := encodeBlock(b)
	if g, ok := w.(guarded); ok {
		g.p.measure(len(b), len(out), readTime, time.Since(encodeStart))
	}
	if g, ok := w.(guarded); ok && r.URL.Host != "local" {
		label := ""
		if z {
			label = "zstd"
		}
		g.p.indicate("HTTPS", label)
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(out)))
	if z {
		w.Header().Set("X-Magis-Codec", "zstd")
		w.Header().Set("X-Magis-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, size))
		w.WriteHeader(200)
	} else {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, size))
		w.WriteHeader(206)
	}
	_, _ = io.Copy(meter{w}, io.LimitReader(bytes.NewReader(out), int64(len(out))))
	return true
}
func readResponse(resp *http.Response, b []byte, off, size int64, tm *timings) (int64, error) {
	want := fmt.Sprintf("bytes %d-%d/%d", off, off+int64(len(b))-1, size)
	if resp.StatusCode == 206 && resp.Header.Get("Content-Range") == want {
		n, e := io.ReadFull(resp.Body, b)
		return int64(n), e
	}
	if resp.StatusCode != 200 || resp.Header.Get("X-Magis-Codec") != "zstd" || resp.Header.Get("X-Magis-Range") != want || resp.ContentLength <= 0 || resp.ContentLength >= int64(len(b)) {
		return 0, fmt.Errorf("Invalid range")
	}
	payload := make([]byte, int(resp.ContentLength))
	if _, e := io.ReadFull(resp.Body, payload); e != nil {
		return 0, e
	}
	started := time.Now()
	defer func() { tm.decode = time.Since(started) }()
	return int64(len(payload)), decodeBlock(payload, b)
}

// decodeBlock expands one compressed block without exceeding its known size.
func decodeBlock(payload, b []byte) error {
	dec := decoder()
	if dec == nil {
		return fmt.Errorf("Compression is unavailable")
	}
	out, e := dec.DecodeAll(payload, b[:0:len(b)])
	if e != nil || len(out) != len(b) {
		return fmt.Errorf("Invalid compressed block")
	}
	copy(b, out)
	return nil
}
