package main

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

var retryPeriod = 30 * time.Second

type paths struct {
	quic         atomic.Pointer[fastLink]
	rtc          atomic.Pointer[rtcClient]
	lock         sync.Mutex
	ctx          context.Context
	cancel       context.CancelFunc
	client       *http.Client
	base         string
	lost, manual chan struct{}
	done         chan struct{}
	lanes        []*fastLink
	lanesDone    chan struct{}
	bytes        atomic.Int64
	stopOnce     sync.Once
}

func (r *route) set(label string) {
	var old string
	r.owner().update(func(s *nativeStatus) { old = s.Route; s.Route = label })
	if old != label {
		writeLog("ROUTE", "Download", old+" -> "+label)
	}
}
func (r *route) fallback() {
	if r.peer != nil && !r.failed.Load() {
		r.set("Tailscale peer")
	} else {
		r.set("HTTPS fallback")
	}
}
func (r *route) start(ctx context.Context, c *http.Client, base string) {
	t := &r.paths
	t.ctx, t.cancel = context.WithCancel(ctx)
	t.client = c
	t.base = base
	t.lost = make(chan struct{}, 1)
	t.manual = make(chan struct{}, 1)
	t.done = make(chan struct{})
	t.lanesDone = make(chan struct{})
	j := r.owner()
	j.Lock()
	j.refresh = t.manual
	j.Unlock()
	r.set("Connecting to QUIC")
	if !r.tryQUIC("initial") && !r.tryTailnet() {
		r.startRTC()
	}
	go r.retryLoop()
	go r.laneLoop()
}
func (r *route) stop() {
	t := &r.paths
	if t.cancel == nil {
		return
	}
	t.stopOnce.Do(func() {
		t.cancel()
		<-t.done
		<-t.lanesDone
		t.lock.Lock()
		for _, l := range t.lanes {
			l.close()
		}
		t.lanes = nil
		t.lock.Unlock()
		if l := t.quic.Load(); l != nil {
			l.close()
		}
		if c := t.rtc.Load(); c != nil {
			c.close()
		}
		j := r.owner()
		j.Lock()
		j.refresh = nil
		j.Status.Refresh = false
		j.Status.Retry = ""
		j.Unlock()
	})
}
func (r *route) tryQUIC(label string) bool {
	t := &r.paths
	start := time.Now()
	l, e := directDial(t.ctx, t.client, t.base, "")
	if e != nil {
		if t.ctx.Err() == nil {
			writeLog("QUIC", "Download", fmt.Sprintf("%s failed after %d ms (%T)", label, time.Since(start).Milliseconds(), e))
		}
		return false
	}
	t.lock.Lock()
	defer t.lock.Unlock()
	l.count = &t.bytes
	t.quic.Store(l)
	go watchQUIC(l.conn, "Receiver")
	r.owner().update(func(s *nativeStatus) { s.Retry = ""; s.Refresh = false })
	writeLog("QUIC", "Download", fmt.Sprintf("%s connected in %d ms", label, time.Since(start).Milliseconds()))
	r.set("Direct QUIC")
	return true
}

// tryTailnet is only worth attempting when the sender is on this tailnet.
func (r *route) tryTailnet() bool {
	t := &r.paths
	if r.peer == nil {
		return false
	}
	l, e := tailnetDial(t.ctx, t.client, t.base)
	if e != nil {
		writeLog("QUIC", "Download", fmt.Sprintf("Tailscale QUIC unavailable (%T)", e))
		return false
	}
	t.lock.Lock()
	defer t.lock.Unlock()
	l.count = &t.bytes
	t.quic.Store(l)
	go watchQUIC(l.conn, "Receiver")
	r.set("Tailscale QUIC")
	return true
}
func (r *route) startRTC() {
	t := &r.paths
	if c := t.rtc.Load(); c != nil {
		select {
		case <-c.done:
			c.close()
			t.rtc.Store(nil)
		default:
			r.set("WebRTC")
			return
		}
	}
	if t.ctx.Err() != nil {
		return
	}
	r.set("Connecting to WebRTC")
	start := time.Now()
	c, e := dialRTC(t.ctx, t.client, t.base)
	if e != nil {
		writeLog("WEBRTC", "Download", fmt.Sprintf("setup failed after %d ms (%T)", time.Since(start).Milliseconds(), e))
		r.fallback()
		return
	}
	t.rtc.Store(c)
	r.set("WebRTC")
}
func (r *route) drop(l *fastLink) {
	t := &r.paths
	t.lock.Lock()
	defer t.lock.Unlock()
	if t.unlane(l) {
		l.close()
		writeLog("QUIC", "Download", "one parallel connection was lost")
		return
	}
	if t.quic.Load() == l && len(t.lanes) > 0 {
		// Another direct connection is healthy, so no route change is needed.
		next := t.lanes[0]
		t.unlane(next)
		t.quic.Store(next)
		l.close()
		writeLog("QUIC", "Download", "one parallel connection was lost")
		return
	}
	if !t.quic.CompareAndSwap(l, nil) {
		return
	}
	l.close()
	writeLog("QUIC", "Download", "stream interrupted")
	r.startRTC()
	select {
	case t.lost <- struct{}{}:
	default:
	}
}
func (r *route) retryLoop() {
	t := &r.paths
	defer close(t.done)
	for {
		if t.quic.Load() != nil {
			select {
			case <-t.ctx.Done():
				return
			case <-t.lost:
			}
			continue
		}
		next := time.Now().Add(retryPeriod)
		for i := 1; i <= 5; i++ {
			label := fmt.Sprintf("QUIC retry %d/5", i)
			r.owner().update(func(s *nativeStatus) { s.Retry = label + " · 30 s interval" })
			select {
			case <-t.ctx.Done():
				return
			case <-time.After(time.Until(next)):
			}
			next = time.Now().Add(retryPeriod)
			r.owner().update(func(s *nativeStatus) { s.Retry = label })
			if r.tryQUIC(label) {
				break
			}
		}
		for t.quic.Load() == nil {
			r.owner().update(func(s *nativeStatus) { s.Refresh = true; s.Retry = "5 retries failed" })
			select {
			case <-t.ctx.Done():
				return
			case <-t.manual:
			}
			r.owner().update(func(s *nativeStatus) { s.Refresh = false; s.Retry = "Trying QUIC" })
			if r.tryQUIC("manual refresh") {
				break
			}
		}
	}
}
func (r *route) directResponse(req *http.Request) (*http.Response, error) {
	t := &r.paths
	if t.cancel == nil {
		return nil, nil
	}
	t.lock.Lock()
	if len(t.lanes) > 0 {
		set := t.direct()
		for _, l := range set {
			l.busy.Add(1)
		}
		t.lock.Unlock()
		return r.splitRead(req, set)
	}
	l, c := t.quic.Load(), t.rtc.Load()
	if l != nil {
		l.busy.Add(1)
	}
	t.lock.Unlock()
	if l != nil {
		resp, e := l.read(req)
		if e == nil {
			if tm, ok := req.Context().Value(timingsKey{}).(*timings); ok {
				tm.link = l
			}
			return resp, nil
		}
		if req.Context().Err() != nil {
			return nil, req.Context().Err()
		}
		r.drop(l)
		c = t.rtc.Load()
	}
	if c != nil {
		resp, e := c.read(req)
		if e == nil {
			if tm, ok := req.Context().Value(timingsKey{}).(*timings); ok {
				tm.rtc = resp.Body.(*rtcBody).transfer
			}
			return resp, nil
		}
		if req.Context().Err() != nil {
			return nil, req.Context().Err()
		}
		t.lock.Lock()
		if t.rtc.CompareAndSwap(c, nil) {
			c.close()
			if t.quic.Load() == nil {
				r.fallback()
			}
		}
		t.lock.Unlock()
	}
	return nil, nil
}
