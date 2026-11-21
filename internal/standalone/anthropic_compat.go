package standalone

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strings"
)

const anthropicCompatBodyLimit = 8 << 20

// anthropicCompat keeps Claude Code usable against the shared gateway handler.
// The handler is deliberately strict: it rejects unknown fields, enabled
// thinking and max_tokens above 4096. Claude Code adds optional fields over
// time, so this wrapper drops what the gateway cannot represent and records the
// decision in response headers instead of failing the whole request.
func (a *App) anthropicCompat(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Body == nil {
			next.ServeHTTP(w, r)
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, anthropicCompatBodyLimit+1))
		_ = r.Body.Close()
		if err != nil || len(raw) > anthropicCompatBodyLimit {
			writeError(w, http.StatusBadRequest, "request_too_large")
			return
		}
		var document map[string]json.RawMessage
		if err := json.Unmarshal(raw, &document); err != nil {
			r.Body = io.NopCloser(bytes.NewReader(raw))
			r.ContentLength = int64(len(raw))
			next.ServeHTTP(w, r)
			return
		}
		allowed := map[string]bool{
			"model": true, "messages": true, "system": true, "max_tokens": true,
			"stream": true, "temperature": true, "top_p": true, "stop_sequences": true,
			"tools": true, "tool_choice": true, "metadata": true,
		}
		dropped := make([]string, 0)
		for key := range document {
			if !allowed[key] {
				delete(document, key)
				if key != "thinking" && key != "output_config" {
					dropped = append(dropped, key)
				}
			}
		}
		if thinking, ok := document["thinking"]; ok {
			var kind struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(thinking, &kind) != nil || kind.Type != "disabled" {
				delete(document, "thinking")
				w.Header().Set("X-AgentMesh-Unsupported-Options", "thinking")
			}
		}
		if rawTokens, ok := document["max_tokens"]; ok {
			var tokens int
			if json.Unmarshal(rawTokens, &tokens) != nil || tokens < 1 || tokens > 4096 {
				document["max_tokens"] = json.RawMessage("4096")
				w.Header().Set("X-AgentMesh-Max-Tokens-Clamped", "4096")
			}
		}
		if _, ok := document["output_config"]; ok {
			delete(document, "output_config")
			w.Header().Set("X-AgentMesh-Unsupported-Options", "output_config")
		}
		if tools, ok := document["tools"]; ok {
			if filtered, err := filterAnthropicTools(tools); err == nil {
				document["tools"] = filtered
			}
		}
		if len(dropped) > 0 {
			sort.Strings(dropped)
			w.Header().Set("X-AgentMesh-Dropped-Fields", strings.Join(dropped, ","))
		}
		body, err := json.Marshal(document)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_messages_request")
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.ContentLength = int64(len(body))
		r.Header.Set("Content-Type", "application/json")
		next.ServeHTTP(w, r)
	})
}

// filterAnthropicTools keeps the tool fields the shared converter understands.
// Anthropic adds optional tool metadata over time; dropping it is safer than
// failing the whole request.
func filterAnthropicTools(raw json.RawMessage) (json.RawMessage, error) {
	var tools []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &tools); err != nil {
		return nil, err
	}
	allowed := map[string]bool{"name": true, "description": true, "input_schema": true, "cache_control": true, "type": true}
	for _, tool := range tools {
		for key := range tool {
			if !allowed[key] {
				delete(tool, key)
			}
		}
	}
	return json.Marshal(tools)
}

func (a *App) handleCountTokens(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, anthropicCompatBodyLimit+1))
	if err != nil || len(raw) > anthropicCompatBodyLimit {
		writeError(w, http.StatusBadRequest, "request_too_large")
		return
	}
	tokens := len(raw) / 4
	if tokens < 1 {
		tokens = 1
	}
	writeJSON(w, http.StatusOK, map[string]any{"input_tokens": tokens})
}
