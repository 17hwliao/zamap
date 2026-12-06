package router

import (
	"errors"
	"testing"
	"time"
)

func TestPlannerStrategiesAndAffinity(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	p := NewPlanner(5 * time.Minute)

	cands := []Candidate{
		{ID: "a", Priority: 1, Weight: 1, UsageCount: 10, QuotaRemaining: 0.8, QuotaResetAt: now.Add(10 * time.Hour)},
		{ID: "b", Priority: 2, Weight: 3, UsageCount: 2, QuotaRemaining: 0.5, QuotaResetAt: now.Add(1 * time.Hour)},
		{ID: "c", Priority: 3, Weight: 1, UsageCount: 0, QuotaRemaining: 0.9, QuotaResetAt: now.Add(2 * time.Hour)},
	}

	// order: priority 1 -> 2 -> 3
	ord := p.Order(ModeOrder, AffinityOff, "", cands, now)
	if ord[0].ID != "a" || ord[1].ID != "b" || ord[2].ID != "c" {
		t.Fatalf("ModeOrder unexpected: %+v", ord)
	}

	// usage: least used first (c=0, b=2, a=10)
	usg := p.Order(ModeUsage, AffinityOff, "", cands, now)
	if usg[0].ID != "c" || usg[1].ID != "b" {
		t.Fatalf("ModeUsage unexpected: %+v", usg)
	}

	// smart: soonest reset with quota (b=1h, c=2h, a=10h)
	smt := p.Order(ModeSmart, AffinityOff, "", cands, now)
	if smt[0].ID != "b" || smt[1].ID != "c" {
		t.Fatalf("ModeSmart unexpected: %+v", smt)
	}

	// pace: highest quota remaining / hours (b=0.5/1h=0.5, c=0.9/2h=0.45, a=0.8/10h=0.08)
	pac := p.Order(ModePace, AffinityOff, "", cands, now)
	if pac[0].ID != "b" || pac[1].ID != "c" {
		t.Fatalf("ModePace unexpected: %+v", pac)
	}

	// rotate: advances starting candidate each call
	r1 := p.Order(ModeRotate, AffinityOff, "", cands, now)
	r2 := p.Order(ModeRotate, AffinityOff, "", cands, now)
	if r1[0].ID == r2[0].ID {
		t.Fatalf("ModeRotate did not advance: r1=%s r2=%s", r1[0].ID, r2[0].ID)
	}

	// session affinity: pins "c" to front even under ModeOrder
	p.RecordAffinity("sess-1", "c", now)
	sticky := p.Order(ModeOrder, AffinitySession, "sess-1", cands, now.Add(time.Minute))
	if sticky[0].ID != "c" {
		t.Fatalf("expected session affinity to pin c, got %s", sticky[0].ID)
	}
	// expired affinity falls back to ModeOrder
	expired := p.Order(ModeOrder, AffinitySession, "sess-1", cands, now.Add(10*time.Minute))
	if expired[0].ID != "a" {
		t.Fatalf("expected expired affinity to fall back to a, got %s", expired[0].ID)
	}
}

func TestExpandNestedGroupsAndCycleDetection(t *testing.T) {
	groups := map[string][]string{
		"daily":  {"fast", "strong"},
		"fast":   {"deepseek/deepseek-chat", "google/gemini-2.5-flash"},
		"strong": {"anthropic/claude-opus-4-5", "deepseek/deepseek-chat"},
	}
	flat, err := ExpandNestedGroups("daily", groups)
	if err != nil {
		t.Fatalf("ExpandNestedGroups failed: %v", err)
	}
	if len(flat) != 3 || flat[0] != "deepseek/deepseek-chat" || flat[2] != "anthropic/claude-opus-4-5" {
		t.Fatalf("unexpected flattened group: %+v", flat)
	}

	cyclic := map[string][]string{"g1": {"g2"}, "g2": {"g1"}}
	if _, err := ExpandNestedGroups("g1", cyclic); !errors.Is(err, ErrGroupCycle) {
		t.Fatalf("expected ErrGroupCycle, got %v", err)
	}
}

func TestEvaluateRules(t *testing.T) {
	yes := true
	rules := []RouteRule{
		{Name: "vision", HasImages: &yes, Target: "google/gemini-2.5-pro"},
		{Name: "hard-coding", AgentID: "claude-code", Intent: "refactor", Target: "anthropic/claude-opus-4-5"},
		{Name: "long-ctx", MinTokens: 50000, Target: "google/gemini-2.5-pro"},
	}
	if target, ok := EvaluateRules(rules, RouteContext{AgentID: "claude-code", Intent: "refactor"}); !ok || target != "anthropic/claude-opus-4-5" {
		t.Fatalf("expected refactor rule match, got %q ok=%v", target, ok)
	}
	if target, ok := EvaluateRules(rules, RouteContext{HasImages: true}); !ok || target != "google/gemini-2.5-pro" {
		t.Fatalf("expected vision rule match, got %q ok=%v", target, ok)
	}
}
