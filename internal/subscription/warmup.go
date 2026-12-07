package subscription

import (
	"context"
	"fmt"
	"sync"
	"time"
)

type Clock interface {
	Now() time.Time
	After(time.Duration) <-chan time.Time
}
type realClock struct{}

func (realClock) Now() time.Time                         { return time.Now() }
func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// Warmup refreshes registered accounts once per local calendar day inside a
// configured window. It makes no model requests or paid generation calls.
type Warmup struct {
	Pool      *AccountPool
	Clock     Clock
	StartHour int
	Window    time.Duration
	mu        sync.Mutex
	last      map[string]string
}

func (w *Warmup) Tick(ctx context.Context) error {
	if w.Pool == nil || !w.Pool.Enabled() {
		return ErrDisabled
	}
	if w.StartHour < 0 || w.StartHour > 23 || w.Window <= 0 || w.Window > 24*time.Hour {
		return fmt.Errorf("subscription_warmup_window_invalid")
	}
	clock := w.Clock
	if clock == nil {
		clock = realClock{}
	}
	now := clock.Now()
	start := time.Date(now.Year(), now.Month(), now.Day(), w.StartHour, 0, 0, 0, now.Location())
	if now.Before(start) {
		start = start.AddDate(0, 0, -1)
	}
	if !now.Before(start.Add(w.Window)) {
		return nil
	}
	day := start.Format("2006-01-02")
	var first error
	for _, a := range w.Pool.List() {
		if a.Revoked {
			continue
		}
		w.mu.Lock()
		if w.last == nil {
			w.last = map[string]string{}
		}
		skip := w.last[a.ID] == day
		if !skip {
			w.last[a.ID] = day
		}
		w.mu.Unlock()
		if skip {
			continue
		}
		if _, e := w.Pool.Token(ctx, a.ID, Access{LocalKey: true, Loopback: true}); e != nil && first == nil {
			first = e
		}
	}
	return first
}
func (w *Warmup) Run(ctx context.Context) error {
	clock := w.Clock
	if clock == nil {
		clock = realClock{}
	}
	if w.StartHour < 0 || w.StartHour > 23 || w.Window <= 0 || w.Window > 24*time.Hour {
		return fmt.Errorf("subscription_warmup_window_invalid")
	}
	for {
		if e := w.Tick(ctx); e == ErrDisabled {
			return e
		}
		select {
		case <-ctx.Done():
			return nil
		case <-clock.After(time.Minute):
		}
	}
}
