package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"github.com/pion/ice/v4"
	"github.com/pion/stun/v4"
	"github.com/pion/transport/v5"
	quic "github.com/quic-go/quic-go"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

type datagrams struct {
	*ice.Conn
	addr net.Addr
}

func (d datagrams) ReadFrom(b []byte) (int, net.Addr, error)  { n, e := d.Read(b); return n, d.addr, e }
func (d datagrams) WriteTo(b []byte, _ net.Addr) (int, error) { return d.Write(b) }

type handshake struct {
	User, Pass, Ticket string
	Candidates         []string
	Cert               []byte
	Address            string `json:",omitempty"` // Tailscale QUIC only
	Repair             bool   `json:",omitempty"` // use parity packets
	Lane               bool   `json:",omitempty"` // extra connection between swarm members
	Parts              bool   `json:",omitempty"` // can serve part of a piece
}

var testAdapter transport.Net

func gather(ctx context.Context) (*ice.Agent, handshake, error) { return gatherOn(ctx, "") }

// gatherOn limits the connection to one network adapter when it is named.
func gatherOn(ctx context.Context, adapter string) (*ice.Agent, handshake, error) {
	var h handshake
	u, _ := stun.ParseURI(stunEndpoint)
	limit := 1400 * time.Millisecond
	var only func(string) bool
	if adapter != "" {
		only = func(name string) bool { return name == adapter }
	}
	a, e := ice.NewAgent(&ice.AgentConfig{InterfaceFilter: only, Net: testAdapter, IncludeLoopback: testAdapter != nil, Urls: []*stun.URI{u}, NetworkTypes: []ice.NetworkType{ice.NetworkTypeUDP4, ice.NetworkTypeUDP6}, STUNGatherTimeout: &limit})
	if e != nil {
		return nil, h, e
	}
	ok := false
	defer func() {
		if !ok {
			a.Close()
		}
	}()
	done := make(chan struct{})
	if e = a.OnCandidate(func(c ice.Candidate) {
		if c == nil {
			close(done)
		}
	}); e != nil {
		return nil, h, e
	}
	if e = a.GatherCandidates(); e != nil {
		return nil, h, e
	}
	select {
	case <-ctx.Done():
		return nil, h, ctx.Err()
	case <-done:
	}
	cs, e := a.GetLocalCandidates()
	if e != nil {
		return nil, h, e
	}
	for _, c := range cs {
		h.Candidates = append(h.Candidates, c.Marshal())
	}
	h.User, h.Pass, e = a.GetLocalUserCredentials()
	ok = e == nil
	return a, h, e
}
func (h handshake) apply(a *ice.Agent) error {
	if len(h.Candidates) == 0 || len(h.Candidates) > 64 || len(h.User) > 256 || len(h.Pass) > 256 {
		return fmt.Errorf("invalid candidates")
	}
	for _, v := range h.Candidates {
		c, e := ice.UnmarshalCandidate(v)
		if e != nil {
			return e
		}
		if e = a.AddRemoteCandidate(c); e != nil {
			return e
		}
	}
	return nil
}

// Keep-alives let a silently lost connection be noticed within 20 seconds
// without closing healthy ones that are waiting on a disk or a speed limit.
func qconfig() *quic.Config { return sizedConfig(0) }

// sizedConfig sets the packet size where a wrapper or tunnel leaves less room.
func sizedConfig(packet uint16) *quic.Config {
	return &quic.Config{InitialPacketSize: packet, InitialStreamReceiveWindow: 4 << 20, MaxStreamReceiveWindow: 8 << 20, InitialConnectionReceiveWindow: 12 << 20, MaxConnectionReceiveWindow: 32 << 20, MaxIncomingStreams: 4, MaxIncomingUniStreams: -1, HandshakeIdleTimeout: 4 * time.Second, MaxIdleTimeout: 20 * time.Second, KeepAlivePeriod: 5 * time.Second, DisablePathMTUDiscovery: true}
}

const proto = "magis-bridge-1"

func (p *publication) quicAnswer(ctx context.Context, d *json.Decoder) (any, error) {
	var remote handshake
	if e := d.Decode(&remote); e != nil {
		return nil, e
	}
	a, h, e := gather(ctx)
	if e != nil {
		return nil, e
	}
	ok := false
	defer func() {
		if !ok {
			a.Close()
		}
	}()
	if e = remote.apply(a); e != nil {
		return nil, e
	}
	own, e := newCertificate()
	if e != nil {
		return nil, e
	}
	h.Cert, h.Ticket, h.Repair = own.Certificate[0], token(), remote.Repair
	config := serverTLS(own)
	ok = true
	go func() {
		defer func() { a.Close(); p.endSession() }()
		deadline, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		conn, e := a.Accept(deadline, remote.User, remote.Pass)
		if e != nil {
			return
		}
		pipe, size := wrapPath(conn, h.Repair)
		defer pipe.Close()
		ln, e := quic.Listen(pipe, config, sizedConfig(size))
		if e != nil {
			return
		}
		defer ln.Close()
		c, e := ln.Accept(deadline)
		if e != nil {
			return
		}
		protectPath(pipe, c)
		p.serveQUIC(c, h.Ticket, "Direct QUIC")
	}()
	return h, nil
}

// wrapPath adds loss repair to a direct path when both sides agreed to it.
func wrapPath(c *ice.Conn, repair bool) (net.PacketConn, uint16) {
	d := datagrams{c, c.RemoteAddr()}
	if repair {
		return newRepair(d, d.addr), 0
	}
	return d, 0
}
func serverTLS(own tls.Certificate) *tls.Config {
	return &tls.Config{Certificates: []tls.Certificate{own}, NextProtos: []string{proto}, MinVersion: tls.VersionTLS13}
}
func clientTLS(raw []byte) (*tls.Config, error) {
	cert, e := x509.ParseCertificate(raw)
	if e != nil {
		return nil, e
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return &tls.Config{RootCAs: pool, ServerName: "bridge.invalid", NextProtos: []string{proto}, MinVersion: tls.VersionTLS13}, nil
}

// serveQUIC answers piece requests until the receiver leaves.
func (p *publication) serveQUIC(c *quic.Conn, ticket, label string) {
	go watchQUIC(c, p.Name)
	defer c.CloseWithError(0, "done")
	limit := &peerThrottle{}
	for !p.stopped.Load() {
		stream, e := c.AcceptStream(c.Context())
		if e != nil {
			return
		}
		go func(s *quic.Stream) {
			defer s.Close()
			defer s.CancelRead(0)
			s.SetReadDeadline(time.Now().Add(20 * time.Second))
			var q requestBlock
			if json.NewDecoder(io.LimitReader(s, 1024)).Decode(&q) != nil || q.Auth != ticket {
				return
			}
			q.Path = "data"

			defer p.track.admit(c.Context(), q.Job, q.Start)()
			head, b := p.block(c.Context(), q, label)
			if json.NewEncoder(s).Encode(head) != nil {
				return
			}
			for len(b) > 0 && !p.stopped.Load() {
				n := min(len(b), 65536)
				if sendWait(c.Context(), limit, n) != nil {
					return
				}
				s.SetWriteDeadline(time.Now().Add(idleTimeout))
				written, e := s.Write(b[:n])
				sent.Add(int64(written))
				p.uploaded.Add(int64(written))
				if e != nil {
					return
				}
				b = b[n:]
			}
		}(stream)
	}
}

// Tailscale QUIC runs the same protocol inside the user's tailnet. It is the
// second choice, for two people on one tailnet whose direct path is blocked.
var tailnetPacket = func() (net.PacketConn, error) { return nil, fmt.Errorf("Tailscale unavailable") }

const tailnetSize = 1200

func (p *publication) tailnetAnswer() (any, error) {
	pc, e := tailnetPacket()
	if e != nil {
		return nil, e
	}
	own, e := newCertificate()
	if e != nil {
		pc.Close()
		return nil, e
	}
	h := handshake{Address: pc.LocalAddr().String(), Cert: own.Certificate[0], Ticket: token()}
	go func() {
		defer func() { pc.Close(); p.endSession() }()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		ln, e := quic.Listen(pc, serverTLS(own), sizedConfig(tailnetSize))
		if e != nil {
			return
		}
		defer ln.Close()
		if c, e := ln.Accept(ctx); e == nil {
			p.serveQUIC(c, h.Ticket, "Tailscale QUIC")
		}
	}()
	return h, nil
}
func tailnetDial(ctx context.Context, client *http.Client, base string) (*fastLink, error) {
	ctx, cancel := context.WithTimeout(ctx, 9*time.Second)
	defer cancel()
	pc, e := tailnetPacket()
	if e != nil {
		return nil, e
	}
	h, e := offerQUIC(ctx, client, base+"tsquic", handshake{})
	var tc *tls.Config
	var addr *net.UDPAddr
	if e == nil {
		tc, e = clientTLS(h.Cert)
	}
	if e == nil {
		addr, e = net.ResolveUDPAddr("udp", h.Address)
	}
	if e == nil && !tailnetAddress(addr.IP) {
		e = fmt.Errorf("not a Tailscale address")
	}
	var c *quic.Conn
	if e == nil {
		c, e = quic.Dial(ctx, pc, addr, tc, sizedConfig(tailnetSize))
	}
	if e != nil {
		pc.Close()
		return nil, e
	}
	return &fastLink{end: func() { pc.Close() }, conn: c, ticket: h.Ticket}, nil
}

// tailnetAddress keeps a sender from pointing this app at other networks.
var tailnetAddress = func(ip net.IP) bool {
	v4 := net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}
	_, v6, _ := net.ParseCIDR("fd7a:115c:a1e0::/48")
	return v4.Contains(ip) || v6.Contains(ip)
}

// offerQUIC sends one connection offer over the share link.
func offerQUIC(ctx context.Context, client *http.Client, url string, h handshake) (remote handshake, e error) {
	payload, _ := json.Marshal(h)
	req, e := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(payload))
	if e != nil {
		return
	}
	req.Header.Set("X-Magis-Direct", "1")
	res, e := client.Do(req)
	if e != nil {
		return
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || readJSON(res.Body, 128<<10, &remote) != nil {
		e = fmt.Errorf("direct unavailable")
	}
	return
}

type fastLink struct {
	agent  *ice.Agent // nil for Tailscale QUIC
	end    func()
	conn   *quic.Conn
	rate   atomic.Int64 // recent bytes per second, for splitting pieces
	path   string       // network adapter, when known
	pipe   *repairConn  // nil when the sender does not number packets
	ticket string
	off    atomic.Bool
	busy   atomic.Int32
	count  *atomic.Int64
}

func (l *fastLink) close() {
	if !l.off.Swap(true) {
		l.conn.CloseWithError(0, "done")
		l.end()
	}
}
func directDial(ctx context.Context, client *http.Client, base, adapter string) (*fastLink, error) {
	ctx, cancel := context.WithTimeout(ctx, 9*time.Second)
	defer cancel()
	a, h, e := gatherOn(ctx, adapter)
	if e != nil {
		return nil, e
	}
	ok := false
	defer func() {
		if !ok {
			a.Close()
		}
	}()
	h.Repair = true
	remote, e := offerQUIC(ctx, client, base+"quic", h)
	if e != nil {
		return nil, e
	}
	if e = remote.apply(a); e != nil {
		return nil, e
	}
	tc, e := clientTLS(remote.Cert)
	if e != nil {
		return nil, e
	}
	conn, e := a.Dial(ctx, remote.User, remote.Pass)
	if e != nil {
		return nil, e
	}
	pipe, size := wrapPath(conn, h.Repair && remote.Repair)
	c, e := quic.Dial(ctx, pipe, conn.RemoteAddr(), tc, sizedConfig(size))
	if e != nil {
		pipe.Close()
		return nil, e
	}
	ok = true
	protectPath(pipe, c)
	numbered, _ := pipe.(*repairConn)
	return &fastLink{pipe: numbered, agent: a, end: func() { pipe.Close(); a.Close() }, conn: c, ticket: remote.Ticket, path: adapterOf(a)}, nil
}

// rollingRead extends the deadline while data arrives, including while a
// bandwidth cap holds the reader back.
type rollingRead struct {
	io.Reader
	s     *quic.Stream
	count *atomic.Int64
}

func (r rollingRead) Read(b []byte) (int, error) {
	r.s.SetReadDeadline(time.Now().Add(idleTimeout))
	n, e := r.Reader.Read(b)
	if r.count != nil {
		r.count.Add(int64(n))
	}
	return n, e
}

type streamBody struct {
	io.Reader
	release func()
}

func (b *streamBody) Close() error { b.release(); return nil }
func (l *fastLink) read(r *http.Request) (*http.Response, error) {
	// The caller reserved this lane. Release it when the body closes.
	var once sync.Once
	free := func() { once.Do(func() { l.busy.Add(-1) }) }
	reading := false
	defer func() {
		if !reading {
			free()
		}
	}()
	q := requestBlock{Job: r.Header.Get("X-Magis-Job"), Auth: l.ticket, Compress: r.Header.Get("X-Magis-Accept") == "zstd"}
	if _, e := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &q.Start, &q.End); e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(r.Context())
	s, e := l.conn.OpenStreamSync(ctx)
	if e != nil {
		cancel()
		return nil, e
	}
	s.SetDeadline(time.Now().Add(45 * time.Second))
	stop := context.AfterFunc(ctx, func() { s.CancelRead(1); s.CancelWrite(1) })
	release := func() { stop(); s.CancelRead(0); cancel(); free() }
	handedOff := false
	defer func() {
		if !handedOff {
			release()
		}
	}()
	e = json.NewEncoder(s).Encode(q)
	s.Close()
	if e != nil {
		return nil, e
	}
	br := bufio.NewReader(s)
	line, e := br.ReadSlice('\n')
	if e != nil {
		return nil, e
	}
	var h blockReply
	if json.Unmarshal(line, &h) != nil || h.Error || h.Length <= 0 || h.Length > chunkSize {
		return nil, fmt.Errorf("direct read rejected")
	}
	s.SetReadDeadline(time.Now().Add(idleTimeout))
	handedOff, reading = true, true
	res := &http.Response{StatusCode: 206, Header: make(http.Header), ContentLength: int64(h.Length), Body: &streamBody{io.LimitReader(rollingRead{br, s, l.count}, int64(h.Length)), release}, Request: r}
	res.Header.Set("Content-Length", strconv.Itoa(h.Length))
	res.Header.Set("Content-Range", h.Range)
	if h.Codec == "zstd" {
		res.StatusCode = 200
		res.Header.Set("X-Magis-Codec", h.Codec)
		res.Header.Set("X-Magis-Range", h.Range)
	}
	return res, nil
}
