package main

import (
	"fmt"
	"github.com/quic-go/quic-go"
	"sync"
	"time"
)

type timingsKey struct{}
type timings struct {
	link        *fastLink
	touch       func()
	rtc, decode time.Duration
}
type diagnostics struct {
	sync.Mutex
	since                                 time.Time
	wait, body, hash, decode, disk, pause time.Duration
	count, writes                         int64
	wire, logical, reuse                  int64
}

func (d *diagnostics) block(wire int64, n int, delay, read, hash, decode time.Duration) {
	d.Lock()
	defer d.Unlock()
	d.count++
	d.wire += wire
	d.logical += int64(n)
	d.wait += delay
	d.body += read
	d.hash += hash
	d.decode += decode
}
func (d *diagnostics) finish(force bool) {
	d.Lock()
	defer d.Unlock()
	elapsed := time.Since(d.since)
	if elapsed < 15*time.Second && !force {
		return
	}
	if d.count == 0 && d.reuse == 0 && elapsed >= 15*time.Second {
		writeLog("STALL", "Download", fmt.Sprintf("%.1fs without a verified block. Check route, packet loss, retries and disk activity.", elapsed.Seconds()))
	}
	n := time.Duration(max(1, d.count))
	writes := time.Duration(max(1, d.writes))
	writeLog("PERFORMANCE", "Download", fmt.Sprintf("window=%.1fs useful_payload=%.2fMbps verified=%.2fMB reused=%.2fMB blocks=%d avg_wait_headers=%dms avg_receive=%dms avg_decode=%dms avg_sha256=%dms avg_disk_write=%dms adaptive_pause_total=%dms", elapsed.Seconds(), float64(d.wire)*8e-6/elapsed.Seconds(), float64(d.logical)/1e6, float64(d.reuse)/1e6, d.count, (d.wait/n).Milliseconds(), (d.body/n).Milliseconds(), (d.decode/n).Milliseconds(), (d.hash/n).Milliseconds(), (d.disk/writes).Milliseconds(), d.pause.Milliseconds()))
	d.since = time.Now()
	d.wait = 0
	d.body = 0
	d.hash = 0
	d.decode = 0
	d.disk = 0
	d.pause = 0
	d.count = 0
	d.writes = 0
	d.wire = 0
	d.logical = 0
	d.reuse = 0
}
func logQUIC(c *quic.Conn, name string) {
	stats := c.ConnectionStats()
	writeLog("QUIC STATS", name, fmt.Sprintf("rtt=%dms min_rtt=%dms jitter=%dms congestion_window=%dB sent=%dB received=%dB bytes_declared_lost=%d", stats.SmoothedRTT.Milliseconds(), stats.MinRTT.Milliseconds(), stats.MeanDeviation.Milliseconds(), stats.CongestionWindow, stats.BytesSent, stats.BytesReceived, stats.BytesLost))
}
func watchQUIC(c *quic.Conn, name string) {
	liveQUIC.Store(c, true)
	defer liveQUIC.Delete(c)
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			logQUIC(c, name)
		case <-c.Context().Done():
			logQUIC(c, name)
			return
		}
	}
}

// Report separately for each share. Concurrent blocks can overlap.
type sendMetrics struct {
	sync.Mutex
	since           time.Time
	n, raw, payload int64
	read, encode    time.Duration
}

func (p *publication) measure(input, output int, read, encode time.Duration) {
	d := &p.metrics
	d.Lock()
	defer d.Unlock()
	if d.since.IsZero() {
		d.since = time.Now().Add(-read - encode)
	}
	d.n++
	d.raw += int64(input)
	d.payload += int64(output)
	d.read += read
	d.encode += encode
	if time.Since(d.since) < 15*time.Second && d.n > 1 {
		return
	}
	writeLog("SOURCE", p.Name, fmt.Sprintf("blocks=%d original=%.2fMB payload=%.2fMB avg_read_and_check=%dms avg_zstd=%dms", d.n, float64(d.raw)/1e6, float64(d.payload)/1e6, (d.read/time.Duration(d.n)).Milliseconds(), (d.encode/time.Duration(d.n)).Milliseconds()))
	if time.Since(d.since) >= 15*time.Second {
		d.n = 0
		d.raw = 0
		d.payload = 0
		d.read = 0
		d.encode = 0
		d.since = time.Now()
	}
}
