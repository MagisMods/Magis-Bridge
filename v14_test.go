package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// helperLab lets the emulated server also answer as a Tailscale helper at a
// different host name, which stays up when the sender goes offline.
func helperLab(t *testing.T, blocks int) (l *swarmLab, helper *httptest.Server) {
	l = newLab(t, blocks, 31)
	helper = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Only backup duties: the sender's own share is not served here.
		key, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		if rest == "peer" {
			serveHelper(w, r, key)
		} else if n := backupNode(key); n != nil {
			serveBackup(w, r, n, rest)
		} else {
			http.NotFound(w, r)
		}
	}))
	oldAfter, oldSuffix := helperAfter, helperSuffix
	helperAfter, helperSuffix = 400*time.Millisecond, strings.TrimPrefix(helper.URL, "https://127.0.0")
	pool := l.srv.Client().Transport.(*http.Transport).Clone()
	pool.TLSClientConfig.RootCAs.AddCert(helper.Certificate())
	http.DefaultTransport = pool
	mu.Lock()
	oldServer, oldNet := server, network
	server, network = helper.Config, State{Online: true, Link: helper.URL + "/"}
	mu.Unlock()
	applySettings(netSettings{Version: 1, Swarm: true, Helper: true})
	t.Cleanup(func() {
		mu.Lock()
		server, network = oldServer, oldNet
		mu.Unlock()
		helperAfter, helperSuffix = oldAfter, oldSuffix
		helper.CloseClientConnections()
		helper.Close()
	})
	return
}

// A new person joins, and another rejoins after a restart, while the sender is
// gone the whole time.
func TestJoinWhileSenderOffline(t *testing.T) {
	l, helper := helperLab(t, 5)
	seed := l.node(&l.m, l.data, all)
	l.until("helper announced", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(links[l.key].track.helpers()) == 1
	})
	mu.Lock()
	link := backupLink(l.link(), l.m.Hash, links[l.key].track.helpers())
	mu.Unlock()
	if link == "" || !strings.Contains(link, "#h=") {
		t.Fatal("no backup link")
	}
	l.noData.Store(true)
	// First run starts online and is interrupted.
	back := t.TempDir()
	bandwidth.down.set(8 << 20)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- nativeReceive(ctx, l.link(), back) }()
	l.until("some progress", func() bool { return seed.uploaded.Load() > chunkSize*2 })
	cancel()
	<-done
	bandwidth.down.set(0)
	l.offline.Store(true)
	l.srv.CloseClientConnections()
	if e := nativeReceive(timeout(t, 60*time.Second), l.link(), back); e != nil {
		t.Fatal("rejoin", e)
	}
	l.check(back)
	if loadKnown(l.link()).Hash != "" {
		t.Fatal("rejoin record left behind")
	}
	fresh := t.TempDir()
	if e := nativeReceive(timeout(t, 60*time.Second), l.link(), fresh); e == nil {
		t.Fatal("plain link worked without the sender or a record")
	}
	if e := nativeReceive(timeout(t, 60*time.Second), link, fresh); e != nil {
		t.Fatal("new person", e)
	}
	l.check(fresh)
	if l.payload.Load() != 0 {
		t.Fatal("sender supplied data")
	}
	// A helper offering a different file is ignored.
	other := l.m
	other.Hash = hexHash([]byte("other"))
	forged := strings.Replace(link, link[strings.Index(link, "h=")+2:strings.Index(link, "&b=")], strings.Split(backupLink("x", other.Hash, []string{helper.URL + "/"}), "h=")[1][:43], 1)
	if nativeReceive(timeout(t, 20*time.Second), forged, t.TempDir()) == nil {
		t.Fatal("substituted file accepted")
	}
}
func TestBackupLinks(t *testing.T) {
	h := hexHash([]byte("x"))
	l := backupLink("https://a.t.ts.net/k/", h, []string{"https://b.t.ts.net/", "https://c.t.ts.net/"})
	hash, b := linkBackups(l)
	if hash != h || len(b) != 2 || b[0] != "https://b.t.ts.net/" {
		t.Fatal(l, hash, b)
	}
	if u, e := nativeURL(l); e != nil || u.String() != "https://a.t.ts.net/k/" {
		t.Fatal(u, e)
	}
	for _, bad := range []string{"https://a.t.ts.net/k/#x", "https://a.t.ts.net/k/#h=short&b=b.t.ts.net", "https://a.t.ts.net/k/#h=" + strings.Repeat("A", 43) + "&b=evil.com"} {
		if _, e := nativeURL(bad); e == nil {
			t.Fatal("accepted", bad)
		}
	}
}

// Numbers survive a sender restart and are never given to someone else.
func TestSourceNumbers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.sources")
	who := []trackerCall{{ID: newPeerID(), Secret: token()}, {ID: newPeerID(), Secret: token()}}
	call := func(tr *swarmTracker, q trackerCall) int {
		q.Hash = "h"
		b, _ := json.Marshal(q)
		r := httptest.NewRequest("POST", "/", bytes.NewReader(b))
		r.Header.Set("X-Magis-Direct", "1")
		w := httptest.NewRecorder()
		tr.serve(w, r, "announce")
		var out trackerReply
		json.Unmarshal(w.Body.Bytes(), &out)
		return out.Serial
	}
	a := newTracker("k", "h", "", 1)
	a.loadNames(path)
	if call(a, who[0]) != 1 || call(a, who[1]) != 2 {
		t.Fatal("first numbers")
	}
	a.saveNames()
	b := newTracker("k", "h", "", 1)
	b.loadNames(path)
	if n := call(b, trackerCall{ID: newPeerID(), Secret: token()}); n != 3 {
		t.Fatal("number reused", n)
	}
	thief := who[0]
	thief.Secret = token()
	if n := call(b, thief); n != 4 {
		t.Fatal("number taken without its secret", n)
	}
	delete(b.peers, who[0].ID)
	b.names[who[0].ID] = a.names[who[0].ID]
	if call(b, who[1]) != 2 || call(b, who[0]) != 1 {
		t.Fatal("numbers lost")
	}
	helper := newTracker("k", "h", "", 1)
	helper.borrowed = true
	claim := who[1]
	claim.Serial = 2
	same := who[0]
	same.Serial = 2
	if call(helper, claim) != 2 || call(helper, same) == 2 {
		t.Fatal("backup numbering")
	}
}

// Members open extra lanes on a lossy path and keep the result correct.
func TestMemberLanes(t *testing.T) {
	old := laneWindow
	t.Cleanup(func() { laneWindow = old })
	laneWindow = 150 * time.Millisecond
	l := newLab(t, 10, 5)
	testAdapter = &linkNet{delay: 8 * time.Millisecond, loss: .004, bytes: 25e6}
	l.noData.Store(true)
	swarmPatience = time.Minute
	seed := l.node(&l.m, l.data, all)
	d := t.TempDir()
	done := make(chan error, 1)
	go func() { done <- nativeReceive(timeout(t, 120*time.Second), l.link(), d) }()
	most, drops := 0, 0
	for {
		select {
		case e := <-done:
			if e != nil {
				t.Fatal(e)
			}
			l.check(d)
			if most < 2 {
				t.Fatal("no extra lanes were used")
			}
			t.Logf("up to %d connections between two members", most)
			return
		case <-time.After(20 * time.Millisecond):
			for _, x := range seed.linkList() {
				most = max(most, len(x.lanes()))
				if n := x.lanes(); len(n) > 1 && drops < 3 && x.bytes.Load()+seed.uploaded.Load() > int64(drops+1)*8<<20 {
					drops++
					x.dropLane(n[len(n)-1]) // losing one must not matter
				}
			}
		}
	}
}

// Data inserted early in a large file shifts everything after it.
func TestDelta(t *testing.T) {
	for _, swarm := range []bool{false, true} {
		l := newLab(t, 1, 0)
		applySettings(netSettings{Version: 1, Swarm: swarm})
		root := filepath.Join(t.TempDir(), "Game")
		mine := filepath.Join(t.TempDir(), "Old")
		os.MkdirAll(root, 0700)
		os.MkdirAll(mine, 0700)
		old := make([]byte, 40<<20)
		rand.Read(old)
		extra := make([]byte, 300<<10+7)
		rand.Read(extra)
		now := append(append(append([]byte(nil), old[:9<<20+13]...), extra...), old[9<<20+13:]...)
		copy(now[30<<20:], []byte("patched here"))
		os.WriteFile(filepath.Join(root, "world.pak"), now, 0600)
		os.WriteFile(filepath.Join(root, "small.ini"), []byte("new"), 0600)
		os.WriteFile(filepath.Join(mine, "world.pak"), old, 0600)
		os.WriteFile(filepath.Join(mine, "small.ini"), []byte("old"), 0600)
		v, e := prepareFolder(root, nil)
		if e != nil {
			t.Fatal(e)
		}
		info, _ := os.Stat(root)
		hash := hexOf(v)
		mu.Lock()
		keep := currentZip
		currentZip = v
		links[l.key] = &publication{savedShare: savedShare{Key: l.key, Name: "Game", Hash: hash}, handler: downloadTest("Game.zip", l.key, info, hash), activity: &activity{}, track: newTracker(l.key, hash, "", len(v.blocks))}
		currentZip = keep
		mu.Unlock()
		out := t.TempDir()
		if e = nativeReceive(timeout(t, 60*time.Second), l.link(), out, mine); e != nil {
			t.Fatal(e)
		}
		b, _ := os.ReadFile(filepath.Join(out, "Game.zip"))
		if hexHash(b) != hash {
			t.Fatal("wrong result")
		}
		if x, _ := os.ReadFile(filepath.Join(mine, "world.pak")); !bytes.Equal(x, old) {
			t.Fatal("old copy modified")
		}
		got := float64(l.payload.Load()) / float64(len(b))
		t.Logf("swarm=%v: downloaded %.1f%% of the new version", swarm, got*100)
		if got > .15 {
			t.Fatal("delta saved too little")
		}
	}
}
func TestChunkBoundaries(t *testing.T) {
	b := make([]byte, 24<<20)
	rand.Read(b)
	list := func(b []byte) (ids map[chunkID]bool, n int) {
		ids = map[chunkID]bool{}
		var at int64
		eachChunk(context.Background(), bytes.NewReader(b), func(off int64, size int, id chunkID) {
			if off != at || size > chunkMax || size < chunkMin && off+int64(size) != int64(len(b)) {
				t.Fatal("chunk sizes", off, size)
			}
			at += int64(size)
			ids[id] = true
			n++
		})
		if at != int64(len(b)) {
			t.Fatal("coverage")
		}
		return
	}
	a, n := list(b)
	shifted, _ := list(append([]byte("x"), b...))
	same := 0
	for id := range a {
		if shifted[id] {
			same++
		}
	}
	if n < 40 || n > 250 || same < len(a)-4 {
		t.Fatal("boundaries moved", n, same)
	}
	if _, ok := parseChunks([]byte{1, 0, 0, 0}, 1); ok {
		t.Fatal("short list")
	}
	if _, ok := parseChunks(make([]byte, 20), 0); ok {
		t.Fatal("empty chunk")
	}
}

// Tailscale QUIC over an ordinary socket pair, with direct links blocked.
func TestTailnetRoute(t *testing.T) {
	l := newLab(t, 3, 8)
	applySettings(netSettings{Version: 1})
	oldPacket, oldAddr, oldPeer := tailnetPacket, tailnetAddress, peerPath
	tailnetPacket = func() (net.PacketConn, error) { return net.ListenPacket("udp4", "127.0.0.1:0") }
	defer func() { tailnetPacket, tailnetAddress = oldPacket, oldAddr; peerPath = oldPeer }()
	if tailnetAddress(net.IPv4(127, 0, 0, 1)) || tailnetAddress(net.IPv4(8, 8, 8, 8)) || !tailnetAddress(net.IPv4(100, 100, 1, 2)) {
		t.Fatal("address rule")
	}
	tailnetAddress = func(net.IP) bool { return true }
	peerPath = urlTransport(l.srv.Client().Transport.(*http.Transport))
	d := t.TempDir()
	if e := nativeReceive(timeout(t, 40*time.Second), l.link(), d); e != nil {
		t.Fatal(e)
	}
	l.check(d)
	if nativeJob.Status.Route != "Tailscale QUIC" || l.payload.Load() != 0 {
		t.Fatal("route", nativeJob.Status.Route, l.payload.Load())
	}
}

func urlTransport(t *http.Transport) func(context.Context, *url.URL) *http.Transport {
	return func(context.Context, *url.URL) *http.Transport { return t.Clone() }
}
