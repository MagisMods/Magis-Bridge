package main

import (
	"context"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/transport/v5"
	"golang.org/x/time/rate"
)

// Repeatable network baselines. Run with:
//
//	NETBASE=1 go test -v -run Baseline -timeout 20m .
//
// linkNet emulates one-way delay, random loss, an upload rate and a 100 ms
// queue shared by all connections. It does not replace tests on real networks.
type linkNet struct {
	loopAdapter
	mu    sync.Mutex
	free  map[string]time.Time // one shared link toward each host
	delay time.Duration
	loss  float64
	bytes float64
}
type linkPacket struct {
	b   []byte
	to  net.Addr
	due time.Time
}
type linkUDP struct {
	transport.UDPConn
	n    *linkNet
	q    chan linkPacket
	once sync.Once
	end  chan struct{}
}

func (n *linkNet) ListenUDP(network string, addr *net.UDPAddr) (transport.UDPConn, error) {
	c, e := n.Net.ListenUDP(network, addr)
	if e != nil {
		return nil, e
	}
	u := &linkUDP{UDPConn: c, n: n, q: make(chan linkPacket, 8192), end: make(chan struct{})}
	go func() {
		for {
			select {
			case p := <-u.q:
				time.Sleep(time.Until(p.due))
				u.UDPConn.WriteTo(p.b, p.to)
			case <-u.end:
				return
			}
		}
	}()
	return u, nil
}
func (u *linkUDP) Close() error { u.once.Do(func() { close(u.end) }); return u.UDPConn.Close() }
func (u *linkUDP) WriteTo(b []byte, a net.Addr) (int, error) {
	// Lanes share the link. Each side of a transfer has its own direction,
	// told apart by which side sends mostly large packets.
	way := "small"
	if len(b) > 600 {
		way = "large"
	}
	u.n.mu.Lock()
	defer u.n.mu.Unlock()
	if u.n.free == nil {
		u.n.free = map[string]time.Time{}
	}
	now, free := time.Now(), u.n.free[way]
	if free.Before(now) {
		free = now
	}
	if free.Sub(now) > 100*time.Millisecond || rand.Float64() < u.n.loss {
		return len(b), nil
	}
	free = free.Add(time.Duration(float64(len(b)) / u.n.bytes * 1e9))
	u.n.free[way] = free
	select {
	case u.q <- linkPacket{append([]byte(nil), b...), a, free.Add(u.n.delay)}:
	default:
	}
	return len(b), nil
}

func TestTransportBaseline(t *testing.T) {
	if os.Getenv("NETBASE") != "1" {
		t.Skip()
	}
	for _, c := range []struct {
		name string
		n    *linkNet
	}{
		{"100 Mbps, 20 ms RTT, no loss", &linkNet{delay: 10 * time.Millisecond, bytes: 12.5e6}},
		{"100 Mbps, 60 ms RTT, 0.5% loss", &linkNet{delay: 30 * time.Millisecond, loss: .005, bytes: 12.5e6}},
	} {
		for _, mode := range []string{"quic", "rtc", "https"} {
			t.Run(c.name+"/"+mode, func(t *testing.T) {
				blocks := 6
				if mode == "quic" && c.n.loss > 0 {
					blocks = 24 // long enough for extra lanes to be tried
				}
				l := newLab(t, blocks, 0)
				applySettings(netSettings{Version: 1})
				testAdapter = c.n
				l.lim.SetLimit(rate.Limit(c.n.bytes))
				srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					for _, k := range []string{"quic", "rtc"} {
						if strings.HasSuffix(r.URL.Path, "/"+k) && k != mode {
							http.Error(w, "blocked", 503)
							return
						}
					}
					if strings.HasSuffix(r.URL.Path, "/data") {
						w = pacedWriter{w, l.lim}
					}
					routeShare(w, r)
				}))
				defer srv.Close()
				http.DefaultTransport = srv.Client().Transport
				logs := t.TempDir() + "/transferlog.txt"
				journal.Lock()
				old := journal.path
				journal.path = logs
				journal.Unlock()
				defer func() {
					journal.Lock()
					journal.path = old
					journal.Unlock()
					b, _ := os.ReadFile(logs)
					for _, line := range strings.Split(string(b), "\n") {
						if strings.Contains(line, "parallel") {
							t.Log(line)
						}
					}
				}()
				d, start := t.TempDir(), time.Now()
				if e := nativeReceive(timeout(t, 5*time.Minute), srv.URL+"/"+l.key+"/", d); e != nil {
					t.Fatal(e)
				}
				l.check(d)
				t.Logf("%s: %s including connection setup, route %s", mode, mbps(float64(len(l.data))/time.Since(start).Seconds()), nativeJob.Status.Route)
			})
		}
	}
}

// A 24 Mbps sender serves three people. Peer links carry 100 Mbps each.
func TestSwarmBaseline(t *testing.T) {
	if os.Getenv("NETBASE") != "1" {
		t.Skip()
	}
	run := func(swarm bool) (time.Duration, float64) {
		l := newLab(t, 12, 0)
		applySettings(netSettings{Version: 1, Swarm: swarm})
		testAdapter = &linkNet{delay: 20 * time.Millisecond, loss: .002, bytes: 12.5e6}
		announcePeriod = 5 * time.Second
		swarmPatience = 2 * time.Minute
		l.lim.SetLimit(3e6)
		start := time.Now()
		var wg sync.WaitGroup
		for range 3 {
			d := t.TempDir()
			wg.Add(1)
			go func() {
				defer wg.Done()
				if e := nativeReceive(context.Background(), l.link(), d); e != nil {
					t.Error(e)
					return
				}
				l.check(d)
			}()
		}
		wg.Wait()
		return time.Since(start), float64(l.payload.Load()) / float64(len(l.data))
	}
	for _, swarm := range []bool{false, true} {
		took, copies := run(swarm)
		t.Logf("swarm=%v: all three finished in %.1fs, sender uploaded %.2f copies", swarm, took.Seconds(), copies)
	}
}

// A 24 Mbps sender serves one 200 Mbps uploader and two 10 Mbps uploaders.
func TestFastestBaseline(t *testing.T) {
	if os.Getenv("NETBASE") != "1" {
		t.Skip()
	}
	defer func() { fastestFirst, nodeUplink = true, nil }()
	for round := range 2 {
		for _, on := range []bool{false, true} {
			fastestFirst = on
			l := newLab(t, 24, 0)
			testAdapter = &linkNet{delay: 15 * time.Millisecond, bytes: 40e6}
			announcePeriod, swarmPatience = 5*time.Second, 2*time.Minute
			l.lim.SetLimit(3e6)
			var next sync.Mutex
			speeds := []float64{25e6, 1.25e6, 1.25e6}
			nodeUplink = func() *throttle {
				next.Lock()
				defer next.Unlock()
				u := newThrottle()
				u.set(speeds[0])
				speeds = speeds[1:]
				return u
			}
			start := time.Now()
			took := make([]float64, 3)
			var wg sync.WaitGroup
			for i := range 3 {
				d := t.TempDir()
				wg.Add(1)
				go func() {
					defer wg.Done()
					if e := nativeReceive(context.Background(), l.link(), d); e != nil {
						t.Error(e)
						return
					}
					took[i] = time.Since(start).Seconds()
					l.check(d)
				}()
				time.Sleep(200 * time.Millisecond)
			}
			wg.Wait()
			t.Logf("round %d fastest first=%v: finished at %.0fs, sender uploaded %.2f copies", round+1, on, took, float64(l.payload.Load())/float64(len(l.data)))
		}
	}
}
