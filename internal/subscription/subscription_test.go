package subscription

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var local = Access{LocalKey: true, Loopback: true}

func TestDefaultAndLocalOnly(t *testing.T) {
	p := New(false, nil)
	if p.Register(Account{ID: "a"}, Token{}, nil, nil, nil) != ErrDisabled {
		t.Fatal("disabled")
	}
	if _, e := p.Token(context.Background(), "a", local); e != ErrDisabled {
		t.Fatal(e)
	}
	p = New(true, nil)
	for _, a := range []Access{{}, {LocalKey: true}, {Loopback: true}} {
		if _, e := p.Token(context.Background(), "a", a); e != ErrLocalOnly {
			t.Fatal(e)
		}
	}
}
func TestRefreshSingleflightCooldownRevocation(t *testing.T) {
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	p := New(true, func() time.Time { return now })
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	err := p.Register(Account{ID: "a", Provider: "fixture"}, Token{}, func(context.Context) (Token, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return Token{"secret", now.Add(time.Hour)}, nil
	}, func(context.Context) error { return nil }, nil)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, e := p.Token(context.Background(), "a", local)
			if e != nil || v.Value != "secret" {
				t.Errorf("%+v %v", v, e)
			}
		}()
	}
	<-started
	close(release)
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
	p.Report("a", 429, 2*time.Minute)
	if _, e := p.Token(context.Background(), "a", local); e != ErrCooling {
		t.Fatal(e)
	}
	now = now.Add(3 * time.Minute)
	if _, e := p.Token(context.Background(), "a", local); e != nil {
		t.Fatal(e)
	}
	p.Report("a", 401, time.Minute)
	now = now.Add(2 * time.Minute)
	if _, e := p.Token(context.Background(), "a", local); e != nil || calls.Load() != 2 {
		t.Fatal(e, calls.Load())
	}
	if e := p.Revoke(context.Background(), "a"); e != nil {
		t.Fatal(e)
	}
	if _, e := p.Token(context.Background(), "a", local); e != ErrUnavailable {
		t.Fatal(e)
	}
	if !p.List()[0].Revoked {
		t.Fatal("metadata")
	}
}
func TestCanceledWaiterAndRevokedRefresh(t *testing.T) {
	p := New(true, nil)
	started := make(chan struct{})
	release := make(chan struct{})
	_ = p.Register(Account{ID: "a", Provider: "mock"}, Token{}, func(context.Context) (Token, error) {
		close(started)
		<-release
		return Token{"s", time.Now().Add(time.Hour)}, nil
	}, func(context.Context) error { return errors.New("remote revoke failed") }, nil)
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error)
	go func() { _, e := p.Token(ctx, "a", local); result <- e }()
	<-started
	cancel()
	if e := <-result; !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if e := p.Revoke(context.Background(), "a"); e == nil {
		t.Fatal("remote failure must be reported")
	}
	close(release)
	if _, e := p.Token(context.Background(), "a", local); e != ErrUnavailable {
		t.Fatal(e)
	}
}

type fakeClock struct{ now time.Time }

func (f *fakeClock) Now() time.Time                       { return f.now }
func (f *fakeClock) After(time.Duration) <-chan time.Time { return make(chan time.Time) }
func TestDailyWindowDeterministic(t *testing.T) {
	clock := &fakeClock{time.Date(2026, 12, 7, 8, 59, 0, 0, time.UTC)}
	p := New(true, clock.Now)
	var calls int
	_ = p.Register(Account{ID: "a", Provider: "fixture"}, Token{}, func(context.Context) (Token, error) { calls++; return Token{"s", clock.now.Add(10 * time.Minute)}, nil }, func(context.Context) error { return nil }, nil)
	w := &Warmup{Pool: p, Clock: clock, StartHour: 9, Window: time.Hour}
	if e := w.Tick(context.Background()); e != nil || calls != 0 {
		t.Fatal(e, calls)
	}
	clock.now = clock.now.Add(time.Minute)
	_ = w.Tick(context.Background())
	_ = w.Tick(context.Background())
	if calls != 1 {
		t.Fatal(calls)
	}
	clock.now = clock.now.AddDate(0, 0, 1)
	_ = w.Tick(context.Background())
	if calls != 2 {
		t.Fatal(calls)
	}
	clock.now = clock.now.Add(time.Hour)
	_ = w.Tick(context.Background())
	if calls != 2 {
		t.Fatal("window end is exclusive")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if e := w.Run(ctx); e != nil {
		t.Fatal(e)
	}
	w.StartHour = 25
	if w.Tick(context.Background()) == nil {
		t.Fatal("invalid window")
	}
}
