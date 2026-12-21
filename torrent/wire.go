package torrent

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"time"
)

// Peer messages.
const (
	msgChoke = iota
	msgUnchoke
	msgInterested
	msgNotInterested
	msgHave
	msgBitfield
	msgRequest
	msgPiece
	msgCancel
)
const (
	blockSize  = 16 << 10
	maxMessage = blockSize + 9
	protocol   = "\x13BitTorrent protocol"
	quiet      = 2 * time.Minute
)

type bits []byte

func newBits(n int) bits      { return make(bits, (n+7)/8) }
func (b bits) has(i int) bool { return i >= 0 && i/8 < len(b) && b[i/8]&(0x80>>(i%8)) != 0 }
func (b bits) set(i int)      { b[i/8] |= 0x80 >> (i % 8) }
func (b bits) valid(n int) bool {
	return len(b) == (n+7)/8 && (n%8 == 0 || b[len(b)-1]<<(n%8) == 0)
}

type wire struct {
	net.Conn
	r *bufio.Reader
	w *bufio.Writer
	b []byte
}

// handshake greets the other side and checks that both want the same torrent.
// The side that was called learns the torrent first and may refuse it.
func handshake(c net.Conn, want *Hash, accept func(Hash) bool, me [20]byte) (w *wire, h Hash, id [20]byte, e error) {
	c.SetDeadline(time.Now().Add(15 * time.Second))
	w = &wire{Conn: c, r: bufio.NewReaderSize(c, 32<<10), w: bufio.NewWriterSize(c, 32<<10)}
	hello := func(h Hash) error {
		b := append(append(append([]byte(protocol), make([]byte, 8)...), h[:]...), me[:]...)
		_, e := c.Write(b)
		return e
	}
	if want != nil {
		if e = hello(*want); e != nil {
			return
		}
	}
	b := make([]byte, 68)
	if _, e = io.ReadFull(w.r, b); e != nil {
		return
	}
	copy(h[:], b[28:48])
	copy(id[:], b[48:])
	switch {
	case string(b[:20]) != protocol:
		e = errors.New("not a BitTorrent peer")
	case want != nil && h != *want || want == nil && !accept(h):
		e = errors.New("different torrent")
	case id == me:
		e = errors.New("connected to ourselves")
	case want == nil:
		e = hello(h)
	}
	c.SetDeadline(time.Time{})
	return
}

// send queues a message; flush puts it on the network.
func (w *wire) send(id byte, parts ...[]byte) error {
	n := 1
	for _, p := range parts {
		n += len(p)
	}
	w.SetWriteDeadline(time.Now().Add(quiet))
	w.w.Write(binary.BigEndian.AppendUint32(nil, uint32(n)))
	w.w.WriteByte(id)
	var e error
	for _, p := range parts {
		_, e = w.w.Write(p)
	}
	return e
}
func (w *wire) numbers(id byte, v ...uint32) error {
	var b []byte
	for _, x := range v {
		b = binary.BigEndian.AppendUint32(b, x)
	}
	return w.send(id, b)
}

// read returns the next message. The data is valid until the next call.
// Keep-alives come back with ok false.
func (w *wire) read(limit int) (id byte, data []byte, ok bool, e error) {
	w.SetReadDeadline(time.Now().Add(quiet + 30*time.Second))
	var h [4]byte
	if _, e = io.ReadFull(w.r, h[:]); e != nil {
		return
	}
	n := int64(binary.BigEndian.Uint32(h[:]))
	if n == 0 {
		return
	}
	if n > int64(limit) {
		return 0, nil, false, errors.New("message too large")
	}
	if int64(cap(w.b)) < n {
		w.b = make([]byte, n)
	}
	w.b = w.b[:n]
	if _, e = io.ReadFull(w.r, w.b); e != nil {
		return
	}
	return w.b[0], w.b[1:], true, nil
}
