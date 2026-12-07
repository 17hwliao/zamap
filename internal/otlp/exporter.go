// Package otlp exports bounded, asynchronous OTLP/HTTP JSON batches. It never
// includes prompts, credentials, URLs, memory content or client key identifiers.
package otlp

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Config struct {
	Enabled   bool   `json:"enabled"`
	Endpoint  string `json:"endpoint"`
	TimeoutMS int    `json:"timeout_ms"`
}
type Event struct {
	Model, Provider, Status string
	Started                 time.Time
	Duration                time.Duration
	Input, Output           int64
}
type Exporter struct {
	cfg      Config
	queue    chan Event
	stop     chan struct{}
	done     chan struct{}
	once     sync.Once
	Dropped  atomic.Uint64
	Failures atomic.Uint64
}

func Validate(c Config) error {
	if !c.Enabled {
		return nil
	}
	u, e := url.Parse(c.Endpoint)
	if e != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && u.Scheme != "http") {
		return errors.New("otlp_endpoint_invalid")
	}
	if c.TimeoutMS < 0 || c.TimeoutMS > 10000 {
		return errors.New("otlp_timeout_invalid")
	}
	return nil
}
func New(c Config) (*Exporter, error) {
	if e := Validate(c); e != nil {
		return nil, e
	}
	if c.TimeoutMS == 0 {
		c.TimeoutMS = 2000
	}
	e := &Exporter{cfg: c, queue: make(chan Event, 256), stop: make(chan struct{}), done: make(chan struct{})}
	go e.run()
	return e, nil
}
func (e *Exporter) Record(v Event) {
	if e == nil || !e.cfg.Enabled {
		return
	}
	select {
	case <-e.stop:
		return
	default:
	}
	select {
	case e.queue <- v:
	default:
		e.Dropped.Add(1)
	}
}
func (e *Exporter) Close(ctx context.Context) error {
	if e == nil {
		return nil
	}
	e.once.Do(func() { close(e.stop) })
	select {
	case <-e.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (e *Exporter) run() {
	defer close(e.done)
	timer := time.NewTicker(250 * time.Millisecond)
	defer timer.Stop()
	batch := make([]Event, 0, 32)
	flush := func() {
		if len(batch) > 0 {
			e.export(batch)
			batch = batch[:0]
		}
	}
	for {
		select {
		case v := <-e.queue:
			batch = append(batch, v)
			if len(batch) >= 32 {
				flush()
			}
		case <-timer.C:
			flush()
		case <-e.stop:
			for {
				select {
				case v := <-e.queue:
					batch = append(batch, v)
					if len(batch) >= 32 {
						flush()
					}
				default:
					flush()
					return
				}
			}
		}
	}
}
func attr(k, v string) map[string]any {
	return map[string]any{"key": k, "value": map[string]string{"stringValue": v}}
}
func id(n int) string { b := make([]byte, n); _, _ = rand.Read(b); return hex.EncodeToString(b) }
func (e *Exporter) export(batch []Event) {
	spans := []any{}
	durations := []any{}
	tokens := []any{}
	for _, v := range batch {
		start := v.Started
		if start.IsZero() {
			start = time.Now().Add(-v.Duration)
		}
		end := start.Add(v.Duration)
		attrs := []any{attr("gen_ai.request.model", v.Model), attr("gen_ai.provider.name", v.Provider), attr("zamap.result", v.Status)}
		status := 1
		if v.Status != "success" {
			status = 2
		}
		spans = append(spans, map[string]any{"traceId": id(16), "spanId": id(8), "name": "zamap.request", "kind": 2, "startTimeUnixNano": fmt.Sprint(start.UnixNano()), "endTimeUnixNano": fmt.Sprint(end.UnixNano()), "attributes": attrs, "status": map[string]int{"code": status}})
		durations = append(durations, map[string]any{"attributes": attrs, "timeUnixNano": fmt.Sprint(end.UnixNano()), "asDouble": v.Duration.Seconds()})
		for _, t := range []struct {
			k string
			n int64
		}{{"input", v.Input}, {"output", v.Output}} {
			a := append(append([]any{}, attrs...), attr("gen_ai.token.type", t.k))
			tokens = append(tokens, map[string]any{"attributes": a, "timeUnixNano": fmt.Sprint(end.UnixNano()), "startTimeUnixNano": fmt.Sprint(start.UnixNano()), "asInt": fmt.Sprint(t.n)})
		}
	}
	resource := map[string]any{"attributes": []any{attr("service.name", "zamap")}}
	payloads := map[string]any{"/v1/traces": map[string]any{"resourceSpans": []any{map[string]any{"resource": resource, "scopeSpans": []any{map[string]any{"scope": map[string]string{"name": "zamap"}, "spans": spans}}}}}, "/v1/metrics": map[string]any{"resourceMetrics": []any{map[string]any{"resource": resource, "scopeMetrics": []any{map[string]any{"scope": map[string]string{"name": "zamap"}, "metrics": []any{map[string]any{"name": "zamap.request.duration", "unit": "s", "gauge": map[string]any{"dataPoints": durations}}, map[string]any{"name": "zamap.request.tokens", "unit": "{token}", "sum": map[string]any{"aggregationTemporality": 1, "isMonotonic": true, "dataPoints": tokens}}}}}}}}}
	client := &http.Client{Timeout: time.Duration(e.cfg.TimeoutMS) * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for path, payload := range payloads {
		raw, _ := json.Marshal(payload)
		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(e.cfg.TimeoutMS)*time.Millisecond)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(e.cfg.Endpoint, "/")+path, bytes.NewReader(raw))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
			resp, er := client.Do(req)
			err = er
			if er == nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
				resp.Body.Close()
				if resp.StatusCode < 200 || resp.StatusCode >= 300 {
					err = errors.New("otlp_upstream_status")
				}
			}
		}
		cancel()
		if err != nil {
			e.Failures.Add(1)
		}
	}
}
