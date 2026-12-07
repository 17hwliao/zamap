package otlp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestOTLPPayloadAndNonblockingFailures(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]map[string]any{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p map[string]any
		if json.NewDecoder(r.Body).Decode(&p) != nil {
			t.Error("invalid JSON")
		}
		mu.Lock()
		seen[r.URL.Path] = p
		mu.Unlock()
		w.WriteHeader(200)
	}))
	defer s.Close()
	e, err := New(Config{Enabled: true, Endpoint: s.URL})
	if err != nil {
		t.Fatal(err)
	}
	e.Record(Event{Model: "gpt-4o", Status: "success", Duration: time.Millisecond, Input: 10, Output: 2})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err = e.Close(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	for path, key := range map[string]string{"/v1/traces": "resourceSpans", "/v1/metrics": "resourceMetrics"} {
		if _, ok := seen[path][key]; !ok {
			t.Fatalf("missing OTLP %s: %+v", path, seen)
		}
	}
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { time.Sleep(100 * time.Millisecond); w.WriteHeader(503) }))
	defer slow.Close()
	e, err = New(Config{Enabled: true, Endpoint: slow.URL, TimeoutMS: 10})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	for range 2000 {
		e.Record(Event{Status: "error"})
	}
	if time.Since(start) > 100*time.Millisecond {
		t.Fatal("Record blocked")
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel2()
	if err = e.Close(ctx2); err != nil {
		t.Fatal(err)
	}
	if e.Failures.Load() == 0 || e.Dropped.Load() == 0 {
		t.Fatal("missing failed/dropped accounting")
	}
}
