package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// One QUIC connection slows sharply on links with random packet loss. Extra
// lanes are opened in trials and kept only when measured throughput rises
// enough to justify them. Gaming mode always uses a single lane.
const maxLanes = 8

var laneWindow = 4 * time.Second

type laneTuner struct {
	before     float64
	prev, hold int
	warm       bool
	limit      int // most to use; zero means maxLanes
}

// step returns how many lanes to use next. It doubles them for a trial and
// returns to the earlier count unless throughput rose by an eighth.
func (t *laneTuner) step(rate float64, lanes int, capped bool) int {
	if capped {
		t.prev, t.hold = 0, 2
		return 1
	}
	if !t.warm {
		t.warm = true // the first window includes the startup burst
		return lanes
	}
	if back := t.prev; back > 0 {
		t.prev = 0
		if rate < t.before*1.125 {
			t.hold = 15
			return back
		}
	}
	if t.hold > 0 {
		t.hold--
		return lanes
	}
	limit := t.limit
	if limit == 0 {
		limit = maxLanes
	}
	if rate < 32<<10 || lanes >= limit {
		return lanes
	}
	t.before, t.prev = rate, lanes
	return min(limit, lanes*2)
}

// direct lists the usable direct connections. Caller holds the lock.
func (t *paths) direct() []*fastLink {
	var out []*fastLink
	if l := t.quic.Load(); l != nil {
		out = append(out, l)
	}
	return append(out, t.lanes...)
}

func (t *paths) parallel() bool { t.lock.Lock(); defer t.lock.Unlock(); return len(t.lanes) > 0 }

// shares divides a piece by recent lane speed, so a slower adapter does not
// hold back a faster one. New lanes start with an average share.
func shares(size int64, set []*fastLink) []int64 {
	var total, known int64
	for _, l := range set {
		if v := l.rate.Load(); v > 0 {
			total += v
			known++
		}
	}
	average := int64(1)
	if known > 0 {
		average = max(1, total/known)
	}
	total += average * (int64(len(set)) - known)
	cut, sum := []int64{0}, int64(0)
	for _, l := range set {
		v := l.rate.Load()
		if v == 0 {
			v = average
		}
		sum += max(v, average/16) // keep measuring slow lanes
		cut = append(cut, sum)
	}
	for i := range cut {
		cut[i] = int64(float64(size) * float64(cut[i]) / float64(sum))
	}
	cut[len(cut)-1] = size
	return cut
}

// readPart fetches bytes from..to of one piece over a reserved lane.
func (r *route) readPart(req *http.Request, l *fastLink, start int64, b []byte, from, to int64, touch func()) error {
	began := time.Now()
	part := req.Clone(req.Context())
	part.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start+from, start+to-1))
	part.Header.Del("X-Magis-Accept")
	res, e := l.read(part)
	if e == nil {
		if res.ContentLength != to-from || !strings.HasPrefix(res.Header.Get("Content-Range"), fmt.Sprintf("bytes %d-%d/", start+from, start+to-1)) {
			e = fmt.Errorf("unexpected part")
		} else {
			_, e = io.ReadFull(pacedBody{res.Body, req.Context(), touch}, b[from:to])
		}
		res.Body.Close()
	}
	if e != nil {
		if req.Context().Err() == nil {
			writeLog("QUIC", "Download", fmt.Sprintf("part failed (%v)", e))
			r.drop(l)
		}
		return e
	}
	now := int64(float64(to-from) / max(.001, time.Since(began).Seconds()))
	if old := l.rate.Load(); old > 0 {
		now = (old + now) / 2
	}
	l.rate.Store(now)
	return nil
}

// splitRead fetches one piece in parts, one per lane. The caller has
// reserved every lane. The complete piece is still hashed by the receiver.
func (r *route) splitRead(req *http.Request, set []*fastLink) (*http.Response, error) {
	var start, end int64
	if _, e := fmt.Sscanf(req.Header.Get("Range"), "bytes=%d-%d", &start, &end); e != nil || start < 0 || end < start || end-start >= chunkSize {
		for _, l := range set {
			l.busy.Add(-1)
		}
		return nil, fmt.Errorf("invalid range")
	}
	tm, _ := req.Context().Value(timingsKey{}).(*timings)
	touch := func() {}
	if tm != nil && tm.touch != nil {
		touch = tm.touch
	}
	began := time.Now()
	b := make([]byte, end-start+1)
	errs := make([]error, len(set))
	cut := shares(int64(len(b)), set)
	var wait sync.WaitGroup
	for i, l := range set {
		from, to := cut[i], cut[i+1]
		if from >= to {
			l.busy.Add(-1)
			continue
		}
		wait.Add(1)
		go func() {
			defer wait.Done()
			e := r.readPart(req, l, start, b, from, to, touch)
			if e != nil && req.Context().Err() == nil {
				// One lane failed. Another can finish this part.
				r.paths.lock.Lock()
				other := r.paths.lane()
				r.paths.lock.Unlock()
				if other != nil {
					e = r.readPart(req, other, start, b, from, to, touch)
				}
			}
			errs[i] = e
		}()
	}
	wait.Wait()
	for _, e := range errs {
		if e != nil {
			return nil, e
		}
	}
	h := http.Header{}
	h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, r.size))
	if tm != nil {
		tm.rtc = time.Since(began)
	}
	return &http.Response{StatusCode: 206, Request: req, Header: h, ContentLength: int64(len(b)), Body: &rtcBody{ReadCloser: io.NopCloser(bytes.NewReader(b)), transfer: time.Since(began)}}, nil
}

// lane reserves the least busy direct connection. Caller holds the lock.
func (t *paths) lane() *fastLink {
	var best *fastLink
	for _, l := range t.direct() {
		if best == nil || l.busy.Load() < best.busy.Load() {
			best = l
		}
	}
	if best != nil {
		best.busy.Add(1)
	}
	return best
}

// unlane removes an extra connection. Caller holds the lock.
func (t *paths) unlane(l *fastLink) bool {
	for i, x := range t.lanes {
		if x == l {
			t.lanes = append(t.lanes[:i:i], t.lanes[i+1:]...)
			return true
		}
	}
	return false
}
func (r *route) laneLoop() {
	t := &r.paths
	defer close(t.lanesDone)
	if !r.parts {
		return // older senders only serve whole pieces
	}
	var tune laneTuner
	last, at := t.bytes.Load(), time.Now()
	for {
		select {
		case <-t.ctx.Done():
			return
		case <-time.After(laneWindow):
		}
		now, bytes := time.Now(), t.bytes.Load()
		rate := float64(bytes-last) / now.Sub(at).Seconds()
		last, at = bytes, now
		t.lock.Lock()
		count := len(t.direct())
		t.lock.Unlock()
		if count == 0 || rate == 0 {
			tune = laneTuner{}
			continue
		}
		c := currentSettings()
		limit := c.DownloadMbps * 125000
		if count == 1 && !r.worthLanes() {
			tune = laneTuner{warm: true}
			continue
		}
		want := tune.step(rate, count, c.Gaming || limit > 0 && rate > limit*.8)
		switch {
		case want > count:
			var l *fastLink
			for ; count < want; count++ {
				var used []string
				t.lock.Lock()
				for _, x := range t.direct() {
					used = append(used, x.path)
				}
				t.lock.Unlock()
				adapter := laneAdapter(used)
				next, e := directDial(t.ctx, t.client, t.base, adapter)
				if e == nil && adapter != "" {
					next.path = adapter
				}
				if e != nil {
					break
				}
				l = next
				l.count = &t.bytes
				t.lock.Lock()
				t.lanes = append(t.lanes, l)
				t.lock.Unlock()
				go watchQUIC(l.conn, "Receiver lane")
			}
			if l == nil {
				tune.prev, tune.hold = 0, 15
				continue
			}
			writeLog("QUIC", "Download", fmt.Sprintf("Trying %d parallel connections, was %s%s", count, mbps(rate), onAdapters(t, l)))
			// A lane idles until a piece is free for it. Judge it on a full
			// window that starts after it has carried data for a while.
			for l.busy.Load() == 0 && l.conn.Context().Err() == nil {
				select {
				case <-t.ctx.Done():
					return
				case <-time.After(100 * time.Millisecond):
				}
			}
			select {
			case <-t.ctx.Done():
				return
			case <-time.After(laneWindow):
			}
			last, at = t.bytes.Load(), time.Now()
		case want < count:
			writeLog("QUIC", "Download", fmt.Sprintf("Using %d of %d parallel connections, was %s", want, count, mbps(rate)))
			for ; count > want; count-- {
				t.lock.Lock()
				var l *fastLink
				if n := len(t.lanes); n > 0 {
					l = t.lanes[n-1]
					t.unlane(l)
				}
				t.lock.Unlock()
				if l == nil {
					break
				}
				go func() {
					// Let parts already in flight finish on the retired lane.
					for end := time.Now().Add(2 * time.Minute); l.busy.Load() > 0 && time.Now().Before(end) && t.ctx.Err() == nil; {
						time.Sleep(200 * time.Millisecond)
					}
					l.close()
				}()
			}
		}
	}
}

// onAdapters names the network adapters in use when several are combined.
func onAdapters(t *paths, _ *fastLink) string {
	if !currentSettings().Multipath {
		return ""
	}
	t.lock.Lock()
	defer t.lock.Unlock()
	var names []string
	for _, l := range t.direct() {
		names = append(names, l.path)
	}
	return " using " + strings.Join(names, ", ")
}

// worthLanes skips trials on connections that one lane already fills. More
// lanes help with packet loss, long delays and a second network adapter.
func (r *route) worthLanes() bool {
	l := r.paths.quic.Load()
	if l == nil || l.pipe == nil {
		return true // no loss reading from older senders
	}
	return l.pipe.lossSeen() > .0003 || l.conn.ConnectionStats().MinRTT > 100*time.Millisecond || currentSettings().Multipath && len(usableAdapters()) > 1
}
