package novel

import (
	"context"
	"sync"
	"time"
)

// sleepFunc waits for d, returning early when ctx ends. Tests replace it to
// keep them deterministic.
type sleepFunc func(ctx context.Context, d time.Duration) error

// sleepContext is the real sleep: d wall-clock time or cancellation.
func sleepContext(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// pacer spaces requests apart by delay. A deadline pacer (no ticker, no
// goroutine): each wait reserves the next slot, so sequential callers are
// spaced and a cancellation never corrupts the schedule.
type pacer struct {
	mu    sync.Mutex
	next  time.Time
	delay time.Duration
	sleep sleepFunc
}

func newPacer(delay time.Duration, sleep sleepFunc) *pacer {
	if sleep == nil {
		sleep = sleepContext
	}
	return &pacer{delay: delay, sleep: sleep}
}

// wait blocks until the caller's request may go out.
func (p *pacer) wait(ctx context.Context) error {
	p.mu.Lock()
	now := time.Now()
	var d time.Duration
	if p.next.After(now) {
		d = p.next.Sub(now)
		p.next = p.next.Add(p.delay)
	} else {
		p.next = now.Add(p.delay)
	}
	p.mu.Unlock()
	if d > 0 {
		if err := p.sleep(ctx, d); err != nil {
			return err
		}
	}
	return ctx.Err()
}
