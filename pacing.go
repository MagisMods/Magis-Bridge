package main

import (
	"context"
	"time"
)

// Back off between verified blocks when response latency or disk time climbs.
type pacing struct{ best, delay time.Duration }

func (p *pacing) observe(d time.Duration) {
	if p.best == 0 || d < p.best {
		p.best = d
	}
	if d > p.best*2+25*time.Millisecond {
		p.delay = min(180*time.Millisecond, p.delay+30*time.Millisecond)
	} else {
		p.delay = p.delay * 2 / 3
	}
	p.best += p.best / 100
}
func (p *pacing) yield(ctx context.Context, d time.Duration) error {
	wait := p.delay
	if d > 60*time.Millisecond {
		wait = max(wait, min(180*time.Millisecond, d/2))
	}
	if wait < time.Millisecond {
		return ctx.Err()
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(wait):
		return nil
	}
}
