// Package searchmcp implements configurable search providers and bounded fetch.
package searchmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type Source struct {
	Kind     string   `json:"kind"`
	Endpoint string   `json:"endpoint,omitempty"`
	Keys     []string `json:"keys,omitempty"`
	Strategy string   `json:"strategy,omitempty"`
}
type Result struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Content string `json:"content"`
}
type Engine struct {
	Sources  []Source
	Client   *http.Client
	mu       sync.Mutex
	next     map[int]int
	cooldown map[string]time.Time
}

var endpoints = map[string]string{"tavily": "https://api.tavily.com/search", "brave": "https://api.search.brave.com/res/v1/web/search", "exa": "https://api.exa.ai/search", "firecrawl": "https://api.firecrawl.dev/v1/search", "jina": "https://s.jina.ai/"}

func Validate(s []Source) error {
	for _, v := range s {
		if _, ok := endpoints[v.Kind]; !ok && v.Kind != "searxng" && v.Kind != "custom" {
			return errors.New("search_source_invalid")
		}
		if v.Strategy != "" && v.Strategy != "rotate" && v.Strategy != "order" {
			return errors.New("search_strategy_invalid")
		}
		endpoint := v.Endpoint
		if endpoint == "" {
			endpoint = endpoints[v.Kind]
		}
		u, e := url.Parse(endpoint)
		if e != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
			return errors.New("search_endpoint_invalid")
		}
	}
	return nil
}
func (e *Engine) Search(ctx context.Context, query string) ([]Result, error) {
	if strings.TrimSpace(query) == "" || len(query) > 8192 {
		return nil, errors.New("search_query_invalid")
	}
	if err := Validate(e.Sources); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for i, s := range e.Sources {
		keys := s.Keys
		if len(keys) == 0 {
			keys = []string{""}
		}
		e.mu.Lock()
		if e.next == nil {
			e.next = map[int]int{}
			e.cooldown = map[string]time.Time{}
		}
		start := 0
		if s.Strategy == "rotate" {
			start = e.next[i] % len(keys)
			e.next[i]++
		}
		e.mu.Unlock()
		for offset := range keys {
			idx := (start + offset) % len(keys)
			key := keys[idx]
			ck := s.Kind + "\x00" + s.Endpoint + "\x00" + key
			e.mu.Lock()
			until := e.cooldown[ck]
			e.mu.Unlock()
			if time.Now().Before(until) {
				continue
			}
			r, status, err := e.search(ctx, s, key, query)
			if err == nil {
				return r, nil
			}
			if status == 401 || status == 403 || status == 429 || status >= 500 || status == 0 {
				e.mu.Lock()
				e.cooldown[ck] = time.Now().Add(time.Minute)
				e.mu.Unlock()
			}
		}
	}
	return nil, errors.New("search_sources_unavailable")
}
func (e *Engine) search(ctx context.Context, s Source, key, query string) ([]Result, int, error) {
	endpoint := s.Endpoint
	if endpoint == "" {
		endpoint = endpoints[s.Kind]
	}
	method := http.MethodPost
	payload := map[string]any{"query": query}
	switch s.Kind {
	case "tavily":
		payload["api_key"] = key
	case "exa":
		payload["type"] = "auto"
	case "brave", "jina", "searxng":
		method = http.MethodGet
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, 0, err
	}
	if method == http.MethodGet {
		q := u.Query()
		q.Set("q", query)
		if s.Kind == "searxng" {
			q.Set("format", "json")
		}
		u.RawQuery = q.Encode()
	}
	b, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(b))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if key != "" {
		switch s.Kind {
		case "brave":
			req.Header.Set("X-Subscription-Token", key)
		case "exa":
			req.Header.Set("x-api-key", key)
		case "tavily":
		default:
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}
	client := e.Client
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, resp.StatusCode, errors.New("search_upstream_status")
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		return nil, resp.StatusCode, errors.New("search_body_invalid")
	}
	var doc struct {
		Results []map[string]any `json:"results"`
		Data    []map[string]any `json:"data"`
		Web     struct {
			Results []map[string]any `json:"results"`
		} `json:"web"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return nil, 200, errors.New("search_response_invalid")
	}
	rows := doc.Results
	if s.Kind == "brave" {
		rows = doc.Web.Results
	}
	if s.Kind == "jina" || s.Kind == "firecrawl" {
		rows = doc.Data
	}
	out := []Result{}
	for _, r := range rows {
		str := func(k string) string { v, _ := r[k].(string); return v }
		content := str("content")
		if content == "" {
			content = str("description")
		}
		if content == "" {
			content = str("text")
		}
		out = append(out, Result{str("title"), str("url"), content})
	}
	return out, 200, nil
}
