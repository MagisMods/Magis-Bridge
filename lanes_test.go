package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	quic "github.com/quic-go/quic-go"
)

// Parallel lanes carry parts of each piece, survive losing one, and stay off
// for senders that only serve whole pieces.
func TestParallelLanes(t *testing.T) {
	old := laneWindow
	laneWindow = 150 * time.Millisecond
	t.Cleanup(func() { laneWindow = old })
	for _, modern := range []bool{true, false} {
		blocks := 12
		if !modern {
			blocks = 3
		}
		l := newLab(t, blocks, 4321)
		applySettings(netSettings{Version: 1})
		testAdapter = &linkNet{delay: 5 * time.Millisecond, loss: .003, bytes: 12.5e6}
		var dials atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/quic") {
				dials.Add(1)
			}
			if !modern && strings.HasSuffix(r.URL.Path, "/native-meta") {
				w = hideParts{w}
			}
			routeShare(w, r)
		}))
		http.DefaultTransport = srv.Client().Transport
		d, began := t.TempDir(), time.Now()
		done := make(chan error, 1)
		go func() { done <- nativeReceive(timeout(t, 90*time.Second), srv.URL+"/"+l.key+"/", d) }()
		if modern {
			lanes := 0
			l.until("extra lanes", func() bool {
				lanes = 0
				liveQUIC.Range(func(any, any) bool { lanes++; return true })
				return lanes >= 4 // both ends of at least two connections
			})
			n := 0
			liveQUIC.Range(func(k, _ any) bool {
				if n++; n == 2 {
					k.(*quic.Conn).CloseWithError(1, "test")
				}
				return true
			})
		}
		if e := <-done; e != nil {
			t.Fatal(e)
		}
		l.check(d)
		if modern == (dials.Load() < 2) {
			t.Fatal("lane negotiation", modern, dials.Load())
		}
		t.Logf("modern=%v dials=%d in %.1fs", modern, dials.Load(), time.Since(began).Seconds())
		srv.Close()
	}
}

type hideParts struct{ http.ResponseWriter }

func (h hideParts) WriteHeader(c int) {
	h.Header().Del("X-Magis-Parts")
	h.ResponseWriter.WriteHeader(c)
}
func (h hideParts) Write(b []byte) (int, error) {
	h.Header().Del("X-Magis-Parts")
	return h.ResponseWriter.Write(b)
}
