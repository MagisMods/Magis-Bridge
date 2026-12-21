package torrent

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"sync"
	"time"
)

// Session downloads and serves one torrent over TCP. This first stage has no
// DHT, encryption or choking strategy; TORRENT_ROADMAP.md lists what follows.
type Session struct {
	t     *Torrent
	store *Storage
	id    [20]byte
	Dial  func(ctx context.Context, addr string) (net.Conn, error)

	mu      sync.Mutex
	have    bits
	count   int
	busy    map[int]bool
	peers   map[netip.AddrPort]bool
	bad     map[netip.Addr]int
	conns   map[*peer]bool
	done    chan struct{}
	failure error
	Up      int64
	Down    int64
}
type peer struct {
	*wire
	from       netip.Addr
	sending    sync.Mutex
	have       bits
	choked     bool
	interested bool
}

const (
	maxPeers   = 50
	pipeline   = 32 // block requests waiting at one peer
	maxStrikes = 3  // failed pieces before a peer is left out
)

func NewSession(t *Torrent, s *Storage) *Session {
	x := &Session{t: t, store: s, have: newBits(len(t.Pieces)), busy: map[int]bool{}, peers: map[netip.AddrPort]bool{}, bad: map[netip.Addr]int{}, conns: map[*peer]bool{}, done: make(chan struct{})}
	copy(x.id[:], "-MB0100-")
	rand.Read(x.id[8:])
	x.Dial = func(ctx context.Context, addr string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", addr)
	}
	return x
}

// Check verifies what is already on disk. Call it before anything else.
func (s *Session) Check(ctx context.Context) error {
	for i := range s.t.Pieces {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if s.store.Verify(i) {
			s.mark(i)
		}
	}
	return nil
}
func (s *Session) Done() <-chan struct{} { return s.done }
func (s *Session) Progress() (have, total int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.count, len(s.t.Pieces)
}
func (s *Session) Left() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := int64(0)
	for i := range s.t.Pieces {
		if !s.have.has(i) {
			n += s.t.PieceSize(i)
		}
	}
	return n
}
func (s *Session) mark(i int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.busy, i)
	if s.have.has(i) {
		return
	}
	s.have.set(i)
	s.count++
	for p := range s.conns {
		go p.tell(i)
	}
	if s.count == len(s.t.Pieces) {
		s.failure = s.store.Finish()
		close(s.done)
	}
}
func (p *peer) tell(i int) {
	p.sending.Lock()
	defer p.sending.Unlock()
	if p.numbers(msgHave, uint32(i)) == nil {
		p.w.Flush()
	}
}

// Serve accepts peers until the listener closes.
func (s *Session) Serve(ctx context.Context, l net.Listener) {
	defer context.AfterFunc(ctx, func() { l.Close() })()
	for {
		c, e := l.Accept()
		if e != nil {
			return
		}
		go s.run(ctx, c, false)
	}
}

// Add connects to peers that a tracker returned.
func (s *Session) Add(ctx context.Context, list []netip.AddrPort) {
	for _, a := range list {
		s.mu.Lock()
		skip := s.peers[a] || len(s.peers) >= maxPeers || s.bad[a.Addr()] >= maxStrikes || !a.Addr().IsValid() || a.Addr().IsMulticast() || a.Addr().IsUnspecified()
		if !skip {
			s.peers[a] = true
		}
		s.mu.Unlock()
		if skip {
			continue
		}
		go func() {
			defer func() { s.mu.Lock(); delete(s.peers, a); s.mu.Unlock() }()
			if c, e := s.Dial(ctx, a.String()); e == nil {
				s.run(ctx, c, true)
			}
		}()
	}
}
func (s *Session) run(ctx context.Context, c net.Conn, out bool) error {
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	var want *Hash
	if out {
		want = &s.t.InfoHash
	}
	w, _, _, e := handshake(c, want, func(h Hash) bool { return h == s.t.InfoHash }, s.id)
	if e != nil {
		return e
	}
	p := &peer{wire: w, have: newBits(len(s.t.Pieces)), choked: true}
	if a, e := netip.ParseAddrPort(c.RemoteAddr().String()); e == nil {
		p.from = a.Addr().Unmap()
	}
	s.mu.Lock()
	if len(s.conns) >= maxPeers || s.bad[p.from] >= maxStrikes {
		s.mu.Unlock()
		return errors.New("refused")
	}
	p.sending.Lock()
	s.conns[p] = true
	field := append(bits(nil), s.have...)
	s.mu.Unlock()
	p.send(msgBitfield, field)
	p.send(msgInterested)
	p.w.Flush()
	p.sending.Unlock()
	d := &fetch{s: s, p: p, piece: -1}
	defer func() {
		s.mu.Lock()
		delete(s.conns, p)
		if d.piece >= 0 {
			delete(s.busy, d.piece)
		}
		s.mu.Unlock()
	}()
	first := true
	for {
		id, b, ok, e := w.read(max(maxMessage, len(p.have)+1))
		if e != nil {
			return e
		}
		if ok {
			if e = s.handle(p, d, id, b, first); e != nil {
				return e
			}
			first = false
		}
		if e = d.next(); e != nil {
			return e
		}
	}
}

var errPeer = errors.New("peer broke the protocol")

func (s *Session) handle(p *peer, d *fetch, id byte, b []byte, first bool) error {
	reply := func(id byte) error {
		p.sending.Lock()
		defer p.sending.Unlock()
		p.send(id)
		return p.w.Flush()
	}
	switch id {
	case msgChoke:
		p.choked = true
		d.drop()
	case msgUnchoke:
		p.choked = false
	case msgInterested:
		p.interested = true
		return reply(msgUnchoke)
	case msgNotInterested:
		p.interested = false
	case msgHave:
		if len(b) != 4 || int64(binary.BigEndian.Uint32(b)) >= int64(len(s.t.Pieces)) {
			return errPeer
		}
		s.mu.Lock()
		p.have.set(int(binary.BigEndian.Uint32(b)))
		s.mu.Unlock()
	case msgBitfield:
		if !first || !bits(b).valid(len(s.t.Pieces)) {
			return errPeer
		}
		s.mu.Lock()
		copy(p.have, b)
		s.mu.Unlock()
	case msgRequest:
		return s.upload(p, b)
	case msgPiece:
		return d.block(b)
	}
	return nil // unknown messages are ignored
}
func (s *Session) upload(p *peer, b []byte) error {
	if len(b) != 12 {
		return errPeer
	}
	i, begin, n := int64(binary.BigEndian.Uint32(b)), int64(binary.BigEndian.Uint32(b[4:])), int64(binary.BigEndian.Uint32(b[8:]))
	if i >= int64(len(s.t.Pieces)) || n < 1 || n > blockSize || begin+n > s.t.PieceSize(int(i)) {
		return errPeer
	}
	s.mu.Lock()
	ok := s.have.has(int(i))
	s.mu.Unlock()
	if !ok || !p.interested {
		return nil
	}
	data := make([]byte, n)
	if e := s.store.ReadAt(data, i*s.t.PieceLength+begin); e != nil {
		return e
	}
	p.sending.Lock()
	defer p.sending.Unlock()
	e := p.send(msgPiece, b[:8], data)
	if e == nil {
		e = p.w.Flush()
	}
	s.mu.Lock()
	s.Up += n
	s.mu.Unlock()
	return e
}

// fetch gets one piece at a time from one peer.
type fetch struct {
	s              *Session
	p              *peer
	piece          int
	data           []byte
	got            []bool
	asked, waiting int
	left           int
}

func (d *fetch) drop() {
	if d.piece >= 0 {
		d.s.mu.Lock()
		delete(d.s.busy, d.piece)
		d.s.mu.Unlock()
	}
	d.piece, d.waiting = -1, 0
}

// choose takes the rarest piece this peer has. Near the end, pieces that
// another peer is still sending are asked for twice.
func (s *Session) choose(p *peer) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	best, rare, spare := -1, 1<<30, -1
	for i := range s.t.Pieces {
		if s.have.has(i) || !p.have.has(i) {
			continue
		}
		if s.busy[i] {
			spare = i
			continue
		}
		n := 0
		for x := range s.conns {
			if x.have.has(i) {
				n++
			}
		}
		if n < rare {
			best, rare = i, n
		}
	}
	if best < 0 {
		return spare
	}
	s.busy[best] = true
	return best
}
func (d *fetch) next() error {
	if d.p.choked {
		return nil
	}
	if d.piece < 0 {
		if d.piece = d.s.choose(d.p); d.piece < 0 {
			return nil
		}
		size := d.s.t.PieceSize(d.piece)
		d.left = int((size + blockSize - 1) / blockSize)
		d.data, d.got, d.asked, d.waiting = make([]byte, size), make([]bool, d.left), 0, 0
	}
	if d.waiting > pipeline/2 || d.asked == len(d.got) {
		return nil
	}
	d.p.sending.Lock()
	defer d.p.sending.Unlock()
	for ; d.waiting < pipeline && d.asked < len(d.got); d.asked++ {
		at := d.asked * blockSize
		d.p.numbers(msgRequest, uint32(d.piece), uint32(at), uint32(min(blockSize, len(d.data)-at)))
		d.waiting++
	}
	return d.p.w.Flush()
}
func (d *fetch) block(b []byte) error {
	if len(b) < 9 {
		return errPeer
	}
	i, at := int(binary.BigEndian.Uint32(b)), int(binary.BigEndian.Uint32(b[4:]))
	b = b[8:]
	if i != d.piece {
		return nil // left over from a dropped piece
	}
	n := at / blockSize
	if at%blockSize != 0 || n >= len(d.got) || len(b) != min(blockSize, len(d.data)-at) {
		return errPeer
	}
	if d.got[n] {
		return nil
	}
	copy(d.data[at:], b)
	d.got[n] = true
	d.waiting--
	d.left--
	if d.left > 0 {
		return nil
	}
	piece := d.piece
	d.piece = -1
	if e := d.s.store.Write(piece, d.data); e != nil {
		d.s.mu.Lock()
		delete(d.s.busy, piece)
		d.s.bad[d.p.from]++
		strikes := d.s.bad[d.p.from]
		d.s.mu.Unlock()
		if strikes >= maxStrikes {
			return e
		}
		return nil
	}
	d.s.mu.Lock()
	d.s.Down += int64(len(d.data))
	d.s.mu.Unlock()
	d.s.mark(piece)
	return nil
}
