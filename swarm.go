package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/ice/v4"
	quic "github.com/quic-go/quic-go"
)

const (
	maxLinks      = 12
	maxHandshakes = 4
)

// What a peer currently knows about the sender's link.
const (
	ownerUnknown int32 = iota
	ownerOnline
	ownerOffline
	ownerStopped
	ownerRevoked
)

var ownerLabels = map[int32]string{ownerUnknown: "Connecting", ownerOnline: "Online", ownerOffline: "Offline", ownerStopped: "Paused by sender", ownerRevoked: "Link removed"}
var announcePeriod = 5 * time.Second
var nodeUplink func() *throttle

type knownPeer struct {
	serial, have, fails int
	speed               int64
	base                string
	first               time.Time
	seen, retry         time.Time
}

// swarmNode is this app's membership in one share's private swarm.
type swarmNode struct {
	base, id, token string
	key             string
	secret          []byte
	m               *nativeMeta
	store           *blockStore
	client          *http.Client
	ctx             context.Context
	cancel          context.CancelFunc
	state           atomic.Int32
	serial          atomic.Int32
	uploaded        atomic.Int64
	seeding         atomic.Bool
	job             atomic.Pointer[string]
	given           atomic.Pointer[bitset]
	backup          atomic.Pointer[string] // meeting point in use while the sender is offline
	track           *swarmTracker          // used when others meet here
	rounds          int
	auth            string    // stretched link password
	uplink          *throttle // emulated upload speed in tests
	wake            chan struct{}
	handshakes      chan struct{}
	wait            sync.WaitGroup

	mu      sync.Mutex
	links   map[string]*peerLink
	known   map[string]*knownPeer
	banned  map[string]bool
	pending map[string]chan handshake
	spare   []string             // backup meeting points from the link or last run
	resting map[string]time.Time // backups that just failed
	guests  map[string]*peerLink // people using this app as an HTTPS helper
	closed  bool
}

func startNode(ctx context.Context, client *http.Client, base, key string, m *nativeMeta, store *blockStore, who ...identity) *swarmNode {
	var me identity
	if len(who) > 0 {
		me = who[0]
	}
	me = me.clean()
	auth := linkAuth(key)
	n := &swarmNode{auth: auth, base: base, key: key, id: me.ID, token: me.Token, spare: me.Backups, resting: map[string]time.Time{}, track: newTracker(key, m.Hash, auth, len(m.Blocks)), secret: swarmSecret(key, m.Hash, auth), m: m, store: store, client: client,
		wake: make(chan struct{}, 1), handshakes: make(chan struct{}, maxHandshakes),
		links: map[string]*peerLink{}, known: map[string]*knownPeer{}, banned: map[string]bool{}, pending: map[string]chan handshake{}}
	n.track.borrowed = true
	if nodeUplink != nil {
		n.uplink = nodeUplink()
	}
	n.ctx, n.cancel = context.WithCancel(ctx)
	helperNodes.Store(n.id, n)
	go startHelper()
	for _, f := range []func(){n.announceLoop, n.pollLoop, n.linkLoop} {
		n.wait.Add(1)
		go func() { defer n.wait.Done(); f() }()
	}
	return n
}
func (n *swarmNode) close() {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return
	}
	n.closed = true
	helperNodes.Delete(n.id)
	links := n.links
	n.links = map[string]*peerLink{}
	n.mu.Unlock()
	n.cancel()
	for _, l := range links {
		l.close()
	}
	n.wait.Wait()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if n.state.Load() == ownerOnline {
		n.call(ctx, "leave", trackerCall{})
	}
}
func (n *swarmNode) poke() {
	select {
	case n.wake <- struct{}{}:
	default:
	}
}

// call talks to the meeting point on the sender's link.
func (n *swarmNode) call(ctx context.Context, action string, q trackerCall) (trackerReply, error) {
	var out trackerReply
	q.ID, q.Secret, q.Hash = n.id, n.token, n.m.Hash
	b, _ := json.Marshal(q)
	if base := n.backup.Load(); base != nil && action != "announce" {
		return n.callAt(ctx, *base, action, q)
	}
	r, e := http.NewRequestWithContext(ctx, "POST", n.base+"swarm/"+action, bytes.NewReader(b))
	if e != nil {
		return out, e
	}
	r.Header.Set("X-Magis-Direct", "1")
	r.Header.Set("Content-Type", "application/json")
	res, e := n.client.Do(r)
	if e != nil {
		if ctx.Err() == nil {
			n.setState(ownerOffline)
		}
		return out, e
	}
	defer res.Body.Close()
	switch res.Header.Get("X-Magis-Share") {
	case "stopped", "password": // a changed password pauses this app until it is entered
		n.setState(ownerStopped)
	case "revoked", "expired":
		n.setState(ownerRevoked)
	default:
		if res.StatusCode == 200 {
			n.setState(ownerOnline)
		} else if res.StatusCode >= 500 || res.StatusCode == 404 && action == "announce" {
			n.setState(ownerOffline)
		}
	}
	if res.StatusCode != 200 {
		return out, fmt.Errorf("meeting point returned %d", res.StatusCode)
	}
	return out, readJSON(res.Body, trackerMailbox*signalLimit*2, &out)
}
func (n *swarmNode) setState(v int32) {
	old := n.state.Swap(v)
	if old == v {
		return
	}
	writeLog("SWARM", n.m.Name, "Sender "+ownerLabels[v])
	if v == ownerRevoked {
		n.mu.Lock()
		for _, l := range n.links {
			go l.close()
		}
		n.mu.Unlock()
	}
	n.poke()
}
func (n *swarmNode) pause(d time.Duration) bool {
	select {
	case <-n.ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
func (n *swarmNode) announceLoop() {
	for {
		if expired(n.m.Expires) {
			n.setState(ownerRevoked)
			return
		}
		_, have, _, _ := n.store.snapshot()
		var out trackerReply
		e := fmt.Errorf("sender offline")
		// While a backup works, only check on the sender now and then.
		if n.rounds++; n.backup.Load() == nil || n.rounds%4 == 0 {
			ctx, cancel := context.WithTimeout(n.ctx, 15*time.Second)
			out, e = n.call(ctx, "announce", n.report(have))
			cancel()
			if n.state.Load() == ownerRevoked {
				return
			}
			if st := n.state.Load(); st != ownerOffline {
				n.backup.Store(nil)
			}
		}
		if e != nil && n.state.Load() == ownerOffline {
			out, e = n.findBackup(n.report(have))
		}
		wait := announcePeriod
		if e != nil {
			wait *= 2
		} else {
			n.serial.Store(int32(out.Serial))
			if out.Given.valid(len(n.m.Blocks)) {
				n.given.Store(&out.Given)
			}
			n.mu.Lock()
			for _, p := range out.Peers[:min(len(out.Peers), trackerList)] {
				n.learn(p)
			}
			n.mu.Unlock()
		}
		if n.seeding.Load() {
			wait *= 3
		}
		if !n.pause(wait) {
			return
		}
	}
}

// learn records a possible peer. Caller holds mu.
func (n *swarmNode) learn(p swarmPeer) {
	if !validPeerID(p.ID) || p.ID == n.id || n.banned[p.ID] {
		return
	}
	k := n.known[p.ID]
	if k == nil {
		if len(n.known) >= trackerPeers {
			for id, x := range n.known {
				if n.links[id] == nil && time.Since(x.seen) > time.Minute {
					delete(n.known, id)
				}
			}
			if len(n.known) >= trackerPeers {
				return
			}
		}
		k = &knownPeer{first: time.Now()}
		n.known[p.ID] = k
	}
	k.seen = time.Now()
	if p.Serial > 0 {
		k.serial, k.have, k.speed, k.base = p.Serial, p.Have, p.Speed, ""
		if validHelper(p.Base) {
			k.base = p.Base
		}
	}
	if l := n.links[p.ID]; l != nil && p.Serial > 0 {
		l.mu.Lock()
		l.serial = p.Serial
		l.mu.Unlock()
	}
}
func (n *swarmNode) pollLoop() {
	for {
		if n.serial.Load() == 0 {
			if !n.pause(100 * time.Millisecond) {
				return
			}
			continue
		}
		ctx, cancel := context.WithTimeout(n.ctx, 35*time.Second)
		out, e := n.call(ctx, "poll", trackerCall{})
		cancel()
		if n.state.Load() == ownerRevoked {
			return
		}
		for i := range out.Signals {
			n.receiveSignal(&out.Signals[i])
		}
		if e != nil && !n.pause(announcePeriod) {
			return
		}
	}
}
func (n *swarmNode) receiveSignal(s *swarmSignal) bool {
	if !s.valid(n.secret) || s.To != n.id {
		return false
	}
	var h handshake
	if json.Unmarshal(s.Body, &h) != nil {
		return false
	}
	if s.Kind == "answer" {
		from := s.From
		if h.Lane {
			from += "#"
		}
		n.mu.Lock()
		ch := n.pending[from]
		n.mu.Unlock()
		if ch != nil {
			select {
			case ch <- h:
			default:
			}
		}
		return ch != nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if h.Lane {
		l := n.links[s.From]
		if n.closed || n.banned[s.From] || l == nil || l.conn == nil {
			return false
		}
	} else if s.From >= n.id || n.closed || n.banned[s.From] || n.direct(s.From) || len(n.links) >= maxLinks || n.state.Load() == ownerRevoked {
		return false
	}
	select {
	case n.handshakes <- struct{}{}:
	default:
		return false
	}
	n.wait.Add(1)
	go func() {
		defer n.wait.Done()
		defer func() { <-n.handshakes }()
		n.answer(s.From, h)
	}()
	return true
}

// send delivers a signed offer or answer through the sender when reachable,
// or through a peer that both sides are already connected to.
func (n *swarmNode) send(ctx context.Context, to, kind string, h handshake) error {
	body, _ := json.Marshal(h)
	s := &swarmSignal{From: n.id, To: to, Kind: kind, Body: body}
	s.MAC = s.mac(n.secret)
	n.mu.Lock()
	near := n.links[to]
	n.mu.Unlock()
	if near != nil && near.conn != nil { // extra lanes need no third party
		if _, _, release, e := near.ask(ctx, peerRequest{Op: "signal", Signal: s}, 4096); e == nil {
			release()
			return nil
		}
	}
	if n.state.Load() != ownerOffline || n.backup.Load() != nil {
		if _, e := n.call(ctx, "signal", trackerCall{Signal: s}); e == nil {
			return nil
		}
	}
	for _, l := range n.linkList() {
		l.mu.Lock()
		near := false
		for _, id := range l.near {
			near = near || id == to
		}
		l.mu.Unlock()
		if near {
			if _, _, release, e := l.ask(ctx, peerRequest{Op: "signal", Signal: s}, 4096); e == nil {
				release()
				return nil
			}
		}
	}
	return fmt.Errorf("no route to peer")
}

// relay forwards at most one hop, and only for the peer that signed it.
func (n *swarmNode) relay(from *peerLink, s *swarmSignal) bool {
	if !s.valid(n.secret) {
		return false
	}
	if s.To == n.id {
		return n.receiveSignal(s)
	}
	if s.From != from.id {
		return false
	}
	n.mu.Lock()
	to := n.links[s.To]
	n.mu.Unlock()
	if to == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(n.ctx, 5*time.Second)
	defer cancel()
	_, _, release, e := to.ask(ctx, peerRequest{Op: "signal", Signal: s}, 4096)
	if e == nil {
		release()
	}
	return e == nil
}

// connect dials a peer. The lower ID always dials, so two peers never race.
func (n *swarmNode) connect(id string) error { return n.dialPeer(id, false) }

// dialPeer opens a first connection, or an extra lane on an existing link.
func (n *swarmNode) dialPeer(id string, lane bool) error {
	ctx, cancel := context.WithTimeout(n.ctx, 20*time.Second)
	defer cancel()
	adapter := ""
	if lane {
		n.mu.Lock()
		l := n.links[id]
		n.mu.Unlock()
		if l == nil {
			return fmt.Errorf("link closed")
		}
		used := []string{l.adapter}
		for range l.lanes()[1:] {
			used = append(used, laneAdapter(used))
		}
		adapter = laneAdapter(used)
	}
	a, h, e := gatherOn(ctx, adapter)
	if e != nil {
		return e
	}
	ok := false
	defer func() {
		if !ok {
			a.Close()
		}
	}()
	own, e := newCertificate()
	if e != nil {
		return e
	}
	h.Cert, h.Lane, h.Parts, h.Repair = own.Certificate[0], lane, true, true
	ch, slot := make(chan handshake, 1), id
	if lane {
		slot += "#"
	}
	n.mu.Lock()
	n.pending[slot] = ch
	n.mu.Unlock()
	defer func() { n.mu.Lock(); delete(n.pending, slot); n.mu.Unlock() }()
	if e = n.send(ctx, id, "offer", h); e != nil {
		return e
	}
	var remote handshake
	select {
	case remote = <-ch:
	case <-ctx.Done():
		return ctx.Err()
	}
	if e = remote.apply(a); e != nil {
		return e
	}
	conn, e := a.Dial(ctx, remote.User, remote.Pass)
	if e != nil {
		return e
	}
	pipe, size := wrapPath(conn, remote.Repair)
	c, e := quic.Dial(ctx, pipe, conn.RemoteAddr(), pinned(own, remote.Cert), sizedConfig(size))
	if e != nil {
		pipe.Close()
		return e
	}
	ok = true
	n.join(id, a, pipe, c, lane, remote.Parts)
	return nil
}
func (n *swarmNode) answer(id string, remote handshake) {
	ctx, cancel := context.WithTimeout(n.ctx, 20*time.Second)
	defer cancel()
	a, h, e := gather(ctx)
	if e != nil {
		return
	}
	ok := false
	defer func() {
		if !ok {
			a.Close()
		}
	}()
	own, e := newCertificate()
	if e != nil || remote.apply(a) != nil {
		return
	}
	h.Cert, h.Lane, h.Parts, h.Repair = own.Certificate[0], remote.Lane, true, remote.Repair
	if n.send(ctx, id, "answer", h) != nil {
		return
	}
	conn, e := a.Accept(ctx, remote.User, remote.Pass)
	if e != nil {
		return
	}
	pipe, size := wrapPath(conn, h.Repair)
	ln, e := quic.Listen(pipe, pinned(own, remote.Cert), sizedConfig(size))
	if e != nil {
		pipe.Close()
		return
	}
	c, e := ln.Accept(ctx)
	if e != nil {
		ln.Close()
		pipe.Close()
		return
	}
	context.AfterFunc(c.Context(), func() { ln.Close() })
	ok = true
	n.join(id, a, pipe, c, remote.Lane, remote.Parts)
}

// join files a finished connection as a new link or as a lane of one.
func (n *swarmNode) join(id string, a *ice.Agent, pipe net.PacketConn, c *quic.Conn, lane, parts bool) {
	protectPath(pipe, c)
	p := &peerLane{conn: c, end: func() { pipe.Close(); a.Close() }}
	if lane {
		n.attachLane(id, p)
		return
	}
	numbered, _ := pipe.(*repairConn)
	n.attach(&peerLink{id: id, conn: c, paths: []*peerLane{p}, pipe: numbered, split: parts, adapter: adapterOf(a)})
}
func (n *swarmNode) attach(l *peerLink) {
	l.slots = make(chan struct{}, 2)
	l.parts = make(chan struct{}, 2*maxPeerLanes)
	l.since = time.Now()
	if l.conn != nil {
		l.life = l.conn.Context()
	}
	n.mu.Lock()
	if old := n.links[l.id]; old != nil && old.conn == nil && l.conn != nil {
		delete(n.links, l.id) // a direct link replaces the HTTPS helper
		go old.close()
	}
	if n.closed || n.links[l.id] != nil || len(n.links) >= maxLinks || n.banned[l.id] || n.state.Load() == ownerRevoked {
		n.mu.Unlock()
		l.close()
		return
	}
	n.links[l.id] = l
	if l.conn != nil && l.split && !n.store.complete() {
		n.wait.Add(1)
		go func() { defer n.wait.Done(); n.tunePeer(l) }()
	}
	if k := n.known[l.id]; k != nil {
		k.fails = 0
		l.serial = k.serial
	}
	n.mu.Unlock()
	writeLog("SWARM", n.m.Name, fmt.Sprintf("Source %05d connected%s", l.number(), l.how()))
	if l.conn != nil {
		go watchQUIC(l.conn, "Swarm peer")
		go n.serveStreams(l, l.conn)
	}
	go func() {
		<-l.life.Done()
		n.detach(l)
	}()
	n.poke()
}
func (n *swarmNode) detach(l *peerLink) {
	l.close()
	n.mu.Lock()
	gone := n.links[l.id] == l
	if gone {
		delete(n.links, l.id)
		if k := n.known[l.id]; k != nil {
			k.retry = time.Now().Add(5 * time.Second)
		}
	}
	n.mu.Unlock()
	if gone {
		writeLog("SWARM", n.m.Name, fmt.Sprintf("Source %05d disconnected", l.number()))
		n.poke()
	}
}

// quarantine drops a peer for the rest of this transfer. Links are encrypted,
// so a mismatched piece cannot be ordinary network damage.
func (n *swarmNode) quarantine(l *peerLink) {
	n.mu.Lock()
	n.banned[l.id] = true
	delete(n.known, l.id)
	n.mu.Unlock()
	writeLog("ERROR", n.m.Name, fmt.Sprintf("Source %05d sent an invalid piece and was blocked for this transfer", l.number()))
	n.detach(l)
}
func (n *swarmNode) linkList() []*peerLink {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]*peerLink, 0, len(n.links))
	for _, l := range n.links {
		out = append(out, l)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out
}
func (n *swarmNode) neighbors(except string) []string {
	var out []string
	for _, l := range n.linkList() {
		if l.id != except {
			out = append(out, l.id)
		}
	}
	return out
}

// linkLoop keeps piece maps fresh and fills free connection slots. Failed
// peers back off from 15 seconds to 10 minutes.
func (n *swarmNode) linkLoop() {
	for {
		if n.state.Load() == ownerRevoked {
			return
		}
		links := n.linkList()
		var refreshing sync.WaitGroup
		for _, l := range links {
			// Seeds need no piece maps but still learn who else is reachable.
			refreshing.Add(1)
			go func() {
				defer refreshing.Done()
				ctx, cancel := context.WithTimeout(n.ctx, 20*time.Second)
				defer cancel()
				changed, e := l.refresh(ctx, len(n.m.Blocks))
				if e == errCorrupt {
					n.quarantine(l)
				} else if e != nil && n.ctx.Err() == nil {
					n.detach(l)
				} else if changed {
					n.poke()
				}
			}()
		}
		refreshing.Wait()
		mine := n.store.complete()
		for _, l := range links {
			// Two complete copies have nothing to exchange.
			l.mu.Lock()
			idle := mine && l.have.count() == len(n.m.Blocks) && time.Since(l.since) > time.Minute
			l.mu.Unlock()
			if idle {
				n.detach(l)
			}
		}
		n.mu.Lock()
		for _, l := range links {
			l.mu.Lock()
			for _, id := range l.near {
				n.learn(swarmPeer{ID: id})
			}
			l.mu.Unlock()
		}
		var try []string
		for id, k := range n.known {
			useful := !mine || k.have < len(n.m.Blocks)
			if n.id < id && !n.direct(id) && n.pending[id] == nil && useful && time.Now().After(k.retry) && time.Since(k.seen) < time.Minute {
				try = append(try, id)
			}
		}
		// Prefer fast uploaders that hold many pieces. Unmeasured peers count
		// as 1 MB/s so they get a chance to be measured.
		worth := func(id string) float64 { k := n.known[id]; return float64(max(k.speed, 1<<20)) * float64(k.have+1) }
		sort.Slice(try, func(i, j int) bool { return worth(try[i]) > worth(try[j]) })
		room := maxLinks - len(n.links) - len(n.pending)
		n.mu.Unlock()
		if !mine && n.state.Load() != ownerStopped {
			n.linkHelpers()
		}
		if n.state.Load() == ownerStopped {
			room = 0
		}
		for _, id := range try[:min(len(try), max(0, room))] {
			select {
			case n.handshakes <- struct{}{}:
			default:
				continue
			}
			n.mu.Lock()
			if k := n.known[id]; k != nil {
				k.fails++
				k.retry = time.Now().Add(min(10*time.Minute, 15*time.Second<<min(k.fails-1, 6)))
			}
			n.mu.Unlock()
			n.wait.Add(1)
			go func() {
				defer n.wait.Done()
				defer func() { <-n.handshakes }()
				if e := n.connect(id); e != nil && n.ctx.Err() == nil {
					writeLog("SWARM", n.m.Name, fmt.Sprintf("Peer connection failed (%T)", e))
				}
			}()
		}
		if !n.pause(announcePeriod / 3) {
			return
		}
	}
}

// report tells the sender how fast each connected peer recently uploaded to us.
func (n *swarmNode) report(have int) trackerCall {
	q := trackerCall{Have: have}
	if job := n.job.Load(); job != nil {
		q.Job = *job
	}
	q.Base = helperBase()
	for _, l := range n.linkList() {
		if v := l.speed.Load(); v > 0 && time.Now().Unix()-l.measured.Load() < 120 {
			q.Rates = append(q.Rates, peerRate{l.id, v})
		}
	}
	return q
}

type sourceView struct {
	Serial   int
	Name     string
	Percent  int
	Down, Up int64
	Speed    float64
	RTT      float64
	Helper   bool
}
type nodeView struct {
	Name, Owner string
	Serial      int
	Percent     int
	Uploaded    int64
	Sources     []sourceView
}

func (n *swarmNode) view() nodeView {
	_, count, _, _ := n.store.snapshot()
	total := max(1, len(n.m.Blocks))
	out := nodeView{Name: n.m.Name, Owner: ownerLabels[n.state.Load()], Serial: int(n.serial.Load()), Percent: count * 100 / total, Uploaded: n.uploaded.Load(), Sources: []sourceView{}}
	for _, l := range n.linkList() {
		l.mu.Lock()
		out.Sources = append(out.Sources, sourceView{l.serial, fmt.Sprintf("Source %05d", l.number()), l.have.count() * 100 / total, l.down.Load(), l.up.Load(), float64(l.speed.Load()), l.delay(), l.conn == nil})
		l.mu.Unlock()
	}
	sort.Slice(out.Sources, func(i, j int) bool { return out.Sources[i].Serial < out.Sources[j].Serial })
	return out
}
