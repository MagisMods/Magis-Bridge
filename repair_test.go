package main

import (
	"bytes"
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
)

// lossyPair connects two repairConns and drops chosen packets.
type lossyEnd struct {
	net.PacketConn
	in   chan []byte
	peer *lossyEnd
	drop func([]byte) bool
	once sync.Once
}

func (l *lossyEnd) ReadFrom(b []byte) (int, net.Addr, error) {
	p, ok := <-l.in
	if !ok {
		return 0, nil, net.ErrClosed
	}
	return copy(b, p), nil, nil
}
func (l *lossyEnd) WriteTo(b []byte, _ net.Addr) (int, error) {
	if !l.drop(b) {
		l.peer.in <- append([]byte(nil), b...)
	}
	return len(b), nil
}
func (l *lossyEnd) Close() error { l.once.Do(func() { close(l.in) }); return nil }
func TestLossRepair(t *testing.T) {
	seen := 0
	a, b := &lossyEnd{in: make(chan []byte, 4096)}, &lossyEnd{in: make(chan []byte, 4096)}
	a.peer, b.peer = b, a
	// Lose one data packet in every group of ten, never two.
	a.drop = func(p []byte) bool {
		if p[0] != 'D' {
			return false
		}
		seen++
		return seen%10 == 4
	}
	b.drop = func([]byte) bool { return false }
	x, y := newRepair(a, nil), newRepair(b, nil)
	x.active = true
	y.parityAt = time.Now()
	defer x.Close()
	defer y.Close()
	var want [][]byte
	for i := range 995 {
		p := make([]byte, 1+rand.IntN(1300))
		for j := range p {
			p[j] = byte(i + j)
		}
		want = append(want, p)
		x.WriteTo(p, nil)
	}
	buf := make([]byte, 2048)
	for i, w := range want {
		n, _, e := y.ReadFrom(buf)
		if e != nil || !bytes.Equal(buf[:n], w) {
			t.Fatal("packet lost, altered or out of order", i, n, len(w), e)
		}
	}
	if y.repaired < 95 {
		t.Fatal("repaired", y.repaired)
	}
	// Losing two in a group cannot be repaired, but must not stall delivery.
	seen = 0
	a.drop = func(p []byte) bool { seen++; return seen == 3 || seen == 5 }
	for i := range 10 {
		x.WriteTo([]byte{byte(i), 1}, nil)
	}
	for range 8 {
		done := make(chan bool, 1)
		go func() { y.ReadFrom(buf); done <- true }()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("stalled after unrepairable loss")
		}
	}
}
func FuzzRepairPackets(f *testing.F) {
	f.Add([]byte("D\x00\x00\x00\x01hello"))
	f.Add([]byte("P\x00\x00\x00\x00\x02\x00\x05helloxx"))
	f.Fuzz(func(t *testing.T, b []byte) {
		a := &lossyEnd{in: make(chan []byte, 300), drop: func([]byte) bool { return true }}
		r := newRepair(a, nil)
		for len(b) > 0 {
			n := min(len(b), 1+int(b[0])%40)
			a.in <- b[:n]
			b = b[n:]
			if len(a.in) > 250 {
				break
			}
		}
		a.Close()
		for range r.out {
		}
		r.Close()
	})
}

// twoAdapters emulates Ethernet and Wi-Fi with separate speeds. The rate
// applies to traffic toward each of the receiver's addresses.
type twoAdapters struct {
	loopAdapter
	mu    sync.Mutex
	free  map[string]time.Time
	bytes map[string]float64
}

func (*twoAdapters) Interfaces() (out []*transport.Interface, e error) {
	for i, n := range []string{"eth", "wifi"} {
		x := transport.NewInterface(net.Interface{Name: n, Flags: net.FlagUp, Index: i + 1, MTU: 1500})
		x.AddAddress(&net.IPNet{IP: net.IPv4(127, 0, 0, byte(i+1)), Mask: net.CIDRMask(8, 32)})
		out = append(out, x)
	}
	return
}

type adapterUDP struct {
	transport.UDPConn
	n *twoAdapters
}

func (n *twoAdapters) ListenUDP(network string, a *net.UDPAddr) (transport.UDPConn, error) {
	c, e := n.Net.ListenUDP(network, a)
	return &adapterUDP{c, n}, e
}
func (u *adapterUDP) WriteTo(b []byte, a net.Addr) (int, error) {
	ip := a.(*net.UDPAddr).IP.String()
	u.n.mu.Lock()
	now, at := time.Now(), u.n.free[ip]
	if at.Before(now) {
		at = now
	}
	if at.Sub(now) > 60*time.Millisecond {
		u.n.mu.Unlock()
		return len(b), nil
	}
	at = at.Add(time.Duration(float64(len(b)) / u.n.bytes[ip] * 1e9))
	u.n.free[ip] = at
	u.n.mu.Unlock()
	p := append([]byte(nil), b...)
	time.AfterFunc(at.Sub(now), func() { u.UDPConn.WriteTo(p, a) })
	return len(b), nil
}
func TestTransportTrials(t *testing.T) {
	if os.Getenv("NETBASE") != "1" {
		t.Skip()
	}
	lossy := func(p float64) transport.Net {
		return &linkNet{delay: 30 * time.Millisecond, loss: p, bytes: 12.5e6}
	}
	run := func(name string, n transport.Net, c netSettings, blocks int) {
		l := newLab(t, blocks, 0)
		c.Version = 1
		applySettings(c)
		testAdapter = n
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/rtc") {
				http.Error(w, "", 503)
				return
			}
			routeShare(w, r)
		}))
		defer srv.Close()
		http.DefaultTransport = srv.Client().Transport
		logs := t.TempDir() + "/transferlog.txt"
		journal.Lock()
		before := journal.path
		journal.path = logs
		journal.Unlock()
		defer func() {
			journal.Lock()
			journal.path = before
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
			t.Error(name, e)
			return
		}
		l.check(d)
		t.Logf("%-34s %s", name, mbps(float64(len(l.data))/time.Since(start).Seconds()))
	}
	run("0.5% loss, automatic", lossy(.005), netSettings{}, 48)
	run("0.05% loss, automatic", lossy(.0005), netSettings{}, 48)
	run("no loss, automatic", lossy(0), netSettings{}, 48)
	old := usableAdapters
	usableAdapters = func() []string { return []string{"eth", "wifi"} }
	oldIP := adapterByIP
	adapterByIP = func(ip string) string { return map[string]string{"127.0.0.1": "eth", "127.0.0.2": "wifi"}[ip] }
	defer func() { usableAdapters, adapterByIP = old, oldIP }()
	two := func() transport.Net {
		return &twoAdapters{free: map[string]time.Time{}, bytes: map[string]float64{"127.0.0.1": 7.5e6, "127.0.0.2": 5e6}}
	}
	run("60+40 Mbps adapters, normal", two(), netSettings{}, 48)
	run("60+40 Mbps adapters, both", two(), netSettings{Multipath: true}, 48)
}

func TestMemberTrials(t *testing.T) {
	if os.Getenv("NETBASE") != "1" {
		t.Skip()
	}
	old := laneWindow
	t.Cleanup(func() { laneWindow = old })
	for _, c := range []struct {
		name  string
		loss  float64
		lanes bool
	}{{"0.5% loss, one connection", .005, false}, {"0.5% loss, tuned", .005, true}, {"no loss, tuned", 0, true}} {
		laneWindow = 4 * time.Second
		if !c.lanes {
			laneWindow = time.Hour
		}
		l := newLab(t, 40, 0)
		swarmPatience = 2 * time.Minute
		announcePeriod = 5 * time.Second
		testAdapter = &linkNet{delay: 30 * time.Millisecond, loss: c.loss, bytes: 12.5e6}
		l.noData.Store(true)
		seed := l.node(&l.m, l.data, all)
		d, start := t.TempDir(), time.Now()
		if e := nativeReceive(timeout(t, 5*time.Minute), l.link(), d); e != nil {
			t.Error(c.name, e)
		}
		t.Logf("member link, %-26s %s", c.name, mbps(float64(len(l.data))/time.Since(start).Seconds()))
		seed.close()
	}
}
