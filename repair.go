package main

import (
	"crypto/subtle"
	"encoding/binary"
	"net"
	"sync"
	"time"

	quic "github.com/quic-go/quic-go"
)

// repairConn numbers packets and, while the sender's own statistics show loss,
// adds one parity packet to every ten. A single lost packet can then be rebuilt
// without a resend. Clean links only pay a five byte header. After a gap, later packets are held
// for a moment; otherwise QUIC would treat the late one as congestion loss.
const (
	repairGroup = 10
	repairRing  = 128
	repairHold  = 15 * time.Millisecond
	repairFlush = 4 * time.Millisecond
	repairExtra = 7 // largest header added to a packet
)

type repairConn struct {
	net.PacketConn
	addr net.Addr

	tx     sync.Mutex
	seq    uint32 // next data packet
	first  uint32 // first packet covered by the open group
	parity []byte // XOR of length and contents
	flush  *time.Timer
	active bool   // parity is being sent
	packet []byte // reused for every send

	rx        sync.Mutex
	next      uint32
	newest    uint32 // highest packet waiting in the ring
	started   bool
	ring      [repairRing][]byte
	rseq      [repairRing]uint32
	hold      *time.Timer
	holding   bool
	out       chan []byte
	done      chan struct{}
	once      sync.Once
	repaired  int
	parityAt  time.Time // when the other side last sent parity
	got, gaps int64     // packets received and found missing
}

func newRepair(c net.PacketConn, addr net.Addr) *repairConn {
	r := &repairConn{PacketConn: c, addr: addr, out: make(chan []byte, 2048), done: make(chan struct{})}
	r.flush = time.AfterFunc(time.Hour, func() { r.tx.Lock(); r.sendParity(); r.tx.Unlock() })
	r.hold = time.AfterFunc(time.Hour, func() {
		r.rx.Lock()
		defer r.rx.Unlock()
		if r.holding {
			r.holding = false
			r.skip()
		}
	})
	go r.receive()
	return r
}
func (r *repairConn) Close() error {
	r.once.Do(func() { close(r.done); r.flush.Stop(); r.hold.Stop() })
	return r.PacketConn.Close()
}
func mix(dst []byte, b []byte) []byte {
	if n := len(b) + 2 - len(dst); n > 0 {
		dst = append(dst, make([]byte, n)...)
	}
	dst[0] ^= byte(len(b) >> 8)
	dst[1] ^= byte(len(b))
	subtle.XORBytes(dst[2:], dst[2:], b)
	return dst
}
func (r *repairConn) WriteTo(b []byte, _ net.Addr) (int, error) {
	r.tx.Lock()
	defer r.tx.Unlock()
	r.packet = append(binary.BigEndian.AppendUint32(append(r.packet[:0], 'D'), r.seq), b...)
	if _, e := r.PacketConn.WriteTo(r.packet, r.addr); e != nil {
		return 0, e
	}
	r.seq++
	if !r.active {
		r.first = r.seq
		return len(b), nil
	}
	r.parity = mix(r.parity, b)
	if r.seq-r.first >= repairGroup {
		r.sendParity()
	} else {
		r.flush.Reset(repairFlush)
	}
	return len(b), nil
}

// sendParity closes the open group. Caller holds tx.
func (r *repairConn) sendParity() {
	n := r.seq - r.first
	if n > 1 { // a parity of one packet would only be a copy
		p := make([]byte, 6, 6+len(r.parity))
		p[0] = 'P'
		binary.BigEndian.PutUint32(p[1:], r.first)
		p[5] = byte(n)
		r.PacketConn.WriteTo(append(p, r.parity...), r.addr)
	}
	r.first, r.parity = r.seq, r.parity[:0]
}
func (r *repairConn) receive() {
	defer close(r.out)
	b := make([]byte, 2048)
	for {
		n, _, e := r.PacketConn.ReadFrom(b)
		if e != nil {
			return
		}
		r.rx.Lock()
		switch {
		case n > 5 && b[0] == 'D':
			r.got++
			r.accept(binary.BigEndian.Uint32(b[1:]), append([]byte(nil), b[5:n]...))
		case n > 8 && b[0] == 'P' && b[5] >= 2 && b[5] <= repairGroup:
			r.parityAt = time.Now()
			r.recover(binary.BigEndian.Uint32(b[1:]), int(b[5]), append([]byte(nil), b[6:n]...))
		}
		r.rx.Unlock()
	}
}
func (r *repairConn) push(b []byte) {
	select {
	case r.out <- b:
	default: // the reader is far behind; treat it as ordinary loss
	}
}
func (r *repairConn) held(seq uint32) []byte {
	if i := seq % repairRing; r.ring[i] != nil && r.rseq[i] == seq {
		return r.ring[i]
	}
	return nil
}
func (r *repairConn) accept(seq uint32, b []byte) {
	if !r.started {
		r.started, r.next, r.newest = true, seq, seq
	}
	if r.held(seq) != nil {
		return
	}
	if seq-r.next > 1<<31 { // older than what was already passed on
		r.push(b)
		return
	}
	if seq-r.next >= repairRing/2 {
		r.skipTo(seq)
	}
	r.ring[seq%repairRing], r.rseq[seq%repairRing] = b, seq
	if seq-r.next < 1<<31 && (r.newest-r.next > 1<<31 || seq-r.next > r.newest-r.next) {
		r.newest = seq
	}
	r.drain()
}

// drain passes on packets in order and starts the hold timer at a gap.
func (r *repairConn) drain() {
	for {
		b := r.held(r.next)
		if b == nil {
			break
		}
		r.push(b)
		r.next++
	}
	waiting := r.newest-r.next < 1<<31 && r.newest != r.next // something after the gap has arrived
	if waiting && time.Since(r.parityAt) > 2*time.Second {
		r.skip() // nothing can repair the gap, so do not wait
		return
	}
	if waiting && !r.holding {
		r.holding = true
		r.hold.Reset(repairHold)
	} else if !waiting {
		r.holding = false
	}
}
func (r *repairConn) skip() {
	for i := uint32(1); i < repairRing/2; i++ {
		if r.held(r.next+i) != nil {
			r.gaps += int64(i)
			r.next += i
			r.drain()
			return
		}
	}
}
func (r *repairConn) skipTo(seq uint32) {
	for r.next != seq {
		if b := r.held(r.next); b != nil {
			r.push(b)
		}
		r.next++
		if seq-r.next > repairRing {
			r.next = seq - repairRing/2
		}
	}
}
func (r *repairConn) recover(first uint32, count int, x []byte) {
	missing, lost := 0, uint32(0)
	for i := range uint32(count) {
		if b := r.held(first + i); b != nil {
			if len(b)+2 > len(x) {
				return
			}
			mix(x, b)
		} else {
			missing++
			lost = first + i
		}
	}
	if missing != 1 {
		return
	}
	n := int(x[0])<<8 | int(x[1])
	if n == 0 || n+2 > len(x) {
		return
	}
	r.repaired++
	r.gaps++
	r.accept(lost, x[2:n+2])
}
func (r *repairConn) ReadFrom(b []byte) (int, net.Addr, error) {
	select {
	case p, ok := <-r.out:
		if !ok {
			return 0, nil, net.ErrClosed
		}
		return copy(b, p), r.addr, nil
	case <-r.done:
		return 0, nil, net.ErrClosed
	}
}

// protect switches parity on when this connection reports packet loss. It is
// retried without parity once a minute in case the link has recovered.
func (r *repairConn) protect(c *quic.Conn) {
	last := c.ConnectionStats()
	var until time.Time
	for {
		select {
		case <-c.Context().Done():
			return
		case <-time.After(time.Second):
		}
		now := c.ConnectionStats()
		sentBytes, lost := now.BytesSent-last.BytesSent, now.BytesLost-last.BytesLost
		if sentBytes < 200<<10 {
			continue
		}
		last = now
		if float64(lost) > float64(sentBytes)*.0002 {
			until = time.Now().Add(time.Minute)
		}
		r.tx.Lock()
		if on := time.Now().Before(until); on != r.active {
			r.active, r.first, r.parity = on, r.seq, r.parity[:0]
		}
		r.tx.Unlock()
	}
}
func protectPath(p net.PacketConn, c *quic.Conn) {
	if r, ok := p.(*repairConn); ok {
		go r.protect(c)
	}
}

// lossSeen returns and resets the share of incoming packets that went missing.
func (r *repairConn) lossSeen() float64 {
	r.rx.Lock()
	defer r.rx.Unlock()
	v := float64(r.gaps) / float64(max(1, r.got+r.gaps))
	r.got, r.gaps = 0, 0
	return v
}
