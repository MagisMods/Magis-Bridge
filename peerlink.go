package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	quic "github.com/quic-go/quic-go"
)

const swarmProto = "magis-swarm-1"

// peerLink is one direct, mutually authenticated connection. Either side may
// request pieces over it.
type peerLink struct {
	id       string
	serial   int
	conn     *quic.Conn // nil for an HTTPS helper link
	web      string     // helper address, already checked
	client   *http.Client
	from     string // our ID, sent with helper requests
	life     context.Context
	end      context.CancelFunc
	limit    peerThrottle
	slots    chan struct{}
	since    time.Time
	down, up atomic.Int64
	speed    atomic.Int64 // recent bytes per second for one piece
	measured atomic.Int64 // when speed was last updated
	mu       sync.Mutex
	have     bitset
	version  uint64
	near     []string
	once     sync.Once
	paths    []*peerLane // every direct connection, primary first
	pipe     *repairConn
	parts    chan struct{}
	adapter  string
	split    bool // the other side can serve part of a piece
	bytes    atomic.Int64
}

func (l *peerLink) close() {
	l.once.Do(func() {
		if l.conn != nil {
			for _, p := range l.lanes() {
				p.close()
			}
		} else {
			l.end()
		}
	})
}
func (l *peerLink) has(i int) bool { l.mu.Lock(); defer l.mu.Unlock(); return l.have.has(i) }

type peerRequest struct {
	Op         string
	From, To   string `json:",omitempty"` // HTTPS helper requests only
	Index      int
	Start, End int `json:",omitempty"` // part of a piece
	Version    uint64
	Compress   bool
	Signal     *swarmSignal `json:",omitempty"`
}
type peerReply struct {
	OK      bool
	Version uint64   `json:",omitempty"`
	Have    bitset   `json:",omitempty"`
	Near    []string `json:",omitempty"`
	Length  int      `json:",omitempty"`
	Codec   string   `json:",omitempty"`
}

func newCertificate() (tls.Certificate, error) {
	pub, key, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		return tls.Certificate{}, e
	}
	t := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"bridge.invalid"}, NotBefore: time.Now().Add(-24 * time.Hour), NotAfter: time.Now().Add(24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}}
	raw, e := x509.CreateCertificate(rand.Reader, t, t, pub, key)
	return tls.Certificate{Certificate: [][]byte{raw}, PrivateKey: key}, e
}

// pinned accepts exactly the certificate carried by the authenticated offer.
// Chain checks do not apply to these single-use certificates.
func pinned(own tls.Certificate, want []byte) *tls.Config {
	return &tls.Config{Certificates: []tls.Certificate{own}, NextProtos: []string{swarmProto}, MinVersion: tls.VersionTLS13, ServerName: "bridge.invalid",
		InsecureSkipVerify: true, ClientAuth: tls.RequireAnyClientCert, SessionTicketsDisabled: true,
		VerifyConnection: func(c tls.ConnectionState) error {
			if len(want) == 0 || len(c.PeerCertificates) != 1 || !bytes.Equal(c.PeerCertificates[0].Raw, want) {
				return fmt.Errorf("unexpected peer certificate")
			}
			return nil
		}}
}

// ask opens one stream, sends a request and returns the reply header.
func (l *peerLink) ask(ctx context.Context, q peerRequest, limit int) (peerReply, io.Reader, func(), error) {
	if l.conn == nil {
		return l.askWeb(ctx, q, limit)
	}
	p := l.leastBusy()
	if p == nil {
		return peerReply{}, nil, nil, fmt.Errorf("link closed")
	}
	return l.askOn(ctx, p, q, limit)
}
func (l *peerLink) askOn(ctx context.Context, p *peerLane, q peerRequest, limit int) (peerReply, io.Reader, func(), error) {
	var h peerReply
	p.busy.Add(1)
	s, e := p.conn.OpenStreamSync(ctx)
	if e != nil {
		p.busy.Add(-1)
		return h, nil, nil, e
	}
	var once sync.Once
	stop := context.AfterFunc(ctx, func() { s.CancelRead(1); s.CancelWrite(1) })
	release := func() { once.Do(func() { stop(); s.CancelRead(0); p.busy.Add(-1) }) }
	s.SetDeadline(time.Now().Add(idleTimeout))
	e = json.NewEncoder(s).Encode(q)
	s.Close()
	if e != nil {
		release()
		return h, nil, nil, e
	}
	br := bufio.NewReaderSize(rollingRead{s, s, &l.bytes}, 32<<10)
	line, e := readLine(br, limit)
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

var errDeclined = fmt.Errorf("peer declined")
var errCorrupt = fmt.Errorf("peer sent data that does not match the manifest")

func readLine(r *bufio.Reader, limit int) ([]byte, error) {
	var out []byte
	for {
		part, e := r.ReadSlice('\n')
		if len(out)+len(part) > limit {
			return nil, fmt.Errorf("reply too large")
		}
		out = append(out, part...)
		if e != bufio.ErrBufferFull {
			return out, e
		}
	}
}

// block downloads one piece and checks it before returning.
func (l *peerLink) block(ctx context.Context, m *nativeMeta, i int, b []byte) (int64, error) {
	start := time.Now()
	if lanes := l.lanes(); l.split && len(lanes) > 1 {
		if e := l.splitBlock(ctx, i, b, lanes); e != nil {
			return 0, e
		}
		if !m.matches(i, b) {
			return 0, errCorrupt
		}
		l.timed(start, len(b))
		return int64(len(b)), nil
	}
	h, r, release, e := l.ask(ctx, peerRequest{Op: "block", Index: i, Compress: true}, 4096)
	if e != nil {
		return 0, e
	}
	defer release()
	r = pacedBody{r, ctx, func() {}}
	switch {
	case h.Codec == "" && h.Length == len(b):
		_, e = io.ReadFull(r, b)
	case h.Codec == "zstd" && h.Length > 0 && h.Length < len(b):
		payload := make([]byte, h.Length)
		if _, e = io.ReadFull(r, payload); e == nil && decodeBlock(payload, b) != nil {
			return 0, errCorrupt
		}
	default:
		return 0, errCorrupt
	}
	if e != nil {
		return 0, e
	}
	if !m.matches(i, b) {
		return 0, errCorrupt
	}
	l.timed(start, len(b))
	return int64(h.Length), nil
}

// timed records the measured speed of one verified piece.
func (l *peerLink) timed(start time.Time, size int) {
	l.down.Add(int64(size))
	rate := int64(float64(size) / max(.001, time.Since(start).Seconds()))
	if old := l.speed.Load(); old > 0 {
		rate = (old*3 + rate) / 4
	}
	l.speed.Store(rate)
	l.measured.Store(time.Now().Unix())
}

// refresh fetches the peer's piece map when it changed.
func (l *peerLink) refresh(ctx context.Context, blocks int) (changed bool, e error) {
	l.mu.Lock()
	v := l.version
	l.mu.Unlock()
	h, _, release, e := l.ask(ctx, peerRequest{Op: "have", Version: v}, 1<<20)
	if e != nil {
		return false, e
	}
	release()
	if len(h.Near) > maxLinks {
		return false, errCorrupt
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.near = h.Near
	if h.Have != nil {
		if !h.Have.valid(blocks) {
			return false, errCorrupt
		}
		l.have, l.version = h.Have, h.Version
		return true, nil
	}
	return false, nil
}

// serveSlots bounds memory held by outgoing pieces across every swarm.
var serveSlots = make(chan struct{}, 12)

func (n *swarmNode) serveStreams(l *peerLink, c *quic.Conn) {
	for {
		s, e := c.AcceptStream(c.Context())
		if e != nil {
			return
		}
		go func() {
			defer s.Close()
			defer s.CancelRead(0)
			s.SetReadDeadline(time.Now().Add(20 * time.Second))
			var q peerRequest
			if json.NewDecoder(io.LimitReader(s, signalLimit*2)).Decode(&q) != nil {
				return
			}
			n.handlePeer(l, s, q)
		}()
	}
}

// peerStream is one reply, over a QUIC stream or an HTTPS response.
type peerStream interface {
	io.Writer
	SetWriteDeadline(time.Time) error
	CancelWrite(quic.StreamErrorCode)
}

func (n *swarmNode) handlePeer(l *peerLink, s peerStream, q peerRequest) {
	s.SetWriteDeadline(time.Now().Add(idleTimeout))
	reply := json.NewEncoder(s)
	switch q.Op {
	case "have":
		have, _, _, version := n.store.snapshot()
		out := peerReply{OK: true, Version: version, Near: n.neighbors(l.id)}
		if version != q.Version {
			out.Have = have
		}
		reply.Encode(out)
	case "signal":
		reply.Encode(peerReply{OK: n.relay(l, q.Signal)})
	case "block":
		n.serveBlock(l, s, q)
	}
}
func (n *swarmNode) serveBlock(l *peerLink, s peerStream, q peerRequest) {
	part := q.End > 0
	decline := func() { json.NewEncoder(s).Encode(peerReply{}) }
	if q.Index < 0 || q.Index >= len(n.m.Blocks) || !n.store.has(q.Index) || n.state.Load() == ownerStopped || part && (q.Start < 0 || q.End <= q.Start || q.End > n.m.length(q.Index)) {
		decline()
		return
	}
	// Two pieces per peer keeps one fast peer from taking every slot.
	slots := []chan struct{}{l.slots, serveSlots}
	if part && l.parts != nil {
		slots = []chan struct{}{l.parts, partSlots}
	}
	for _, slot := range slots {
		select {
		case slot <- struct{}{}:
			defer func() { <-slot }()
		case <-l.life.Done():
			return
		case <-time.After(30 * time.Second):
			decline()
			return
		}
	}
	size := n.m.length(q.Index)
	buffer := transferBuffers.Get().(*[]byte)
	kept := true
	defer func() {
		if kept {
			transferBuffers.Put(buffer)
		}
	}()
	b := (*buffer)[:size]
	if n.store.verified(q.Index, b) != nil {
		decline()
		return
	}
	h := peerReply{OK: true}
	out := b
	if part {
		// Hold only the part while it is sent, not the whole piece.
		out = append([]byte(nil), b[q.Start:q.End]...)
		transferBuffers.Put(buffer)
		kept = false
	} else if q.Compress {
		if z, ok := encodeBlock(b); ok {
			out, h.Codec = z, "zstd"
		}
	}
	h.Length = len(out)
	if json.NewEncoder(s).Encode(h) != nil {
		return
	}
	// A peer too slow to finish within this window releases its slot.
	deadline := time.Now().Add(10 * time.Minute)
	for len(out) > 0 && time.Now().Before(deadline) && n.state.Load() != ownerStopped {
		k := min(len(out), 64<<10)
		if sendWait(l.life, &l.limit, k) != nil {
			return
		}
		if n.uplink != nil && n.uplink.wait(l.life, k) != nil {
			return
		}
		s.SetWriteDeadline(time.Now().Add(idleTimeout))
		w, e := s.Write(out[:k])
		sent.Add(int64(w))
		l.up.Add(int64(w))
		n.uploaded.Add(int64(w))
		if e != nil {
			return
		}
		out = out[k:]
	}
	if len(out) > 0 {
		s.CancelWrite(1)
	}
}
