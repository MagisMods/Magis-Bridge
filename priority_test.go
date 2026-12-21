package main

import (
	"context"
	"testing"
	"time"
)

func TestFastestUploaderFirst(t *testing.T) {
	old := currentSettings()
	applySettings(netSettings{Version: 1, Swarm: true})
	wait := priorityWait
	defer func() { priorityWait = wait; applySettings(old) }()
	slow, fast, liar := newPeerID(), newPeerID(), newPeerID()
	tr := newTracker("k", "h", "", 10)
	add := func(id, job string, rates ...peerRate) {
		tr.peers[id] = &trackedPeer{swarmPeer: swarmPeer{ID: id}, seen: time.Now(), job: job, rates: rates}
	}
	// The liar inflates its friend. The honest report still decides.
	add(slow, "slow", peerRate{fast, 200})
	add(fast, "fast", peerRate{slow, 10}, peerRate{liar, 5})
	add(liar, "liar", peerRate{slow, 1 << 30})
	tr.refreshRates()
	if tr.peers[slow].Speed != 10 || tr.peers[fast].Speed != 200 {
		t.Fatal("ranking", tr.peers[slow].Speed, tr.peers[fast].Speed)
	}
	if validRates(slow, []peerRate{{slow, 1}}) || validRates(slow, []peerRate{{fast, 1}, {fast, 2}}) || validRates(slow, []peerRate{{fast, -1}}) {
		t.Fatal("accepted a self, repeated or negative report")
	}
	ctx := context.Background()
	var held []func()
	for range minSends {
		held = append(held, tr.admit(ctx, "slow", 0))
	}
	order, proceed := make(chan string), make(chan bool)
	ask := func(job string, depth int) {
		go func() { done := tr.admit(ctx, job, chunkSize); order <- job; <-proceed; done() }()
		for {
			tr.Lock()
			n := len(tr.queue)
			tr.Unlock()
			if n == depth {
				return
			}
			time.Sleep(time.Millisecond)
		}
	}
	ask("slow", 1)
	ask("fast", 2)
	held[0]()
	if got := <-order; got != "fast" {
		t.Fatal("slow uploader went first")
	}
	proceed <- true
	if got := <-order; got != "slow" {
		t.Fatal("order", got)
	}
	// The slow one still holds the slot. Later requests go ahead once their
	// wait runs out, so nobody is starved.
	priorityWait = 30 * time.Millisecond
	tr.admit(ctx, "slow", 0)()
	proceed <- true
	// Receivers outside the swarm are never queued.
	priorityWait = time.Minute
	tr.admit(ctx, "browser", 0)()
	for _, f := range held[1:] {
		f()
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		tr.Lock()
		sending, queued := tr.sending, len(tr.queue)
		tr.Unlock()
		if sending == 0 && queued == 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("send slots leaked", sending, queued)
		}
	}
	if !tr.given.has(0) || !tr.given.has(1) || tr.given.has(2) {
		t.Fatal("handed-out pieces not recorded")
	}
}
