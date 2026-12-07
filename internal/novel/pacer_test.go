package novel

import (
	"context"
	"testing"
	"time"
)

func TestPacerSpacesRequests(t *testing.T) {
	var waits []time.Duration
	sleep := func(ctx context.Context, d time.Duration) error {
		waits = append(waits, d)
		return nil
	}
	p := newPacer(50*time.Millisecond, sleep)
	ctx := context.Background()
	if err := p.wait(ctx); err != nil {
		t.Fatal(err)
	}
	if err := p.wait(ctx); err != nil {
		t.Fatal(err)
	}
	if err := p.wait(ctx); err != nil {
		t.Fatal(err)
	}
	// The first request goes out at once; the later ones wait for their
	// reserved slot. With a no-op sleep no real time passes, so slot two
	// sits two delays out: the waits grow, they never shrink.
	if len(waits) != 2 {
		t.Fatalf("waits=%v", waits)
	}
	if waits[0] <= 0 || waits[1] < waits[0] {
		t.Errorf("waits=%v, want growing reservations", waits)
	}
	for _, d := range waits {
		if d > 2*time.Second {
			t.Errorf("wait %v runaway", d)
		}
	}
}

func TestPacerReportsCancellation(t *testing.T) {
	sleep := func(ctx context.Context, d time.Duration) error { return ctx.Err() }
	p := newPacer(time.Hour, sleep)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := p.wait(ctx); err == nil {
		t.Error("cancelled wait accepted")
	}
}
