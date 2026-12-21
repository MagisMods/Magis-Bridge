package main

import (
	"context"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	quic "github.com/quic-go/quic-go"
)

// Swarm members can open extra connections to each other under the same rules
// as direct downloads: only while they measurably help.
const maxPeerLanes = 4

type peerLane struct {
	conn *quic.Conn
	end  func()
	busy atomic.Int32
	once sync.Once
}

// close says goodbye and keeps the socket for a moment. If that message is
// lost, the next packet from the other side gets it again. Otherwise they
// would wait 20 seconds to notice.
func (p *peerLane) close() {
	p.once.Do(func() { p.conn.CloseWithError(0, "done"); time.AfterFunc(time.Second, p.end) })
}

// laneQuiet is how long a part may stand still before another lane takes over.
// Slow links get more time, so a part is never restarted just for being slow.
func (l *peerLink) laneQuiet() time.Duration {
	v := l.speed.Load()
	if v == 0 {
		return 10 * time.Second
	}
	return min(idleTimeout, max(3*time.Second, time.Duration(float64(2<<20)/float64(v)*float64(time.Second))))
}

// lanes lists live connections, the first one always included.
func (l *peerLink) lanes() []*peerLane {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]*peerLane(nil), l.paths...)
}
func (l *peerLink) leastBusy() *peerLane { return l.leastBusyExcept(nil) }

// leastBusyExcept avoids one lane if there is any other.
func (l *peerLink) leastBusyExcept(not *peerLane) *peerLane {
	var best *peerLane
	for _, p := range l.lanes() {
		if p.conn.Context().Err() == nil && (best == nil || best == not || p != not && p.busy.Load() < best.busy.Load()) {
			best = p
		}
	}
	return best
}
func (l *peerLink) dropLane(p *peerLane) {
	l.mu.Lock()
	for i, x := range l.paths {
		if x == p && i > 0 {
			l.paths = append(l.paths[:i:i], l.paths[i+1:]...)
			break
		}
	}
	l.mu.Unlock()
	p.close()
}

// attachLane adds a connection to an existing link and serves requests on it.
func (n *swarmNode) attachLane(id string, p *peerLane) bool {
	n.mu.Lock()
	l := n.links[id]
	n.mu.Unlock()
	if l == nil || l.conn == nil {
		p.close()
		return false
	}
	l.mu.Lock()
	ok := len(l.paths) < maxPeerLanes
	if ok {
		l.paths = append(l.paths, p)
	}
	l.mu.Unlock()
	if !ok {
		p.close()
		return false
	}
	go watchQUIC(p.conn, "Swarm lane")
	go func() {
		n.serveStreams(l, p.conn)
		l.dropLane(p)
	}()
	// The link owns its lanes.
	context.AfterFunc(l.life, p.close)
	return true
}

// tunePeer runs on the downloading side of one link.
func (n *swarmNode) tunePeer(l *peerLink) {
	tune := laneTuner{limit: maxPeerLanes}
	last, at := l.bytes.Load(), time.Now()
	for {
		select {
		case <-l.life.Done():
			return
		case <-time.After(laneWindow):
		}
		now, bytes := time.Now(), l.bytes.Load()
		rate := float64(bytes-last) / now.Sub(at).Seconds()
		last, at = bytes, now
		lanes := l.lanes()
		if n.store.complete() {
			for _, p := range lanes[1:] {
				l.dropLane(p)
			}
			return
		}
		if rate < 32<<10 {
			tune = laneTuner{limit: maxPeerLanes}
			continue
		}
		if len(lanes) == 1 && l.pipe != nil && l.pipe.lossSeen() < .0003 && l.conn.ConnectionStats().MinRTT < 100*time.Millisecond {
			tune = laneTuner{limit: maxPeerLanes, warm: true}
			continue
		}
		c := currentSettings()
		want := tune.step(rate, len(lanes), c.Gaming || c.DownloadMbps > 0 && float64(received.Load()) > 0 && rate > c.DownloadMbps*125000*.8)
		for count := len(lanes); count < want; count++ {
			if e := n.dialPeer(l.id, true); e != nil {
				tune.prev, tune.hold = 0, 15
				break
			}
		}
		for count := len(lanes); count > want; count-- {
			p := lanes[count-1]
			l.mu.Lock()
			for i, x := range l.paths {
				if x == p {
					l.paths = append(l.paths[:i:i], l.paths[i+1:]...)
					break
				}
			}
			l.mu.Unlock()
			go func() {
				for end := time.Now().Add(time.Minute); p.busy.Load() > 0 && time.Now().Before(end) && l.life.Err() == nil; {
					time.Sleep(100 * time.Millisecond)
				}
				p.close()
			}()
		}
		if got := len(l.lanes()); got != len(lanes) {
			writeLog("SWARM", n.m.Name, fmt.Sprintf("Source %05d using %d connections, was %d at %s", l.number(), got, len(lanes), mbps(rate)))
			select { // let pieces already in flight finish first
			case <-l.life.Done():
				return
			case <-time.After(laneWindow):
			}
			last, at = l.bytes.Load(), time.Now()
		}
	}
}
func (l *peerLink) number() int { l.mu.Lock(); defer l.mu.Unlock(); return l.serial }

// splitBlock downloads one piece in parts, one per lane.
func (l *peerLink) splitBlock(ctx context.Context, i int, b []byte, lanes []*peerLane) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	each := (len(b) + len(lanes) - 1) / len(lanes)
	errs := make(chan error, len(lanes))
	for k, p := range lanes {
		from, to := min(k*each, len(b)), min((k+1)*each, len(b))
		go func() {
			if from == to {
				errs <- nil
				return
			}
			part := func(p *peerLane, quiet time.Duration) error {
				ctx, cancel := context.WithCancel(ctx)
				defer cancel()
				idle := time.AfterFunc(quiet, cancel)
				defer idle.Stop()
				h, r, release, e := l.askOn(ctx, p, peerRequest{Op: "block", Index: i, Start: from, End: to}, 4096)
				if e != nil {
					return e
				}
				defer release()
				if h.Codec != "" || h.Length != to-from {
					return errCorrupt
				}
				_, e = io.ReadFull(pacedBody{r, ctx, func() { idle.Reset(quiet) }}, b[from:to])
				return e
			}
			e := part(p, l.laneQuiet())
			if e != nil && e != errCorrupt && e != errDeclined && ctx.Err() == nil {
				// One lane failed. Another can finish this part.
				if other := l.leastBusyExcept(p); other != nil {
					e = part(other, idleTimeout)
				}
			}
			errs <- e
		}()
	}
	var first error
	for range lanes {
		if e := <-errs; e != nil && first == nil {
			first = e
			cancel()
		}
	}
	return first
}

// partSlots bounds memory for parts, which are smaller than whole pieces.
var partSlots = make(chan struct{}, 32)
