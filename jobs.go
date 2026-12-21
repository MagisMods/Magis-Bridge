package main

import (
	"context"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// downloadJob is one download. The Start download button uses nativeJob, and
// every running queue entry has its own.
type downloadJob struct {
	raw, destination, reusePath string
	generation                  uint64
	refresh                     chan struct{}
	sync.Mutex
	Status   nativeStatus
	partial  string
	identity os.FileInfo
	Cancel   context.CancelFunc

	wire     atomic.Int64 // network bytes
	priority atomic.Int32 // 1 high, 0 normal, -1 low
	node     atomic.Pointer[swarmNode]
	pace     *throttle // set only while a more important download runs
}

var nativeJob downloadJob

type jobContextKey struct{}

func withJob(ctx context.Context, j *downloadJob) context.Context {
	return context.WithValue(ctx, jobContextKey{}, j)
}
func jobFrom(ctx context.Context) *downloadJob {
	if j, ok := ctx.Value(jobContextKey{}).(*downloadJob); ok {
		return j
	}
	return &nativeJob
}
func (j *downloadJob) update(f func(*nativeStatus)) {
	j.Lock()
	defer j.Unlock()
	old := j.Status
	f(&j.Status)
	if (old.Detail != "" && old.Detail != j.Status.Detail) || (old.Route != "" && old.Route != "Connecting to peer" && j.Status.Route != "Connecting to peer" && old.Route != j.Status.Route) {
		j.Status.Switches++
	}
}
func (j *downloadJob) state() nativeStatus { j.Lock(); defer j.Unlock(); return j.Status }
func (j *downloadJob) running() bool       { j.Lock(); defer j.Unlock(); return j.Cancel != nil }

var jobs struct {
	sync.Mutex
	active map[*downloadJob]bool
}

func activeJobs() (out []*downloadJob) {
	jobs.Lock()
	defer jobs.Unlock()
	for j := range jobs.active {
		out = append(out, j)
	}
	return
}
func downloading() bool { return len(activeJobs()) > 0 || nativeJob.running() }

// partials stops two downloads from writing the same unfinished file.
var partials sync.Map

// start runs the job unless it is busy. Caller holds the job's lock. done is
// called afterwards without any lock held.
func (j *downloadJob) start(raw, dst, reuse string, done func(nativeStatus, error)) bool {
	if j.Cancel != nil {
		return false
	}
	ctx, cancel := context.WithCancel(withJob(context.Background(), j))
	j.partial, j.identity, j.Cancel = "", nil, cancel
	j.Status = nativeStatus{Phase: "Connecting"}
	j.raw, j.destination, j.reusePath = raw, dst, reuse
	j.generation++
	jobs.Lock()
	if jobs.active == nil {
		jobs.active = map[*downloadJob]bool{}
	}
	jobs.active[j] = true
	jobs.Unlock()
	go func() {
		defer cancel()
		e := nativeReceive(ctx, raw, dst, reuse)
		if e != nil && ctx.Err() != nil {
			e = context.Canceled
		}
		if file := j.state().File; e == nil && file != "" && currentSettings().Extract && isArchive(file) {
			extractFinished(ctx, file)
		}
		j.Lock()
		j.Cancel = nil
		if e != nil {
			j.Status.Phase = "Stopped"
			if e != context.Canceled {
				j.Status.Error = e.Error()
			}
		} else {
			j.partial, j.identity = "", nil
			j.Status.Phase = "Completed"
		}
		st := j.Status
		j.Unlock()
		jobs.Lock()
		delete(jobs.active, j)
		jobs.Unlock()
		if done != nil {
			done(st, e)
		}
	}()
	return true
}

// stopLocked cancels the job. Caller holds its lock.
func (j *downloadJob) stopLocked() {
	j.generation++
	if j.Cancel != nil {
		j.Status.Phase = "Stopping"
		j.Cancel()
	}
}
func (j *downloadJob) stop() { j.Lock(); defer j.Unlock(); j.stopLocked() }

// balanceJobs runs once a second. When downloads of different importance run
// together, the less important ones are held to a share of the measured total.
// The most important ones are never limited, so no bandwidth is wasted.
type jobBalance struct {
	last map[*downloadJob]int64
	peak float64
	at   time.Time
}

func (b *jobBalance) step() {
	now, list := time.Now(), activeJobs()
	if len(list) < 2 && len(b.last) < 2 {
		b.last, b.at = map[*downloadJob]int64{}, now
		for _, j := range list {
			b.last[j] = j.wire.Load()
		}
		return
	}
	seconds := max(.2, now.Sub(b.at).Seconds())
	b.at = now
	rate := map[*downloadJob]float64{}
	next := map[*downloadJob]int64{}
	var total float64
	top := int32(-2)
	for _, j := range list {
		v := j.wire.Load()
		next[j] = v
		if old, ok := b.last[j]; ok {
			rate[j] = float64(v-old) / seconds
			total += rate[j]
		}
		if rate[j] > 0 {
			top = max(top, j.priority.Load())
		}
	}
	b.last = next
	b.peak = max(total, b.peak*.97)
	for _, j := range list {
		share := 0.0
		if gap := top - j.priority.Load(); gap > 0 && b.peak > 0 {
			share = max(64<<10, b.peak/float64(int(4)<<(2*(gap-1)))) // a quarter, then a sixteenth
		}
		j.Lock()
		if share == 0 {
			if j.pace != nil {
				j.pace.set(0)
			}
			j.pace = nil
		} else {
			if j.pace == nil {
				j.pace = newThrottle()
			}
			j.pace.set(share)
		}
		j.Unlock()
	}
}
func (j *downloadJob) wait(ctx context.Context, n int) error {
	j.wire.Add(int64(n))
	j.Lock()
	p := j.pace
	j.Unlock()
	if p == nil {
		return nil
	}
	return p.wait(ctx, n)
}
