package pricing

import (
	"agentmesh/internal/catalog"
	"context"
	"errors"
	"math"
	"path/filepath"
	"testing"
)

func TestCostsOverridesAndCurrency(t *testing.T) {
	ctx := context.Background()
	db, e := catalog.Open(filepath.Join(t.TempDir(), "catalog.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	s, e := New(ctx, db.DB)
	if e != nil {
		t.Fatal(e)
	}
	u := Usage{Input: 1000000, Output: 1000000, CacheRead: 200000, CacheWrite: 100000}
	v, e := EstimateCost("gpt-4o", u, "USD")
	if e != nil || v != 12.25 {
		t.Fatalf("%f %v", v, e)
	}
	if e = s.Put(ctx, Price{Model: "gpt-4o", Currency: "CNY", Input: 1, Output: 2, CacheRead: .5, CacheWrite: 2}); e != nil {
		t.Fatal(e)
	}
	v, e = s.EstimateCost(ctx, "gpt-4o", u, "CNY")
	if e != nil || math.Abs(v-3) > 1e-9 {
		t.Fatalf("%f %v", v, e)
	}
	usd, _ := s.EstimateCost(ctx, "gpt-4o", u, "USD")
	if math.Abs(usd-3/USDToCNY) > 1e-9 {
		t.Fatal(usd)
	}
	if _, e = s.EstimateCost(ctx, "missing", u, "USD"); !errors.Is(e, ErrUnknownModel) {
		t.Fatal(e)
	}
	if _, e = s.EstimateCost(ctx, "gpt-4o", Usage{Input: 1, CacheRead: 2}, "USD"); e == nil {
		t.Fatal("invalid usage accepted")
	}
	if e = s.Put(ctx, Price{Model: "bad", Currency: "USD", Input: -1}); e == nil {
		t.Fatal("negative price accepted")
	}
}
