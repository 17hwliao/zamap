package router

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestIntentClassifierSuccessAndFormats(t *testing.T) {
	cases := []struct {
		name string
		resp string
		want string
	}{
		{name: "plain", resp: "coding", want: "coding"},
		{name: "case_insensitive", resp: "  REASONING. ", want: "reasoning"},
		{name: "json_payload", resp: `{"intent":"chat"}`, want: "chat"},
		{name: "sentence_token", resp: "The intent is coding for this prompt.", want: "coding"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &IntentClassifier{
				Intents: []string{"coding", "reasoning", "chat"},
				Timeout: time.Second,
				Classify: func(ctx context.Context, prompt string) (string, error) {
					return tc.resp, nil
				},
			}
			got, err := c.ClassifyIntent(context.Background(), "Write a Go function to merge two channels")
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestIntentClassifierTimeoutAndFailureDegrade(t *testing.T) {
	cTimeout := &IntentClassifier{
		Intents: []string{"coding", "chat"},
		Timeout: 25 * time.Millisecond,
		Classify: func(ctx context.Context, prompt string) (string, error) {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(250 * time.Millisecond):
				return "coding", nil
			}
		},
	}
	if _, err := cTimeout.ClassifyIntent(context.Background(), "hello"); err == nil {
		t.Fatal("expected timeout error")
	}

	cErr := &IntentClassifier{
		Intents: []string{"coding"},
		Classify: func(ctx context.Context, prompt string) (string, error) {
			return "", errors.New("upstream unavailable")
		},
	}
	if _, err := cErr.ClassifyIntent(context.Background(), "hello"); err == nil {
		t.Fatal("expected upstream error")
	}

	cUnknown := &IntentClassifier{
		Intents: []string{"coding", "chat"},
		Classify: func(ctx context.Context, prompt string) (string, error) {
			return "unrelated_label", nil
		},
	}
	if _, err := cUnknown.ClassifyIntent(context.Background(), "hello"); err == nil {
		t.Fatal("expected unmatched error")
	}
}

func TestNewStrategiesFreeFastCheapExpiringFit(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	p := NewPlanner(5 * time.Minute)

	// ModeFree
	freeOrdered := p.Order(ModeFree, AffinityOff, "", []Candidate{
		{ID: "paid-high", Priority: 1, InputPrice: 10, OutputPrice: 30},
		{ID: "paid-low", Priority: 2, InputPrice: 0.2, OutputPrice: 0.4},
		{ID: "local-free", Priority: 3, IsFree: true},
	}, now)
	if freeOrdered[0].ID != "local-free" || freeOrdered[1].ID != "paid-low" {
		t.Fatalf("ModeFree order unexpected: %+v", freeOrdered)
	}

	// ModeFast
	fastOrdered := p.Order(ModeFast, AffinityOff, "", []Candidate{
		{ID: "slow", Priority: 1, AvgLatencyMs: 900},
		{ID: "unknown", Priority: 0, AvgLatencyMs: 0},
		{ID: "fast", Priority: 2, AvgLatencyMs: 120},
	}, now)
	if fastOrdered[0].ID != "fast" || fastOrdered[1].ID != "slow" || fastOrdered[2].ID != "unknown" {
		t.Fatalf("ModeFast order unexpected: %+v", fastOrdered)
	}

	// ModeCheap
	cheapOrdered := p.Order(ModeCheap, AffinityOff, "", []Candidate{
		{ID: "expensive", Priority: 1, InputPrice: 15, OutputPrice: 75},
		{ID: "unknown", Priority: 0, InputPrice: -1, OutputPrice: -1},
		{ID: "cheap", Priority: 2, InputPrice: 0.15, OutputPrice: 0.6},
	}, now)
	if cheapOrdered[0].ID != "cheap" || cheapOrdered[1].ID != "expensive" || cheapOrdered[2].ID != "unknown" {
		t.Fatalf("ModeCheap order unexpected: %+v", cheapOrdered)
	}

	// ModeExpiring
	expOrdered := p.Order(ModeExpiring, AffinityOff, "", []Candidate{
		{ID: "later", Priority: 1, QuotaRemaining: 0.8, QuotaResetAt: now.Add(6 * time.Hour)},
		{ID: "soon", Priority: 2, QuotaRemaining: 0.4, QuotaResetAt: now.Add(30 * time.Minute)},
		{ID: "empty", Priority: 0, QuotaRemaining: 0, QuotaResetAt: now.Add(5 * time.Minute)},
	}, now)
	if expOrdered[0].ID != "soon" || expOrdered[1].ID != "later" {
		t.Fatalf("ModeExpiring order unexpected: %+v", expOrdered)
	}

	// ModeFit
	fitOrdered, affHit := p.OrderWithContext(ModeFit, AffinityOff, "", RouteContext{EstimatedTokens: 50000}, []Candidate{
		{ID: "small-32k", Priority: 1, ContextWindow: 32000},
		{ID: "huge-1m", Priority: 2, ContextWindow: 1000000},
		{ID: "medium-128k", Priority: 3, ContextWindow: 128000},
	}, now)
	if affHit {
		t.Fatal("expected affHit=false")
	}
	if fitOrdered[0].ID != "medium-128k" || fitOrdered[1].ID != "huge-1m" || fitOrdered[2].ID != "small-32k" {
		t.Fatalf("ModeFit order unexpected: %+v", fitOrdered)
	}
}
