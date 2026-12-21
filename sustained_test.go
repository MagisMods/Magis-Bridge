package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"github.com/pion/transport/v5"
	"golang.org/x/time/rate"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type pacedWriter struct {
	http.ResponseWriter
	lim *rate.Limiter
}

func (w pacedWriter) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		n := min(32768, len(p))
		if e := w.lim.WaitN(context.Background(), n); e != nil {
			return total, e
		}
		k, e := w.ResponseWriter.Write(p[:n])
		total += k
		if e != nil {
			return total, e
		}
		p = p[k:]
	}
	return total, nil
}

type countedBody struct {
	io.ReadCloser
	total *atomic.Int64
}

func (b countedBody) Read(p []byte) (int, error) {
	n, e := b.ReadCloser.Read(p)
	b.total.Add(int64(n))
	return n, e
}

type countedTransport struct {
	http.RoundTripper
	total *atomic.Int64
}

func (tr countedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, e := tr.RoundTripper.RoundTrip(r)
	if e == nil && strings.HasSuffix(r.URL.Path, "/data") {
		resp.Body = countedBody{resp.Body, tr.total}
	}
	return resp, e
}
func TestSteadyTransfer(t *testing.T) {
	if os.Getenv("STEADY") != "1" {
		t.Skip()
	}
	data := make([]byte, 8*chunkSize)
	rand.Read(data)
	path := t.TempDir() + "/sample.bin"
	if e := os.WriteFile(path, data, 0600); e != nil {
		t.Fatal(e)
	}
	old, v := blockHashes, currentZip
	defer func() { blockHashes, currentZip = old, v }()
	currentZip = nil
	blockHashes = nil
	for i := 0; i < len(data); i += chunkSize {
		blockHashes = append(blockHashes, fmt.Sprintf("%x", sha256.Sum256(data[i:i+chunkSize])))
	}
	info, _ := os.Stat(path)
	h := downloadTest(path, "key", info, fmt.Sprintf("%x", sha256.Sum256(data)))
	lim := rate.NewLimiter(4<<20, 32768)
	var seen atomic.Int64
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/key/data" {
			h.ServeHTTP(pacedWriter{w, lim}, r)
		} else {
			h.ServeHTTP(w, r)
		}
	}))
	defer srv.Close()
	orig := http.DefaultTransport
	http.DefaultTransport = countedTransport{srv.Client().Transport, &seen}
	defer func() { http.DefaultTransport = orig }()
	out := t.TempDir()
	done := make(chan error, 1)
	go func() { done <- nativeReceive(context.Background(), srv.URL+"/key/", out) }()
	clock := time.NewTicker(time.Second)
	defer clock.Stop()
	prev := int64(0)
	var rates []float64
	for {
		select {
		case e := <-done:
			if e != nil || seen.Load() != int64(len(data)) {
				t.Fatal(e, seen.Load())
			}
			t.Logf("Actual receive Mbps per second: %.2f", rates)
			for _, r := range rates[1 : len(rates)-1] {
				if r == 0 {
					t.Fatal("zero throughput interval")
				}
			}
			return
		case <-clock.C:
			n := seen.Load()
			rates = append(rates, float64(n-prev)*8e-6)
			prev = n
		}
	}
}
func TestTwoReceivers(t *testing.T) {
	data := make([]byte, 2<<20)
	rand.Read(data)
	path := t.TempDir() + "/sample"
	os.WriteFile(path, data, 0600)
	info, _ := os.Stat(path)
	prev := tracker
	tracker = &activity{}
	defer func() { tracker = prev }()
	a := tracker
	key := token()
	h := downloadTest(path, key, info, fmt.Sprintf("%x", sha256.Sum256(data)))
	links[key] = &publication{handler: h, activity: a, savedShare: savedShare{Key: key}}
	defer delete(links, key)
	var wg sync.WaitGroup
	arrived := make(chan bool, 2)
	release := make(chan bool)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/data") {
			arrived <- true
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		routeShare(w, r)
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	endpoint := srv.URL + "/" + key + "/"
	for i := 0; i < 2; i++ {
		id := token()
		cl := srv.Client()
		send := func(seq int, phase string) {
			res, e := cl.Post(endpoint+"progress", "application/json", strings.NewReader(fmt.Sprintf(`{"Job":"%s","Phase":"%s","Seq":%d,"Total":2097152}`, id, phase, seq)))
			if e != nil {
				t.Error(e)
				return
			}
			res.Body.Close()
		}
		send(1, "Downloading")
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := context.Background()
			if i == 0 {
				c = ctx
			}
			req, _ := http.NewRequestWithContext(c, "GET", endpoint+"data", nil)
			req.Header.Set("X-Magis-Job", id)
			res, e := cl.Do(req)
			if i == 0 {
				if e == nil {
					res.Body.Close()
					t.Error("cancel failed")
				}
				send(2, "Stopped")
				return
			}
			if e != nil {
				t.Error(e)
				return
			}
			defer res.Body.Close()
			b, e := io.ReadAll(res.Body)
			if e != nil || sha256.Sum256(b) != sha256.Sum256(data) {
				t.Error("second download damaged")
			}
			send(2, "Completed")
		}()
	}
	<-arrived
	<-arrived
	state := State{Link: endpoint}
	a.snapshot(&state)
	if state.Users != 2 {
		t.Error(state.Users)
	}
	cancel()
	for i := 0; i < 100; i++ {
		a.snapshot(&state)
		if state.Users == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if state.Users != 1 {
		t.Error(state.Users)
	}
	close(release)
	wg.Wait()
	a.snapshot(&state)
	if state.Users != 0 {
		t.Fatal(state.Users)
	}
}

type slowNet struct {
	loopAdapter
	lim   *rate.Limiter
	count atomic.Int64
}
type slowUDP struct {
	transport.UDPConn
	n *slowNet
}

func (s *slowNet) ListenUDP(network string, addr *net.UDPAddr) (transport.UDPConn, error) {
	c, e := s.Net.ListenUDP(network, addr)
	if e != nil {
		return nil, e
	}
	return &slowUDP{c, s}, nil
}
func (s *slowUDP) WriteTo(b []byte, a net.Addr) (int, error) {
	if len(b) > 900 {
		s.n.lim.WaitN(context.Background(), len(b))
	}
	return s.UDPConn.WriteTo(b, a)
}
func (s *slowUDP) ReadFrom(b []byte) (int, net.Addr, error) {
	n, a, e := s.UDPConn.ReadFrom(b)
	if n > 900 {
		s.n.count.Add(int64(n))
	}
	return n, a, e
}
func TestQUICRate(t *testing.T) {
	if os.Getenv("STEADY") != "1" {
		t.Skip()
	}
	adapter := &slowNet{lim: rate.NewLimiter(7500000, 32768)}
	testAdapter = adapter
	defer func() { testAdapter = nil }()
	data := make([]byte, 12*chunkSize)
	rand.Read(data)
	path := t.TempDir() + "/game.dat"
	if e := os.WriteFile(path, data, 0600); e != nil {
		t.Fatal(e)
	}
	info, _ := os.Stat(path)
	old, v := blockHashes, currentZip
	defer func() { blockHashes, currentZip = old, v }()
	currentZip = nil
	blockHashes = nil
	for i := 0; i < len(data); i += chunkSize {
		blockHashes = append(blockHashes, fmt.Sprintf("%x", sha256.Sum256(data[i:i+chunkSize])))
	}
	key := token()
	p := &publication{savedShare: savedShare{Key: key}, handler: downloadTest(path, key, info, fmt.Sprintf("%x", sha256.Sum256(data)))}
	links[key] = p
	defer delete(links, key)
	var fallback atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/data") {
			fallback.Store(true)
		}
		routeShare(w, r)
	}))
	defer srv.Close()
	saved := http.DefaultTransport
	http.DefaultTransport = srv.Client().Transport
	defer func() { http.DefaultTransport = saved }()
	out := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 70*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- nativeReceive(ctx, srv.URL+"/"+key+"/", out) }()
	timer := time.NewTicker(time.Second)
	defer timer.Stop()
	var samples []float64
	var prev int64
	for {
		select {
		case e := <-done:
			t.Logf("QUIC received large datagrams, Mbps: %.2f", samples)
			got, err := os.ReadFile(out + "/game.dat")
			if e != nil || err != nil || !bytes.Equal(got, data) || fallback.Load() || len(samples) < 10 {
				t.Fatal(e, err, fallback.Load())
			}
			for _, x := range samples[1 : len(samples)-1] {
				if x == 0 {
					t.Fatal("stall")
				}
			}
			return
		case <-timer.C:
			n := adapter.count.Load()
			samples = append(samples, float64(n-prev)*8e-6)
			prev = n
		}
	}
}
