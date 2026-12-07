package standalone

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"agentmesh/internal/provider"
	"agentmesh/internal/router"
)

const routingTraceCapacity = 200

// RoutingTraceEntry records one routing decision in the in-memory ring buffer.
type RoutingTraceEntry struct {
	Timestamp      time.Time `json:"timestamp"`
	Agent          string    `json:"agent"`
	RequestedModel string    `json:"requested_model"`
	SelectedModel  string    `json:"selected_model"`
	Strategy       string    `json:"strategy"`
	MatchedRule    string    `json:"matched_rule,omitempty"`
	Intent         string    `json:"intent,omitempty"`
	AffinityHit    bool      `json:"affinity_hit"`
	FallbackCount  int       `json:"fallback_count"`
	LatencyMs      int64     `json:"latency_ms"`
	Status         string    `json:"status"`
}

type routingTraceRing struct {
	mu      sync.RWMutex
	entries [routingTraceCapacity]RoutingTraceEntry
	next    int
	count   int
}

func (r *routingTraceRing) Add(entry RoutingTraceEntry) {
	if r == nil {
		return
	}
	if entry.Timestamp.IsZero() {
		entry.Timestamp = time.Now().UTC()
	}
	r.mu.Lock()
	r.entries[r.next] = entry
	r.next = (r.next + 1) % routingTraceCapacity
	if r.count < routingTraceCapacity {
		r.count++
	}
	r.mu.Unlock()
}

func (r *routingTraceRing) List(limit int) []RoutingTraceEntry {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.count == 0 {
		return []RoutingTraceEntry{}
	}
	if limit <= 0 || limit > r.count {
		limit = r.count
	}
	out := make([]RoutingTraceEntry, 0, limit)
	for i := 0; i < limit; i++ {
		idx := (r.next - 1 - i + routingTraceCapacity) % routingTraceCapacity
		out = append(out, r.entries[idx])
	}
	return out
}

type latencyStat struct {
	totalMs int64
	samples int64
}

func (m *Manager) RecordRoutingTrace(entry RoutingTraceEntry) {
	if m == nil {
		return
	}
	m.traces.Add(entry)
}

func (m *Manager) RoutingTraces(limit int) []RoutingTraceEntry {
	if m == nil {
		return []RoutingTraceEntry{}
	}
	return m.traces.List(limit)
}

func (m *Manager) recordModelLatency(providerID, model string, latencyMs int64) {
	if m == nil || latencyMs <= 0 {
		return
	}
	key := providerID + "\x00" + model
	m.usageMu.Lock()
	if m.modelLatency == nil {
		m.modelLatency = map[string]latencyStat{}
	}
	stat := m.modelLatency[key]
	if stat.samples >= 50 {
		// Decay window so recent latency dominates.
		stat.totalMs = stat.totalMs / 2
		stat.samples = stat.samples / 2
	}
	stat.totalMs += latencyMs
	stat.samples++
	m.modelLatency[key] = stat
	m.usageMu.Unlock()
}

func (m *Manager) avgModelLatencyMs(providerID, model string) int64 {
	if m == nil {
		return 0
	}
	m.usageMu.Lock()
	defer m.usageMu.Unlock()
	if m.modelLatency == nil {
		return 0
	}
	stat := m.modelLatency[providerID+"\x00"+model]
	if stat.samples == 0 {
		return 0
	}
	return stat.totalMs / stat.samples
}

func (m *Manager) HasRoutingRules() bool {
	snap := m.Snapshot()
	if snap == nil {
		return false
	}
	for _, g := range snap.Groups {
		if len(g.Rules) > 0 || g.Strategy == router.ModeFit {
			return true
		}
	}
	return false
}

// classifyIntentWithModel calls the configured intent classifier model in the snapshot.
func classifyIntentWithModel(ctx context.Context, snap *Snapshot, intentModel string, intents []string, promptPreview string) string {
	if snap == nil || len(intents) == 0 || strings.TrimSpace(promptPreview) == "" {
		return ""
	}
	models := snap.routeModels(intentModel)
	if len(models) == 0 {
		return ""
	}
	target := models[0]
	if target.Provider.Adapter == nil {
		return ""
	}
	classifier := &router.IntentClassifier{
		Intents: intents,
		Timeout: 3 * time.Second,
		Classify: func(callCtx context.Context, prompt string) (string, error) {
			var sb strings.Builder
			err := target.Provider.Adapter.Stream(callCtx, provider.ChatRequest{
				Model: target.Catalog.PublicID,
				Messages: []provider.Message{
					{Role: "user", Content: prompt},
				},
				MaxTokens: 32,
			}, func(chunk provider.Chunk) error {
				sb.WriteString(chunk.Delta)
				return nil
			})
			if err != nil {
				return "", err
			}
			return sb.String(), nil
		},
	}
	intent, err := classifier.ClassifyIntent(ctx, promptPreview)
	if err != nil {
		return ""
	}
	return intent
}

func (a *App) withRouteContext(r *http.Request) *http.Request {
	if r == nil {
		return r
	}
	agentID := strings.TrimSpace(r.Header.Get("X-Zamap-Agent"))
	if agentID == "" {
		agentID = strings.TrimSpace(r.Header.Get("User-Agent"))
	}
	rc := router.RouteContext{AgentID: agentID}
	preview := ""
	if r.Method == http.MethodPost && r.Body != nil && a != nil && a.manager != nil && a.manager.HasRoutingRules() {
		raw, err := io.ReadAll(io.LimitReader(r.Body, middlewareBodyLimit+1))
		_ = r.Body.Close()
		r.Body = io.NopCloser(bytes.NewReader(raw))
		if err == nil && len(raw) > 0 && len(raw) <= middlewareBodyLimit {
			rc.EstimatedTokens = len(raw) / 4
			var doc map[string]any
			if json.Unmarshal(raw, &doc) == nil {
				if re, ok := doc["reasoning_effort"]; ok && re != nil && re != "" {
					rc.Reasoning = true
				}
				if th, ok := doc["thinking"]; ok && th != nil {
					rc.Reasoning = true
				}
				if msgs, ok := doc["messages"].([]any); ok {
					for i := len(msgs) - 1; i >= 0; i-- {
						m, ok := msgs[i].(map[string]any)
						if !ok {
							continue
						}
						if contentHasImage(m["content"]) {
							rc.HasImages = true
						}
						if preview == "" && strings.EqualFold(fmtString(m["role"]), "user") {
							preview = extractTextContent(m["content"])
						}
					}
				}
			}
		}
	}
	ctx := router.WithRouteContext(r.Context(), rc)
	if preview != "" {
		ctx = router.WithPromptPreview(ctx, preview)
	}
	return r.WithContext(ctx)
}

func fmtString(v any) string {
	s, _ := v.(string)
	return s
}

func contentHasImage(content any) bool {
	parts, ok := content.([]any)
	if !ok {
		return false
	}
	for _, p := range parts {
		m, ok := p.(map[string]any)
		if !ok {
			continue
		}
		t := strings.ToLower(fmtString(m["type"]))
		if t == "image_url" || t == "image" || t == "input_image" {
			return true
		}
	}
	return false
}

func extractTextContent(content any) string {
	switch v := content.(type) {
	case string:
		return strings.TrimSpace(v)
	case []any:
		var parts []string
		for _, item := range v {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if txt := strings.TrimSpace(fmtString(m["text"])); txt != "" {
				parts = append(parts, txt)
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
}

func (s *adminService) handleRoutingTrace(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	s.requireSessionOrWrite(w, r, func(w http.ResponseWriter, r *http.Request, _ adminSession) {
		limit := 50
		if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
			if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
				limit = parsed
			}
		}
		if limit > routingTraceCapacity {
			limit = routingTraceCapacity
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"traces": s.app.manager.RoutingTraces(limit),
		})
	}, false)
}
