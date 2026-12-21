package main

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Buffers bound swarm download memory to about 100 MB of pieces.
const swarmBuffers = 12

// buffersEach shares the piece buffers between downloads that run together.
func buffersEach() int { return max(4, swarmBuffers/max(1, len(activeJobs()))) }

var swarmPatience = 2 * time.Minute

type flight struct {
	started time.Time
	by      map[*source]context.CancelFunc
	writing bool
}

// source is the sender's link or one connected peer.
type source struct {
	link    *peerLink // nil for the sender
	window  int
	get     func(ctx context.Context, i int, b []byte) (int64, error)
	speed   atomic.Int64
	fails   int
	retry   time.Time
	started bool
}

type scheduler struct {
	n      *swarmNode
	m      *nativeMeta
	f      *os.File
	store  *blockStore
	sparse bool

	sync.Mutex
	rep     []int         // first piece with identical content
	same    map[int][]int // pieces sharing that content
	flights map[int]*flight
	hold    int // pieces at or past this index await the local file check
	changed chan struct{}
	fatal   error
	moved   time.Time

	disk     sync.Mutex
	buffers  chan *[]byte
	workers  sync.WaitGroup
	wire     atomic.Int64
	reused   atomic.Int64
	fromPeer atomic.Int64
	wasted   atomic.Int64
}

func newScheduler(n *swarmNode, m *nativeMeta, f *os.File, sparse bool) *scheduler {
	buffers := buffersEach()
	s := &scheduler{n: n, m: m, f: f, store: n.store, sparse: sparse, rep: make([]int, len(m.Blocks)), same: map[int][]int{}, flights: map[int]*flight{}, hold: len(m.Blocks), changed: make(chan struct{}), moved: time.Now(), buffers: make(chan *[]byte, buffers)}
	first := make(map[string]int, len(m.Blocks))
	for i, h := range m.Blocks {
		j, ok := first[h]
		if !ok {
			first[h], j = i, i
		}
		s.rep[i] = j
		if ok {
			if len(s.same[j]) == 0 {
				s.same[j] = []int{j}
			}
			s.same[j] = append(s.same[j], i)
		}
	}
	for range buffers {
		s.buffers <- nil
	}
	return s
}

// notify wakes waiting workers. Caller holds the lock.
func (s *scheduler) notify() { close(s.changed); s.changed = make(chan struct{}) }

// pick chooses the rarest piece this source can supply. Equal choices are
// random, so peers collect different pieces and can trade them. When nothing
// is unassigned, one stalled piece may be requested a second time.
func (s *scheduler) pick(ctx context.Context, src *source) (int, context.Context, bool) {
	have, _, _, _ := s.store.snapshot()
	var maps []bitset
	var mine bitset
	for _, l := range s.n.linkList() {
		l.mu.Lock()
		maps = append(maps, l.have)
		if l == src.link {
			mine = l.have
		}
		l.mu.Unlock()
	}
	var given bitset
	if g := s.n.given.Load(); g != nil {
		given = *g
	}
	s.Lock()
	defer s.Unlock()
	best, rarity, ties, front, unassigned := -1, 1<<30, 0, -1, false
	for i := range s.m.Blocks {
		if have.has(i) {
			continue
		}
		if front < 0 {
			front = i
		}
		if !s.sparse && i >= front+64 {
			break
		}
		if s.flights[s.rep[i]] != nil {
			continue
		}
		unassigned = true
		if i >= s.hold || (src.link != nil && !mine.has(i)) {
			continue
		}
		n := 0
		for _, b := range maps {
			if b.has(i) {
				n += 2
			}
		}
		// Ask the sender for pieces it has not handed to anyone yet.
		if src.link == nil && given != nil && given.has(i) {
			n++
		}
		switch {
		case n < rarity:
			best, rarity, ties = i, n, 1
		case n == rarity:
			if ties++; rand.IntN(ties) == 0 {
				best = i
			}
		}
	}
	if best < 0 {
		var oldest time.Time
		for r, fl := range s.flights {
			age := time.Since(fl.started)
			stuck := age > 20*time.Second && src.speed.Load() > 0 && age.Seconds() > 4*chunkSize/float64(src.speed.Load())
			if fl.writing || len(fl.by) != 1 || fl.by[src] != nil || (src.link != nil && !mine.has(r)) || !(stuck || !unassigned && age > 2*time.Second) {
				continue
			}
			if best < 0 || fl.started.Before(oldest) {
				best, oldest = r, fl.started
			}
		}
		if best < 0 {
			return 0, nil, false
		}
	}
	r := s.rep[best]
	fl := s.flights[r]
	if fl == nil {
		fl = &flight{started: time.Now(), by: map[*source]context.CancelFunc{}}
		s.flights[r] = fl
	}
	ctx, cancel := context.WithCancel(ctx)
	fl.by[src] = cancel
	return best, ctx, true
}

// finish stores the first verified copy and discards any later one.
func (s *scheduler) finish(src *source, i int, b []byte, ok bool) bool {
	r := s.rep[i]
	s.Lock()
	fl := s.flights[r]
	if fl == nil {
		s.Unlock()
		return false
	}
	if cancel := fl.by[src]; cancel != nil {
		cancel()
	}
	delete(fl.by, src)
	if !ok || fl.writing {
		if len(fl.by) == 0 && !fl.writing {
			delete(s.flights, r)
		}
		s.notify()
		s.Unlock()
		return false
	}
	fl.writing = true
	for other, cancel := range fl.by {
		if other.link != nil {
			cancel()
		}
	}
	s.Unlock()
	targets := s.same[r]
	if len(targets) == 0 {
		targets = []int{i}
	}
	var e error
	s.disk.Lock()
	for _, j := range targets {
		if s.store.has(j) {
			continue
		}
		if _, e = s.f.WriteAt(b, int64(j)*chunkSize); e != nil {
			break
		}
		s.store.set(j, true)
		if j != i {
			s.reused.Add(int64(len(b)))
		}
	}
	s.disk.Unlock()
	s.Lock()
	delete(s.flights, r)
	s.moved = time.Now()
	if e != nil && s.fatal == nil {
		s.fatal = fmt.Errorf("Could not save the download: %w", e)
	}
	s.notify()
	s.Unlock()
	return e == nil
}
func (s *scheduler) idle(ctx context.Context, ch <-chan struct{}, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-ch:
	case <-t.C:
	}
}

// work runs one request slot. Extra slots stand down for much slower sources,
// so shared buffers go to the peers that finish pieces fastest.
func (s *scheduler) work(ctx context.Context, src *source, slot int) {
	for ctx.Err() == nil && (src.link == nil || src.link.life.Err() == nil) {
		s.Lock()
		ch, wait := s.changed, time.Until(src.retry)
		s.Unlock()
		if wait > 0 {
			s.idle(ctx, nil, min(wait, time.Second))
			continue
		}
		if src.link != nil && s.n.state.Load() == ownerStopped || slot > 0 && s.slow(src) {
			s.idle(ctx, ch, time.Second)
			continue
		}
		var buffer *[]byte
		select {
		case <-ctx.Done():
			return
		case buffer = <-s.buffers:
		}
		i, life, ok := s.pick(ctx, src)
		if !ok {
			s.buffers <- buffer
			s.idle(ctx, ch, time.Second)
			continue
		}
		if buffer == nil {
			b := make([]byte, chunkSize)
			buffer = &b
		}
		b := (*buffer)[:s.m.length(i)]
		start := time.Now()
		wire, e := src.get(life, i, b)
		lost := life.Err() != nil
		s.wire.Add(wire)
		if e == nil {
			rate := int64(float64(len(b)) / max(.001, time.Since(start).Seconds()))
			if old := src.speed.Load(); old > 0 {
				rate = (3*old + rate) / 4
			}
			src.speed.Store(rate)
		}
		used := s.finish(src, i, b, e == nil)
		if e == nil && !used {
			s.wasted.Add(wire)
		}
		if used && src.link != nil {
			s.fromPeer.Add(int64(len(b)))
		}
		s.buffers <- buffer
		if e == errCorrupt {
			s.n.quarantine(src.link)
			return
		}
		s.Lock()
		if e == nil {
			src.fails = 0
		} else if !lost {
			src.fails++
			src.retry = time.Now().Add(min(30*time.Second, 500*time.Millisecond<<min(src.fails, 6)))
		}
		s.Unlock()
	}
}
func (s *scheduler) slow(src *source) bool {
	mine := src.speed.Load()
	if mine == 0 || src.link == nil {
		return false
	}
	for _, l := range s.n.linkList() {
		if l.speed.Load() > mine*6 {
			return true
		}
	}
	return false
}

// reuseLocal checks an existing folder first. Pieces it cannot supply are
// released to the network as the check advances.
func (s *scheduler) reuseLocal(ctx context.Context, local *library, changes *delta) {
	src := &source{}
	b := make([]byte, chunkSize)
	for i := range s.m.Blocks {
		if ctx.Err() != nil {
			return
		}
		s.Lock()
		claim := !s.store.has(i) && s.flights[s.rep[i]] == nil
		if claim {
			s.flights[s.rep[i]] = &flight{started: time.Now(), by: map[*source]context.CancelFunc{src: func() {}}}
		}
		s.Unlock()
		if claim {
			p := b[:s.m.length(i)]
			ok := local.match(ctx, int64(i)*chunkSize, p, s.m.Blocks[i])
			var wire int64
			if !ok {
				ok, wire = changes.rebuild(ctx, int64(i)*chunkSize, p, s.m.Blocks[i])
				s.wire.Add(wire)
			}
			if s.finish(src, i, p, ok) {
				s.reused.Add(int64(len(p)) - wire)
			}
		}
		s.Lock()
		s.hold = i + 1
		s.Unlock()
	}
}

// replaceSlow frees a full connection table by dropping its weakest link when
// other peers are waiting to be tried.
func (n *swarmNode) replaceSlow() {
	links := n.linkList()
	if len(links) < maxLinks {
		return
	}
	n.mu.Lock()
	waiting := false
	for id, k := range n.known {
		waiting = waiting || n.links[id] == nil && time.Now().After(k.retry) && time.Since(k.seen) < time.Minute
	}
	n.mu.Unlock()
	var worst *peerLink
	var fastest int64
	for _, l := range links {
		fastest = max(fastest, l.speed.Load())
		if time.Since(l.since) > 45*time.Second && (worst == nil || l.speed.Load() < worst.speed.Load()) {
			worst = l
		}
	}
	if !waiting || worst == nil || worst.speed.Load() > fastest/8 {
		return
	}
	n.detach(worst)
	n.mu.Lock()
	if k := n.known[worst.id]; k != nil {
		k.retry = time.Now().Add(5 * time.Minute)
	}
	n.mu.Unlock()
}

// swarmTransfer downloads every missing piece from the sender and any
// connected peers. It returns with all progress checkpointed.
func swarmTransfer(parent context.Context, n *swarmNode, data *http.Client, base, partial string, f *os.File, local *library, changes *delta) (e error) {
	ctx, cancel := context.WithCancel(parent)
	s := newScheduler(n, n.m, f, markSparse(f))
	if local != nil {
		s.hold = 0
	}
	_, _, resumed, _ := s.store.snapshot()
	start, last, saved := time.Now(), time.Now(), uint64(0)
	defer func() {
		cancel()
		s.workers.Wait()
		if ce := saveCheckpoint(partial, f, s.store); e == nil {
			e = ce
		}
		_, count, _, _ := s.store.snapshot()
		writeLog("SWARM", n.m.Name, fmt.Sprintf("pieces=%d/%d from_peers=%.2fMB payload=%.2fMB duplicate_payload=%.2fMB reused=%.2fMB seconds=%.1f", count, len(n.m.Blocks), float64(s.fromPeer.Load())/1e6, float64(s.wire.Load())/1e6, float64(s.wasted.Load())/1e6, float64(s.reused.Load())/1e6, time.Since(start).Seconds()))
	}()
	run := func(src *source) {
		for i := range src.window {
			s.workers.Add(1)
			go func() { defer s.workers.Done(); s.work(ctx, src, i) }()
		}
	}
	run(&source{window: 4, get: func(ctx context.Context, i int, b []byte) (int64, error) {
		r := <-fetchTries(ctx, data, base+"data", n.m, i, b, 1)
		return r.wire, r.err
	}})
	if local != nil {
		s.workers.Add(1)
		go func() { defer s.workers.Done(); s.reuseLocal(ctx, local, changes) }()
	}
	peers := map[*peerLink]bool{}
	kept := ""
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		live := map[*peerLink]bool{}
		for _, l := range n.linkList() {
			live[l] = true
			if !peers[l] {
				run(&source{link: l, window: 2, get: func(ctx context.Context, i int, b []byte) (int64, error) { return l.block(ctx, n.m, i, b) }})
			}
		}
		peers = live
		n.replaceSlow()
		// Remember backups as they appear, in case the app closes suddenly.
		if now := strings.Join(n.backups(), " "); now != kept {
			kept = now
			knownSwarm{Link: n.base, Hash: n.m.Hash, identity: identity{n.id, n.token, n.backups()}}.save()
		}
		_, count, done, version := s.store.snapshot()
		s.Lock()
		s.notify()
		ch, fatal, moved := s.changed, s.fatal, s.moved
		if st := n.state.Load(); st == ownerStopped {
			s.moved = time.Now()
		}
		s.Unlock()
		jobFrom(parent).update(func(st *nativeStatus) {
			st.Done = done
			st.Reused = resumed + s.reused.Load()
			st.Speed = float64(s.wire.Load()) / max(.001, time.Since(start).Seconds())
			st.Peers = len(live)
			st.PeerBytes = s.fromPeer.Load()
			switch {
			case n.state.Load() == ownerStopped:
				st.Phase = "Waiting for sender"
			case st.Phase == "Waiting for sender" || st.Phase == "":
				st.Phase = "Downloading"
			}
		})
		switch {
		case parent.Err() != nil:
			return parent.Err()
		case fatal != nil:
			return fatal
		case count == len(n.m.Blocks):
			return nil
		case n.state.Load() == ownerRevoked:
			return fmt.Errorf("The sender removed this link. Partial download retained.")
		case time.Since(moved) > swarmPatience:
			return fmt.Errorf("No available source has the remaining pieces. Partial download retained.")
		}
		if version != saved && time.Since(last) > checkpointPeriod {
			if e := saveCheckpoint(partial, f, s.store); e != nil {
				return fmt.Errorf("Could not save download progress: %w", e)
			}
			saved, last = version, time.Now()
		}
		select {
		case <-parent.Done():
		case <-n.wake:
		case <-ch:
			// Finished pieces arrive quickly on fast links. Batch the updates.
			s.idle(ctx, nil, 50*time.Millisecond)
		case <-tick.C:
		}
	}
}
