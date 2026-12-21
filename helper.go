package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	quic "github.com/quic-go/quic-go"
)

// Some routers block direct links between two people. Anyone who opts in can
// then serve the same verified pieces over ordinary HTTPS, using their own
// Tailscale sharing address. A direct link still replaces it when one succeeds.
var helperNodes sync.Map           // peer ID to *swarmNode
var helperAfter = 25 * time.Second // give direct links this long first
var helperSuffix = ".ts.net"

const maxGuests = 16

// validHelper only allows Tailscale's public sharing addresses. Without this a
// hostile peer could point other people's apps at arbitrary servers.
func validHelper(base string) bool {
	u, e := url.Parse(base)
	return e == nil && len(base) < 300 && u.Scheme == "https" && u.User == nil && u.Path == "/" && u.RawQuery == "" && u.Fragment == "" &&
		(strings.HasSuffix(u.Host, helperSuffix) && len(u.Host) > len(helperSuffix)) && base == "https://"+u.Host+"/"
}
func helping() bool {
	if c := currentSettings(); !c.Swarm || !c.Helper {
		return false
	}
	active := false
	helperNodes.Range(func(_, _ any) bool { active = true; return false })
	return active
}
func helperBase() string {
	if c := currentSettings(); !c.Swarm || !c.Helper {
		return ""
	}
	mu.Lock()
	defer mu.Unlock()
	if server == nil || !network.Online || !validHelper(network.Link) {
		return ""
	}
	return network.Link
}
func startHelper() {
	if !helping() {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	openNetwork()
}
func (l *peerLink) how() string {
	if l.conn == nil {
		return " through their HTTPS helper"
	}
	return ""
}
func (l *peerLink) delay() float64 {
	if l.conn == nil {
		return 0
	}
	return float64(l.conn.ConnectionStats().SmoothedRTT) / float64(time.Millisecond)
}

// direct reports a working direct link. Caller holds mu.
func (n *swarmNode) direct(id string) bool { l := n.links[id]; return l != nil && l.conn != nil }

// linkHelpers falls back to HTTPS for people a direct link could not reach.
func (n *swarmNode) linkHelpers() {
	offline := n.state.Load() == ownerOffline // the usual source is gone
	n.mu.Lock()
	var found []*peerLink
	for id, k := range n.known {
		if k.base != "" && k.have > 0 && n.links[id] == nil && !n.banned[id] && (time.Since(k.first) > helperAfter || offline && time.Since(k.first) > helperAfter/8) && time.Since(k.seen) < time.Minute && len(n.links)+len(found) < maxLinks {
			l := &peerLink{id: id, web: k.base + n.key + "/peer", client: &http.Client{Transport: swarmTransport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return fmt.Errorf("Redirect refused") }}}
			l.life, l.end = context.WithCancel(n.ctx)
			l.from = n.id
			found = append(found, l)
		}
	}
	n.mu.Unlock()
	for _, l := range found {
		n.attach(l)
	}
}

type closingReader struct {
	*bufio.Reader
	touch func()
}

func (c closingReader) Read(b []byte) (int, error) {
	n, e := c.Reader.Read(b)
	c.touch()
	return n, e
}
func (l *peerLink) askWeb(ctx context.Context, q peerRequest, limit int) (peerReply, io.Reader, func(), error) {
	var h peerReply
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(l.life, cancel)
	idle := time.AfterFunc(idleTimeout, cancel)
	q.From, q.To = l.from, l.id
	b, _ := json.Marshal(q)
	r, e := http.NewRequestWithContext(ctx, "POST", l.web, bytes.NewReader(b))
	if e != nil {
		cancel()
		return h, nil, nil, e
	}
	r.Header.Set("X-Magis-Direct", "1")
	r.Header.Set("Content-Type", "application/json")
	res, e := l.client.Do(r)
	release := func() {
		stop()
		idle.Stop()
		cancel()
		if res != nil {
			res.Body.Close()
		}
	}
	if e == nil && res.StatusCode != 200 {
		e = fmt.Errorf("helper returned %d", res.StatusCode)
	}
	if e != nil {
		release()
		return h, nil, nil, e
	}
	br := closingReader{bufio.NewReaderSize(res.Body, 32<<10), func() { idle.Reset(idleTimeout) }}
	line, e := readLine(br.Reader, limit)
	if e == nil {
		e = json.Unmarshal(line, &h)
	}
	if e == nil && !h.OK {
		e = errDeclined
	}
	if e != nil {
		release()
		return h, nil, nil, e
	}
	return h, br, release, nil
}

type webStream struct {
	http.ResponseWriter
	c *http.ResponseController
}

func (w webStream) SetWriteDeadline(t time.Time) error { return w.c.SetWriteDeadline(t) }
func (w webStream) CancelWrite(_ quic.StreamErrorCode) { panic(http.ErrAbortHandler) }

// serveHelper answers piece requests for swarms this app belongs to.
func serveHelper(w http.ResponseWriter, r *http.Request, key string) {
	w.Header().Set("Cache-Control", "no-store")
	var q peerRequest
	if r.Method != "POST" || r.Header.Get("X-Magis-Direct") != "1" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&q) != nil || !validPeerID(q.From) || (q.Op != "have" && q.Op != "block") {
		http.Error(w, "Invalid request", 400)
		return
	}
	v, ok := helperNodes.Load(q.To)
	if c := currentSettings(); !ok || !c.Swarm || !c.Helper || v.(*swarmNode).key != key {
		http.NotFound(w, r)
		return
	}
	n := v.(*swarmNode)
	if !allowed(w, r, key, n.auth) {
		return
	}
	l := n.guest(q.From)
	if l == nil {
		http.Error(w, "Busy", 503)
		return
	}
	if st := n.state.Load(); st == ownerStopped || st == ownerRevoked {
		http.Error(w, "Sharing stopped", 423)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	c := http.NewResponseController(w)
	guest := &peerLink{id: l.id, slots: l.slots, life: r.Context()}
	defer func() { l.up.Add(guest.up.Load()); c.SetWriteDeadline(time.Time{}) }()
	n.handlePeer(guest, webStream{w, c}, q)
}

// guest tracks one person using this helper, so they share two piece slots.
func (n *swarmNode) guest(id string) *peerLink {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed || n.banned[id] {
		return nil
	}
	if n.guests == nil {
		n.guests = map[string]*peerLink{}
	}
	g := n.guests[id]
	if g == nil {
		for k, x := range n.guests {
			if time.Since(x.since) > 2*time.Minute && len(x.slots) == 0 {
				delete(n.guests, k)
			}
		}
		if len(n.guests) >= maxGuests {
			return nil
		}
		g = &peerLink{id: id, slots: make(chan struct{}, 2)}
		n.guests[id] = g
	}
	g.since = time.Now()
	return g
}

func readAllLimit(r io.Reader, limit int64) ([]byte, error) {
	b, e := io.ReadAll(io.LimitReader(r, limit+1))
	if e == nil && int64(len(b)) > limit {
		e = fmt.Errorf("too large")
	}
	return b, e
}
func nopBody(b []byte) io.ReadCloser { return io.NopCloser(bytes.NewReader(b)) }
