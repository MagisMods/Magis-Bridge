package main

import (
	"context"
	"sort"
	"time"
)

// The sender gives new pieces to the fastest uploaders first, because they can
// pass them on soonest. A person's speed is what other people measured while
// receiving verified pieces from them. Nobody can report their own.
type peerRate struct {
	ID    string
	Speed int64 // bytes per second
}
type waiter struct {
	job   string
	since time.Time
	ready chan struct{}
}

const (
	minSends = 4
	maxSends = 64
)

// Everyone still gets pieces: no request waits longer than this for its turn.
var priorityWait = 12 * time.Second
var fastestFirst = true // switched off only to measure the difference

// rateLocked is the lower middle report, so one inflated claim cannot win
// against an honest one. Zero means not measured yet.
func (t *swarmTracker) rateLocked(id string) int64 {
	var v []int64
	for from, p := range t.peers {
		if from == id {
			continue
		}
		for _, r := range p.rates {
			if r.ID == id {
				v = append(v, r.Speed)
			}
		}
	}
	if len(v) == 0 {
		return 0
	}
	sort.Slice(v, func(i, j int) bool { return v[i] < v[j] })
	return v[(len(v)-1)/2]
}

// refreshRates updates the ranking after an announcement. Caller holds the lock.
func (t *swarmTracker) refreshRates() {
	if time.Since(t.ranked) < time.Second {
		return
	}
	t.ranked = time.Now()
	for id, p := range t.peers {
		p.Speed = t.rateLocked(id)
	}
}
func validRates(self string, r []peerRate) bool {
	if len(r) > maxLinks {
		return false
	}
	for i, x := range r {
		if !validPeerID(x.ID) || x.ID == self || x.Speed < 0 || x.Speed > 1<<36 {
			return false
		}
		for _, y := range r[:i] {
			if x.ID == y.ID {
				return false
			}
		}
	}
	return true
}

// admit waits for a turn to send one piece and returns its release. Receivers
// outside the swarm, and swarms with one downloader, are never delayed.
func (t *swarmTracker) admit(ctx context.Context, job string, start int64) func() {
	if t == nil || job == "" || !fastestFirst || !currentSettings().Swarm {
		return func() {}
	}
	t.Lock()
	known, unfinished := false, 0
	for _, p := range t.peers {
		if p.Have < t.blocks && time.Since(p.seen) < trackerExpiry {
			unfinished++
		}
		known = known || p.job == job
	}
	if !known {
		t.Unlock()
		return func() {}
	}
	if i := int(start / chunkSize); i >= 0 && i < t.blocks {
		if t.given == nil {
			t.given = newBits(t.blocks)
		}
		t.given[i/8] |= 1 << (i % 8)
	}
	if unfinished < 2 {
		t.Unlock()
		return func() {}
	}
	t.tune()
	w := &waiter{job: job, since: time.Now(), ready: make(chan struct{})}
	t.queue = append(t.queue, w)
	t.advance()
	t.Unlock()
	timer := time.NewTimer(priorityWait)
	defer timer.Stop()
	select {
	case <-w.ready:
	case <-timer.C:
	case <-ctx.Done():
	case <-t.end:
	}
	t.Lock()
	for i, x := range t.queue {
		if x == w { // its wait ran out, so it goes ahead anyway
			t.queue = append(t.queue[:i:i], t.queue[i+1:]...)
			t.sending++
			break
		}
	}
	t.Unlock()
	return func() {
		t.Lock()
		t.sending--
		t.advance()
		t.Unlock()
	}
}

// advance starts the best waiting requests. People not measured yet rank in
// the middle. Caller holds the lock.
func (t *swarmTracker) advance() {
	t.allowed = max(t.allowed, minSends)
	for t.sending < t.allowed && len(t.queue) > 0 {
		speed := map[string]int64{}
		var measured []int64
		for _, p := range t.peers {
			if p.job != "" {
				speed[p.job] = p.Speed
			}
			if p.Speed > 0 {
				measured = append(measured, p.Speed)
			}
		}
		middle := int64(1)
		if len(measured) > 0 {
			sort.Slice(measured, func(i, j int) bool { return measured[i] < measured[j] })
			middle = measured[len(measured)/2]
		}
		best, top := 0, int64(-1)
		for i, w := range t.queue {
			v := speed[w.job]
			if v == 0 {
				v = middle
			}
			if v > top { // equal speeds keep arrival order
				best, top = i, v
			}
		}
		close(t.queue[best].ready)
		t.queue = append(t.queue[:best:best], t.queue[best+1:]...)
		t.sending++
	}
}

// tune raises the number of pieces sent at once while that raises total
// upload, so slow receivers never hold back a fast sender. Caller holds the lock.
func (t *swarmTracker) tune() {
	now, bytes := time.Now(), sent.Load()
	d := now.Sub(t.tuned)
	if d < laneWindow {
		return
	}
	rate := float64(bytes-t.tunedBytes) / d.Seconds()
	fresh := d > 5*laneWindow || bytes < t.tunedBytes
	t.tuned, t.tunedBytes = now, bytes
	if fresh {
		t.tuner, t.allowed = laneTuner{limit: maxSends}, minSends
		return
	}
	t.allowed = max(minSends, t.tuner.step(rate, max(t.allowed, minSends), len(t.queue) == 0))
}
