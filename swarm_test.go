package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/time/rate"
)

func hexHash(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

// swarmLab is a sender with switchable faults. Peers connect over loopback UDP.
type swarmLab struct {
	t        *testing.T
	key      string
	data     []byte
	m        nativeMeta
	srv      *httptest.Server
	path     string
	lim      *rate.Limiter // caps the sender's own upload
	payload  atomic.Int64
	noData   atomic.Bool // refuse pieces but keep introducing peers
	offline  atomic.Bool // drop every request
	requests atomic.Int64
}

func newLab(t *testing.T, blocks int, extra int) *swarmLab {
	l := &swarmLab{t: t, key: shortShareKey(), data: make([]byte, blocks*chunkSize+extra), lim: rate.NewLimiter(rate.Inf, 32768)}
	rand.Read(l.data)
	l.m = nativeMeta{Name: "game.bin", Size: int64(len(l.data)), Hash: hexHash(l.data)}
	for i := 0; i < len(l.data); i += chunkSize {
		l.m.Blocks = append(l.m.Blocks, hexHash(l.data[i:min(i+chunkSize, len(l.data))]))
	}
	l.path = filepath.Join(t.TempDir(), "game.bin")
	if e := os.WriteFile(l.path, l.data, 0600); e != nil {
		t.Fatal(e)
	}
	oldAdapter, oldPeriod, oldPatience, oldSettings, oldTransport, oldDir := testAdapter, announcePeriod, swarmPatience, activeSettings.Load(), http.DefaultTransport, seeds.dir
	testAdapter, announcePeriod, swarmPatience = &loopAdapter{}, 300*time.Millisecond, 8*time.Second
	applySettings(netSettings{Version: 1, Swarm: true})
	seeds.Lock()
	seeds.dir, seeds.loaded = t.TempDir(), false
	seeds.Unlock()
	t.Setenv("MAGIS_LOCAL_TEST", "yes")
	l.share()
	l.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l.requests.Add(1)
		if l.offline.Load() {
			panic(http.ErrAbortHandler)
		}
		if strings.HasSuffix(r.URL.Path, "/quic") || strings.HasSuffix(r.URL.Path, "/rtc") {
			http.Error(w, "blocked", 503)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/data") {
			if l.noData.Load() {
				http.Error(w, "unavailable", 503)
				return
			}
			w = labWriter{pacedWriter{w, l.lim}, &l.payload}
		}
		routeShare(w, r)
	}))
	http.DefaultTransport = l.srv.Client().Transport
	t.Cleanup(func() {
		seeds.Lock()
		for id, s := range seeds.all {
			s.halt("Stopped")
			delete(seeds.all, id)
		}
		seeds.dir, seeds.loaded = oldDir, false
		seeds.Unlock()
		seeds.closing.Wait()
		l.srv.CloseClientConnections()
		l.srv.Close()
		mu.Lock()
		delete(links, l.key)
		mu.Unlock()
		http.DefaultTransport = oldTransport
		testAdapter, announcePeriod, swarmPatience = oldAdapter, oldPeriod, oldPatience
		if oldSettings == nil {
			oldSettings = &netSettings{Version: 1}
		}
		applySettings(*oldSettings)
	})
	return l
}

type labWriter struct {
	pacedWriter
	n *atomic.Int64
}

func (w labWriter) Write(b []byte) (int, error) {
	n, e := w.pacedWriter.Write(b)
	w.n.Add(int64(n))
	return n, e
}
func (l *swarmLab) share() {
	info, _ := os.Stat(l.path)
	mu.Lock()
	defer mu.Unlock()
	old, v := blockHashes, currentZip
	blockHashes, currentZip = l.m.Blocks, nil
	links[l.key] = &publication{savedShare: savedShare{Key: l.key, Name: "game.bin", Hash: l.m.Hash}, handler: downloadTest(l.path, l.key, info, l.m.Hash), activity: &activity{}, track: newTracker(l.key, l.m.Hash, "", len(l.m.Blocks))}
	blockHashes, currentZip = old, v
}
func (l *swarmLab) link() string { return l.srv.URL + "/" + l.key + "/" }
func (l *swarmLab) partial(dir string) string {
	return filepath.Join(dir, "game.bin.magis-"+l.m.Hash[:16]+".partial")
}

// seedPartial writes a resumable download holding only the chosen pieces.
func (l *swarmLab) seedPartial(dir string, keep func(int) bool) {
	f, e := os.Create(l.partial(dir))
	if e != nil {
		l.t.Fatal(e)
	}
	defer f.Close()
	s := newStore(&l.m, fileReader(f))
	for i := range l.m.Blocks {
		if keep(i) {
			f.WriteAt(l.data[i*chunkSize:min((i+1)*chunkSize, len(l.data))], int64(i)*chunkSize)
			s.set(i, true)
		}
	}
	if e = saveCheckpoint(l.partial(dir), f, s); e != nil {
		l.t.Fatal(e)
	}
}
func (l *swarmLab) check(dir string) {
	l.t.Helper()
	b, e := os.ReadFile(filepath.Join(dir, "game.bin"))
	if e != nil || !bytes.Equal(b, l.data) {
		l.t.Fatal("result is not byte-identical", e, len(b))
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*.partial*")); len(left) > 0 {
		l.t.Fatal("temporary files left behind", left)
	}
}

// node joins the swarm directly with an in-memory copy.
func (l *swarmLab) node(m *nativeMeta, data []byte, keep func(int) bool) *swarmNode {
	s := newStore(m, func(i int, b []byte) error { copy(b, data[i*chunkSize:]); return nil })
	for i := range m.Blocks {
		if keep(i) {
			s.set(i, true)
		}
	}
	n := startNode(context.Background(), swarmClient(), l.link(), l.key, m, s)
	l.t.Cleanup(n.close)
	return n
}
func all(int) bool { return true }
func (l *swarmLab) until(what string, ok func() bool) {
	l.t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			l.t.Fatal("timed out waiting for " + what)
		}
	}
}
func timeout(t *testing.T, d time.Duration) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	t.Cleanup(cancel)
	return ctx
}

// Three downloads share one slow sender. Trading pieces must move less data
// from the sender than three separate downloads would.
func TestSwarmManyDownloaders(t *testing.T) {
	l := newLab(t, 12, 777)
	l.lim.SetLimit(12 << 20)
	var wg sync.WaitGroup
	dirs := []string{t.TempDir(), t.TempDir(), t.TempDir()}
	ctx := timeout(t, 60*time.Second)
	for _, d := range dirs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if e := nativeReceive(ctx, l.link(), d); e != nil {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	for _, d := range dirs {
		l.check(d)
	}
	copies := float64(l.payload.Load()) / float64(len(l.data))
	t.Logf("sender uploaded %.2f copies for 3 downloads", copies)
	if copies > 2.6 {
		t.Fatal("peers did not share the load")
	}
}

// The sender disappears after two peers meet. Together they hold every piece.
func TestSwarmSenderOffline(t *testing.T) {
	l := newLab(t, 8, 5)
	l.noData.Store(true)
	a, b := t.TempDir(), t.TempDir()
	l.seedPartial(a, func(i int) bool { return i%2 == 0 })
	n := l.node(&l.m, l.data, func(i int) bool { return i%2 == 1 })
	done := make(chan error, 1)
	bandwidth.down.set(6 << 20)
	defer bandwidth.down.set(0)
	go func() { done <- nativeReceive(timeout(t, 60*time.Second), l.link(), a) }()
	l.until("peers to connect", func() bool { return len(n.linkList()) == 1 })
	l.offline.Store(true)
	l.srv.CloseClientConnections()
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	l.check(a)
	if l.payload.Load() != 0 {
		t.Fatal("sender supplied data")
	}
	_ = b
}

// Pieces absent from every reachable source must end with progress retained.
func TestSwarmMissingPieces(t *testing.T) {
	l := newLab(t, 4, 0)
	l.noData.Store(true)
	swarmPatience = 2 * time.Second
	d := t.TempDir()
	l.node(&l.m, l.data, func(i int) bool { return i != 2 })
	e := nativeReceive(timeout(t, 60*time.Second), l.link(), d)
	if e == nil || !strings.Contains(e.Error(), "retained") {
		t.Fatal(e)
	}
	info, _ := os.Stat(l.partial(d))
	have, ok := loadCheckpoint(l.partial(d), info.Size(), &l.m)
	if !ok || have.count() != 3 || have.has(2) {
		t.Fatal("progress lost", ok, have)
	}
	l.noData.Store(false)
	if e = nativeReceive(timeout(t, 60*time.Second), l.link(), d); e != nil {
		t.Fatal(e)
	}
	l.check(d)
	if l.payload.Load() != chunkSize {
		t.Fatal("re-downloaded saved pieces", l.payload.Load())
	}
}

// A hostile peer advertises everything and sends altered pieces.
func TestSwarmQuarantine(t *testing.T) {
	l := newLab(t, 6, 0)
	l.lim.SetLimit(10 << 20)
	bad := append([]byte(nil), l.data...)
	m := l.m
	m.Blocks = nil
	for i := range l.m.Blocks {
		bad[i*chunkSize+9] ^= 1
		m.Blocks = append(m.Blocks, hexHash(bad[i*chunkSize:(i+1)*chunkSize]))
	}
	evil := l.node(&m, bad, all)
	d := t.TempDir()
	before := evil.uploaded.Load()
	done := make(chan error, 1)
	go func() { done <- nativeReceive(timeout(t, 60*time.Second), l.link(), d) }()
	var node *swarmNode
	l.until("quarantine", func() bool {
		if n := nativeJob.node.Load(); n != nil {
			node = n
		}
		if node == nil {
			return false
		}
		node.mu.Lock()
		defer node.mu.Unlock()
		return node.banned[evil.id]
	})
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	l.check(d)
	if evil.uploaded.Load() == before {
		t.Fatal("hostile peer was never used, so nothing was tested")
	}
	if len(evil.linkList()) != 0 {
		t.Fatal("blocked peer reconnected")
	}
}

// Interrupt repeatedly, damage a saved piece and damage the piece map.
func TestSwarmInterruptions(t *testing.T) {
	l := newLab(t, 14, 0)
	l.lim.SetLimit(40 << 20)
	d := t.TempDir()
	for range 3 {
		ctx, cancel := context.WithCancel(context.Background())
		mark := l.payload.Load()
		go func() {
			for l.payload.Load() < mark+4*chunkSize {
				time.Sleep(time.Millisecond)
			}
			cancel()
		}()
		if e := nativeReceive(ctx, l.link(), d); e == nil {
			break
		}
	}
	info, e := os.Stat(l.partial(d))
	if e != nil {
		t.Fatal(e)
	}
	have, ok := loadCheckpoint(l.partial(d), info.Size(), &l.m)
	if !ok || have.count() == 0 {
		t.Fatal("no checkpoint survived")
	}
	damaged := 0
	for !have.has(damaged) {
		damaged++
	}
	f, _ := os.OpenFile(l.partial(d), os.O_RDWR, 0)
	f.WriteAt([]byte("damage"), int64(damaged)*chunkSize+100)
	f.Close()
	e = nativeReceive(timeout(t, 60*time.Second), l.link(), d)
	if e == nil || !strings.Contains(e.Error(), "discarded") {
		t.Fatal("damage was not caught", e)
	}
	if _, e = os.Stat(filepath.Join(d, "game.bin")); e == nil {
		t.Fatal("damaged file was finalized")
	}
	mark := l.payload.Load()
	if e = nativeReceive(timeout(t, 60*time.Second), l.link(), d); e != nil {
		t.Fatal(e)
	}
	l.check(d)
	if got := l.payload.Load() - mark; got != chunkSize {
		t.Fatal("repair should fetch one piece", got)
	}
	// An unreadable or foreign map falls back to rehashing the partial file.
	d = t.TempDir()
	l.seedPartial(d, func(i int) bool { return i < 5 })
	os.WriteFile(checkpointPath(l.partial(d)), []byte(`{"Version":1,"Hash":"stale"`), 0600)
	mark = l.payload.Load()
	if e = nativeReceive(timeout(t, 60*time.Second), l.link(), d); e != nil {
		t.Fatal(e)
	}
	l.check(d)
	if got := l.payload.Load() - mark; got != int64(len(l.data)-5*chunkSize) {
		t.Fatal("full recheck did not reuse pieces", got)
	}
}
func TestSwarmSenderControls(t *testing.T) {
	l := newLab(t, 6, 0)
	l.lim.SetLimit(6 << 20)
	d := t.TempDir()
	run := func() chan error {
		done := make(chan error, 1)
		go func() { done <- nativeReceive(timeout(t, 60*time.Second), l.link(), d) }()
		return done
	}
	done := run()
	peer := l.node(&l.m, l.data, func(i int) bool { return i < 1 })
	l.until("transfer", func() bool { return l.payload.Load() > 2<<20 && len(peer.linkList()) == 1 })
	mu.Lock()
	links[l.key].savedShare.Key = l.key
	pauseLink(l.key)
	mu.Unlock()
	l.until("peer to hear the pause", func() bool { return peer.state.Load() == ownerStopped })
	l.until("downloader to wait", func() bool {
		nativeJob.Lock()
		defer nativeJob.Unlock()
		return nativeJob.Status.Phase == "Waiting for sender"
	})
	l.share()
	l.until("swarm to resume", func() bool { return peer.state.Load() == ownerOnline })
	mu.Lock()
	if e := removeLink(l.key); e != nil {
		t.Error(e)
	}
	mu.Unlock()
	e := <-done
	if e == nil || !strings.Contains(e.Error(), "removed this link") {
		t.Fatal(e)
	}
	l.until("peer to disconnect", func() bool { return len(peer.linkList()) == 0 && peer.state.Load() == ownerRevoked })
}

// With swarm off on either side the original single-source path is used.
func TestSwarmFallback(t *testing.T) {
	l := newLab(t, 3, 1)
	applySettings(netSettings{Version: 1})
	d := t.TempDir()
	if e := nativeReceive(timeout(t, 30*time.Second), l.link(), d); e != nil {
		t.Fatal(e)
	}
	l.check(d)
	res, e := l.srv.Client().Post(l.link()+"swarm/announce", "application/json", strings.NewReader("{}"))
	if e != nil || res.StatusCode != 404 || res.Header.Get("X-Magis-Swarm") != "" {
		t.Fatal("swarm reachable while disabled", e)
	}
	res.Body.Close()
}
func TestSwarmDiskFailure(t *testing.T) {
	l := newLab(t, 3, 0)
	d := t.TempDir()
	path := filepath.Join(d, "x.partial")
	os.WriteFile(path, nil, 0600)
	f, _ := os.Open(path) // read-only handle, so every write fails
	defer f.Close()
	n := startNode(context.Background(), swarmClient(), l.link(), l.key, &l.m, newStore(&l.m, fileReader(f)))
	defer n.close()
	e := swarmTransfer(timeout(t, 20*time.Second), n, l.srv.Client(), l.link(), path, f, nil, nil)
	if e == nil || !strings.Contains(e.Error(), "Could not save") {
		t.Fatal(e)
	}
}

// Offers travel through a shared neighbor once the sender is unreachable.
func TestSwarmPeerIntroductions(t *testing.T) {
	l := newLab(t, 3, 0)
	a := l.node(&l.m, l.data, func(i int) bool { return i == 0 })
	b := l.node(&l.m, l.data, func(i int) bool { return i == 1 })
	c := l.node(&l.m, l.data, func(i int) bool { return i == 2 })
	l.until("full mesh", func() bool {
		return len(a.linkList()) == 2 && len(b.linkList()) == 2 && len(c.linkList()) == 2
	})
	l.offline.Store(true)
	l.srv.CloseClientConnections()
	l.until("offline state", func() bool { return a.state.Load() == ownerOffline && c.state.Load() == ownerOffline })
	for _, x := range a.linkList() {
		if x.id == c.id {
			a.detach(x)
		}
	}
	linked := func(n *swarmNode, id string) bool {
		n.mu.Lock()
		defer n.mu.Unlock()
		return n.links[id] != nil
	}
	l.until("the link to drop", func() bool { return !linked(c, a.id) })
	l.until("reconnection through the neighbor", func() bool { return linked(a, c.id) && linked(c, a.id) })
}
func TestSwarmAuthorization(t *testing.T) {
	l := newLab(t, 2, 0)
	n := l.node(&l.m, l.data, all)
	l.until("announce", func() bool { return n.serial.Load() > 0 })
	call := func(path string, q trackerCall) int {
		b, _ := json.Marshal(q)
		r, _ := http.NewRequest("POST", l.srv.URL+path, bytes.NewReader(b))
		r.Header.Set("X-Magis-Direct", "1")
		res, e := l.srv.Client().Do(r)
		if e != nil {
			t.Fatal(e)
		}
		res.Body.Close()
		return res.StatusCode
	}
	good := trackerCall{ID: newPeerID(), Secret: token(), Hash: l.m.Hash}
	at := "/" + l.key + "/swarm/"
	if call("/"+shortShareKey()+"/swarm/announce", good) != 404 {
		t.Fatal("unknown link accepted")
	}
	stale := good
	stale.Hash = hexHash([]byte("old"))
	if call(at+"announce", stale) != 409 {
		t.Fatal("stale manifest accepted")
	}
	stolen := good
	stolen.ID = n.id
	if call(at+"announce", stolen) != 403 {
		t.Fatal("peer identity taken over")
	}
	if call(at+"poll", good) != 412 || call(at+"announce", good) != 200 {
		t.Fatal("registration")
	}
	sig := &swarmSignal{From: good.ID, To: n.id, Kind: "offer", Body: []byte(`{}`)}
	sig.MAC = sig.mac(swarmSecret("another key", l.m.Hash, ""))
	forged := good
	forged.Signal = sig
	if call(at+"signal", forged) != 404 {
		t.Fatal("forged signal relayed")
	}
	sig.From = n.id
	sig.MAC = sig.mac(swarmSecret(l.key, l.m.Hash, ""))
	if call(at+"signal", forged) != 404 {
		t.Fatal("signal relayed for another peer")
	}
	codes := map[int]int{}
	for range trackerPeers + 5 {
		codes[call(at+"announce", trackerCall{ID: newPeerID(), Secret: token(), Hash: l.m.Hash})]++
	}
	if codes[503] == 0 || codes[200] > trackerPeers {
		t.Fatal("swarm size not bounded", codes)
	}
	flood := map[int]int{}
	for range 90 {
		flood[call(at+"announce", good)]++
	}
	if flood[429] == 0 {
		t.Fatal("no request limit", flood)
	}
}

func seedStatus() (status string, live *swarmNode) {
	seeds.Lock()
	defer seeds.Unlock()
	for _, s := range seeds.all {
		return s.status, s.node
	}
	return "", nil
}

// A finished download keeps seeding, survives a restart and stops on request.
func TestKeepSeeding(t *testing.T) {
	l := newLab(t, 5, 3)
	applySettings(netSettings{Version: 1, Swarm: true, KeepSeeding: true})
	first := t.TempDir()
	if e := nativeReceive(timeout(t, 60*time.Second), l.link(), first); e != nil {
		t.Fatal(e)
	}
	l.check(first)
	if st, _ := seedStatus(); st != "Seeding" {
		t.Fatal(st)
	}
	seeds.Lock()
	for _, s := range seeds.all {
		s.halt("Stopped")
	}
	seeds.loaded = false
	seeds.Unlock()
	refreshSeeds()
	l.until("seed to restart", func() bool { st, _ := seedStatus(); return st == "Seeding" })
	l.noData.Store(true)
	mark := l.payload.Load()
	second := t.TempDir()
	if e := nativeReceive(timeout(t, 60*time.Second), l.link(), second); e != nil {
		t.Fatal(e)
	}
	l.check(second)
	if l.payload.Load() != mark {
		t.Fatal("sender was used")
	}
	applySettings(netSettings{Version: 1, Swarm: true})
	refreshSeeds()
	if st, n := seedStatus(); st != "Stopped" || n != nil {
		t.Fatal("still seeding", st)
	}
}

// Existing files seed only pieces that match, and are never modified.
func TestAddExisting(t *testing.T) {
	l := newLab(t, 4, 0)
	if addSeed(timeout(t, time.Second), l.link(), l.path, "") == nil {
		t.Fatal("seeding started without consent")
	}
	applySettings(netSettings{Version: 1, Swarm: true, KeepSeeding: true})
	mine := append([]byte(nil), l.data...)
	mine[chunkSize+7] ^= 1
	path := filepath.Join(t.TempDir(), "renamed.dat")
	os.WriteFile(path, mine, 0600)
	if e := addSeed(timeout(t, 20*time.Second), l.link(), path, ""); e != nil {
		t.Fatal(e)
	}
	l.until("check", func() bool { st, _ := seedStatus(); return st == "Seeding" })
	_, n := seedStatus()
	if _, count, _, _ := n.store.snapshot(); count != 3 || n.store.has(1) {
		t.Fatal("wrong pieces offered", count)
	}
	// A piece altered after the check is withdrawn instead of being sent.
	f, _ := os.OpenFile(path, os.O_RDWR, 0)
	f.WriteAt([]byte{mine[5] ^ 1}, 5)
	f.Close()
	if n.store.verified(0, make([]byte, chunkSize)) == nil || n.store.has(0) {
		t.Fatal("changed piece served")
	}
	d := t.TempDir()
	if e := nativeReceive(timeout(t, 60*time.Second), l.link(), d); e != nil {
		t.Fatal(e)
	}
	l.check(d)
	short := filepath.Join(t.TempDir(), "short")
	os.WriteFile(short, []byte("x"), 0600)
	if addSeed(timeout(t, 5*time.Second), l.link(), short, "") == nil {
		t.Fatal("wrong size accepted")
	}
}

// Peers join and leave throughout the transfer.
func TestSwarmChurn(t *testing.T) {
	l := newLab(t, 16, 1234)
	l.lim.SetLimit(8 << 20)
	bandwidth.up.set(40 << 20)
	defer bandwidth.up.set(0)
	d := t.TempDir()
	ctx := timeout(t, 90*time.Second)
	done := make(chan error, 1)
	go func() { done <- nativeReceive(ctx, l.link(), d) }()
	for i := 0; ; i++ {
		n := l.node(&l.m, l.data, func(b int) bool { return b%3 == i%3 })
		select {
		case e := <-done:
			if e != nil {
				t.Fatal(e)
			}
			l.check(d)
			t.Logf("%d peers came and went; sender supplied %.0f%%", i, float64(l.payload.Load())*100/float64(len(l.data)))
			return
		case <-time.After(700 * time.Millisecond):
			n.close()
		}
	}
}
func TestBitsAndManifest(t *testing.T) {
	if (bitset{0xff}).valid(5) || !(bitset{0x1f}).valid(5) || (bitset{1, 1}).valid(5) || !newBits(0).valid(0) {
		t.Fatal("piece map validation")
	}
	for _, name := range []string{"..", "a/b", `a\b`, "C:x", ""} {
		if validManifest(&nativeMeta{Name: name, Hash: hexHash(nil)}) == nil {
			t.Fatal("unsafe name accepted", name)
		}
	}
}
