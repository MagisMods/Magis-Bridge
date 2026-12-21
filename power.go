package main

import (
	"runtime/debug"
	"sync/atomic"
	"time"
)

// The app uses little when nothing moves. Transfers always run at normal
// priority, whether the window is open or not.
var windowHidden atomic.Bool

type powerMode int32

const (
	powerNormal powerMode = iota
	powerBusy             // moving data; ask the system not to slow it down
	powerQuiet            // hidden and idle; ask for the lowest energy use
)

var setPower = func(powerMode) {}

type powerState struct {
	mode  powerMode
	quiet int // seconds without data
	moved bool
}

// step picks a mode once per second and returns how long to rest.
func (p *powerState) step(moving bool) time.Duration {
	if moving {
		p.quiet, p.moved = 0, true
	} else {
		p.quiet++
	}
	want := powerNormal
	switch {
	case p.quiet < 10 && p.moved:
		want = powerBusy
	case windowHidden.Load():
		want = powerQuiet
	}
	if want != p.mode {
		p.mode = want
		setPower(want)
	}
	if p.moved && p.quiet == 30 {
		p.moved = false
		debug.FreeOSMemory() // piece buffers are not needed until the next transfer
	}
	if p.quiet > 30 {
		return 3 * time.Second
	}
	return time.Second
}
