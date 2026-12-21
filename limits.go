package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	quic "github.com/quic-go/quic-go"
	"golang.org/x/time/rate"
)

// Network settings. Speeds are megabits per second and zero means unlimited.
type netSettings struct {
	Version                            int
	UploadMbps, DownloadMbps, PeerMbps float64
	Gaming, Swarm, KeepSeeding         bool
	Helper                             bool // serve swarm pieces over HTTPS
	Repair, Multipath                  bool // experimental transport options
	Extract, DeleteArchive             bool
	AllowSleep, ManualUpdates          bool
	Parallel                           int  // queued downloads at the same time; zero means one
	SkipExtras                         bool // do not queue files a sender adds later
	Public                             bool // take part in public discovery
}

var settingsMu sync.Mutex
var activeSettings atomic.Pointer[netSettings]

func currentSettings() netSettings {
	if s := activeSettings.Load(); s != nil {
		return *s
	}
	return netSettings{Version: 1}
}
func validSettings(s netSettings) bool {
	ok := func(v float64) bool { return v == 0 || (v >= 1 && v <= 100000) }
	return s.Version == 1 && s.Parallel >= 0 && s.Parallel <= 4 && ok(s.UploadMbps) && ok(s.DownloadMbps) && ok(s.PeerMbps)
}
func settingsPath() (string, error) {
	d, e := os.UserConfigDir()
	return filepath.Join(d, "MagisBridge", "network-settings.json"), e
}
func loadSettings() {
	s := netSettings{Version: 1}
	if path, e := settingsPath(); e == nil {
		if b, e := os.ReadFile(path); e == nil {
			var stored netSettings
			if json.Unmarshal(b, &stored) == nil && validSettings(stored) {
				s = stored
			}
		}
	}
	applySettings(s)
}
func storeSettings(s netSettings) error {
	b, _ := json.Marshal(s)
	path, e := settingsPath()
	if e == nil {
		e = writeAtomic(path, b)
	}
	return e
}
func applySettings(s netSettings) {
	activeSettings.Store(&s)
	bandwidth.apply()
}

// writeAtomic replaces a file only after its new contents are on disk.
func writeAtomic(path string, b []byte) error {
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(path), "save-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(b)
	if e == nil {
		e = f.Sync()
	}
	if ce := f.Close(); e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	return os.Rename(f.Name(), path)
}
func settingsAction(w http.ResponseWriter, r *http.Request, action string) bool {
	if action != "network-get" && action != "network-save" {
		return false
	}
	settingsMu.Lock()
	defer settingsMu.Unlock()
	if action == "network-save" {
		var s netSettings
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&s) != nil || !validSettings(s) {
			http.Error(w, "Enter 0 for unlimited, or 1 to 100000 Mbps.", 400)
			return true
		}
		if storeSettings(s) != nil {
			http.Error(w, "Could not save network settings.", 500)
			return true
		}
		applySettings(s)
		go refreshSeeds()
		go startHelper()
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(currentSettings())
	return true
}

// throttle is a token bucket whose rate can change while transfers wait on it.
type throttle struct{ *rate.Limiter }

func newThrottle() *throttle { return &throttle{rate.NewLimiter(rate.Inf, 64<<10)} }
func (t *throttle) set(bytes float64) {
	if bytes <= 0 {
		t.SetLimit(rate.Inf)
		return
	}
	// About 50 ms of data, so coarse timers do not undershoot fast limits.
	t.SetBurst(max(64<<10, int(math.Min(bytes/20, 64<<20))))
	t.SetLimit(rate.Limit(bytes))
}
func (t *throttle) wait(ctx context.Context, n int) error {
	for n > 0 && t.Limit() != rate.Inf {
		k := min(n, 32<<10)
		if e := t.WaitN(ctx, k); e != nil {
			return e
		}
		n -= k
	}
	return ctx.Err()
}

// peerThrottle limits one receiver or swarm peer and follows setting changes.
type peerThrottle struct {
	once sync.Once
	t    *throttle
	last atomic.Uint64
	used atomic.Int64
}

func (p *peerThrottle) wait(ctx context.Context, n int) error {
	if p == nil {
		return nil
	}
	p.once.Do(func() { p.t = newThrottle() })
	p.used.Store(time.Now().Unix())
	want := currentSettings().PeerMbps
	if p.last.Swap(math.Float64bits(want)) != math.Float64bits(want) {
		p.t.set(want * 125000)
	}
	return p.t.wait(ctx, n)
}

// sendWait applies the per-peer limit and then the shared upload limit.
func sendWait(ctx context.Context, p *peerThrottle, n int) error {
	if e := p.wait(ctx, n); e != nil {
		return e
	}
	return bandwidth.up.wait(ctx, n)
}

var received atomic.Int64

func receiveWait(ctx context.Context, n int) error {
	received.Add(int64(n))
	if e := jobFrom(ctx).wait(ctx, n); e != nil {
		return e
	}
	return bandwidth.down.wait(ctx, n)
}

// governor backs transfers off when queueing delay rises, leaving room for
// games and calls. Without a latency signal it holds half the observed peak.
type governor struct{ rate, peak float64 }

const governorFloor = 128 << 10

func (g *governor) step(measured float64, queue time.Duration, known bool) float64 {
	g.peak = max(g.peak, measured)
	if g.peak < governorFloor {
		return 0
	}
	if !known {
		g.rate = max(governorFloor, g.peak/2)
		return g.rate
	}
	if g.rate == 0 {
		g.rate = g.peak * .7
	}
	switch {
	case queue > 25*time.Millisecond:
		g.rate = min(g.rate, max(measured, g.rate/2)) * .8
	case queue < 10*time.Millisecond && measured > g.rate*.75:
		g.rate *= 1.05
	}
	g.rate = max(governorFloor, g.rate)
	return g.rate
}

type bandwidthControl struct {
	up, down *throttle
	sync.Mutex
	upGov, downGov governor
	upCap, downCap float64
	queue          time.Duration
}

var bandwidth = &bandwidthControl{up: newThrottle(), down: newThrottle()}

func tighter(a, b float64) float64 {
	if a <= 0 || (b > 0 && b < a) {
		return b
	}
	return a
}
func (b *bandwidthControl) apply() {
	b.Lock()
	defer b.Unlock()
	s := currentSettings()
	if !s.Gaming {
		b.upGov, b.downGov = governor{}, governor{}
	}
	b.upCap = tighter(s.UploadMbps*125000, b.upGov.rate)
	b.downCap = tighter(s.DownloadMbps*125000, b.downGov.rate)
	b.up.set(b.upCap)
	b.down.set(b.downCap)
}

var liveQUIC sync.Map

// queueing reports the worst delay above each connection's own minimum.
func queueing() (worst time.Duration, known bool) {
	liveQUIC.Range(func(k, _ any) bool {
		s := k.(*quic.Conn).ConnectionStats()
		if s.MinRTT > 0 {
			known = true
			worst = max(worst, s.SmoothedRTT-s.MinRTT)
		}
		return true
	})
	return
}

// governBandwidth runs for the life of the app and costs nothing when idle.
func governBandwidth() {
	lastUp, lastDown, last := sent.Load(), received.Load(), time.Now()
	var balance jobBalance
	var power powerState
	rest := time.Second
	for {
		time.Sleep(rest)
		balance.step()
		up, down, now := sent.Load(), received.Load(), time.Now()
		seconds := now.Sub(last).Seconds()
		ru, rd := max(0, float64(up-lastUp)/seconds), max(0, float64(down-lastDown)/seconds)
		lastUp, lastDown, last = up, down, now
		mu.Lock()
		checking := s.Busy
		mu.Unlock()
		rest = power.step(ru+rd > 1024 || checking || downloading())
		if !currentSettings().Gaming || ru+rd < 1024 {
			continue
		}
		q, known := queueing()
		bandwidth.Lock()
		bandwidth.queue = q
		if ru > 1024 {
			bandwidth.upGov.step(ru, q, known)
		}
		if rd > 1024 {
			bandwidth.downGov.step(rd, q, known)
		}
		bandwidth.Unlock()
		bandwidth.apply()
	}
}

// idleTimeout stops a transfer that makes no progress. It is not a limit on
// total time, so capped or slow links can still finish a block.
const idleTimeout = 60 * time.Second

type pacedBody struct {
	io.Reader
	ctx   context.Context
	touch func()
}

func (p pacedBody) Read(b []byte) (int, error) {
	n, e := p.Reader.Read(b[:min(len(b), 64<<10)])
	if n > 0 {
		if w := receiveWait(p.ctx, n); w != nil {
			return n, w
		}
		p.touch()
	}
	return n, e
}

// watchSpeed samples network payload and verified progress separately.
func watchSpeed(ctx context.Context) {
	type sample struct {
		at             time.Time
		wire, verified int64
	}
	var window []sample
	job := jobFrom(ctx)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		job.update(func(s *nativeStatus) {
			if s.Phase != "Downloading" {
				window = nil
				s.WireSpeed, s.EffectiveSpeed = 0, 0
				return
			}
			window = append(window, sample{time.Now(), job.wire.Load(), s.Done})
			if len(window) > 6 {
				window = window[1:]
			}
			first, last := window[0], window[len(window)-1]
			if d := last.at.Sub(first.at).Seconds(); d > .5 {
				s.WireSpeed = float64(last.wire-first.wire) / d
				s.EffectiveSpeed = max(0, float64(last.verified-first.verified)/d)
			}
		})
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// peerLimit returns the shared limiter for one HTTPS receiver.
func (p *publication) peerLimit(id string) *peerThrottle {
	p.limitMu.Lock()
	defer p.limitMu.Unlock()
	if p.limits == nil {
		p.limits = map[string]*peerThrottle{}
	}
	if t := p.limits[id]; t != nil {
		return t
	}
	if len(p.limits) >= 512 {
		old := time.Now().Add(-time.Minute).Unix()
		for k, t := range p.limits {
			if t.used.Load() < old {
				delete(p.limits, k)
			}
		}
		if len(p.limits) >= 512 {
			id = "overflow"
			if t := p.limits[id]; t != nil {
				return t
			}
		}
	}
	t := &peerThrottle{}
	t.used.Store(time.Now().Unix())
	p.limits[id] = t
	return t
}

func mbps(v float64) string { return fmt.Sprintf("%.1f Mbps", v*8/1e6) }
