package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"time"
)

type result struct {
	wire    int64
	latency time.Duration
	err     error
}

func fetch(ctx context.Context, client *http.Client, endpoint string, m *nativeMeta, i int, b []byte) <-chan result {
	return fetchTries(ctx, client, endpoint, m, i, b, 5)
}
func fetchTries(ctx context.Context, client *http.Client, endpoint string, m *nativeMeta, i int, b []byte, tries int) <-chan result {
	ch := make(chan result, 1)
	go func() {
		off := int64(i) * chunkSize
		for attempt := 0; attempt < tries; attempt++ {
			if ctx.Err() != nil {
				ch <- result{err: ctx.Err()}
				return
			}
			tm := &timings{}
			life, stop := context.WithCancel(ctx)
			defer stop()
			idle := time.AfterFunc(idleTimeout, stop)
			defer idle.Stop()
			tm.touch = func() { idle.Reset(idleTimeout) }
			req, err := http.NewRequestWithContext(context.WithValue(life, timingsKey{}, tm), "GET", endpoint, nil)
			if err != nil {
				ch <- result{err: err}
				return
			}
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", off, off+int64(len(b))-1))
			req.Header.Set("Accept-Encoding", "identity")
			if id, ok := ctx.Value(jobKey{}).(string); ok {
				req.Header.Set("X-Magis-Job", id)
			}
			if attempt == 0 {
				req.Header.Set("X-Magis-Accept", "zstd")
			}
			start := time.Now()
			resp, e := client.Do(req)
			if e == nil && resp.StatusCode == 423 {
				resp.Body.Close()
				stop()
				idle.Stop()
				jobFrom(ctx).update(func(s *nativeStatus) { s.Phase = "Waiting for sender" })
				select {
				case <-ctx.Done():
					ch <- result{err: ctx.Err()}
					return
				case <-time.After(2 * time.Second):
				}
				attempt--
				continue
			}
			delay := max(time.Duration(0), time.Since(start)-tm.rtc)
			if e == nil {
				began := time.Now()
				if _, counted := resp.Body.(*rtcBody); !counted {
					resp.Body = struct {
						io.Reader
						io.Closer
					}{pacedBody{resp.Body, life, tm.touch}, resp.Body}
				}
				wire, e := readResponse(resp, b, off, m.Size, tm)
				bodyTime := time.Since(began) + tm.rtc - tm.decode
				resp.Body.Close()
				check := time.Now()
				if e == nil && fmt.Sprintf("%x", sha256.Sum256(b)) == m.Blocks[i] {
					if r, ok := client.Transport.(*route); ok {
						r.diag.block(wire, len(b), delay, bodyTime, time.Since(check), tm.decode)
					}
					jobFrom(ctx).update(func(s *nativeStatus) {
						s.Phase = "Downloading"
						s.Detail = "Original"
						if resp.Header.Get("X-Magis-Codec") == "zstd" {
							s.Detail = "Zstandard"
						}
					})
					ch <- result{wire, delay, nil}
					return
				}
			}
			if ctx.Err() == nil {
				reason := fmt.Sprintf("transport %T", e)
				if resp != nil {
					reason = fmt.Sprintf("HTTP %d invalid block or checksum", resp.StatusCode)
				}
				writeLog("RETRY", "Download", fmt.Sprintf("block=%d attempt=%d %s", i+1, attempt+1, reason))
				if tm.link != nil {
					if r, ok := client.Transport.(*route); ok {
						r.drop(tm.link)
					}
				}
			}
			if attempt < tries-1 {
				select {
				case <-ctx.Done():
				case <-time.After(time.Duration(attempt+1) * time.Second):
				}
			}
		}
		ch <- result{err: fmt.Errorf("Block %d failed verification. Partial retained.", i+1)}
	}()
	return ch
}
