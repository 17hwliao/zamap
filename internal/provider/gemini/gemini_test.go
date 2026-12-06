package gemini

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agentmesh/internal/provider"
)

func TestGeminiUpstreamAdapterStreamToolsAndThought(t *testing.T) {
	var seenAPIKey string
	var seenBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAPIKey = r.Header.Get("x-goog-api-key")
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/models") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[{"name":"models/gemini-2.5-pro"}]}`))
			return
		}
		if !strings.Contains(r.URL.Path, ":streamGenerateContent") {
			http.NotFound(w, r)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&seenBody)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		frames := []string{
			`{"candidates":[{"content":{"role":"model","parts":[{"text":"thinking...","thought":true}]}}]}`,
			`{"candidates":[{"content":{"role":"model","parts":[{"text":"Hello "}]}}]}`,
			`{"candidates":[{"content":{"role":"model","parts":[{"text":"world!"},{"functionCall":{"id":"fc_1","name":"get_weather","args":{"city":"Shanghai"}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":8,"cachedContentTokenCount":4}}`,
		}
		for _, f := range frames {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", f)
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer srv.Close()

	adapter, err := New(Config{
		BaseURL:    srv.URL,
		APIKey:     "test-gemini-key",
		Models:     map[string]string{"m0": "gemini-2.5-pro"},
		ToolModels: []string{"m0"},
	}, srv.Client())
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	if err := adapter.Health(context.Background()); err != nil {
		t.Fatalf("Health failed: %v", err)
	}
	if seenAPIKey != "test-gemini-key" {
		t.Fatalf("expected x-goog-api-key, got %q", seenAPIKey)
	}

	var gotText, gotThought, gotFinish string
	var gotTools []provider.ToolCallDelta
	var gotUsage *provider.Usage
	err = adapter.Stream(context.Background(), provider.ChatRequest{
		Model: "m0",
		Messages: []provider.Message{
			{Role: "system", Content: "Be helpful"},
			{Role: "user", Content: "Weather in Shanghai?"},
		},
		Tools: []provider.ToolDefinition{{
			Type: "function",
			Function: provider.ToolFunction{
				Name:       "get_weather",
				Parameters: json.RawMessage(`{"type":"object","properties":{"city":{"type":"string"}}}`),
			},
		}},
		ReasoningEffort: "high",
	}, func(c provider.Chunk) error {
		gotText += c.Delta
		gotThought += c.ReasoningDelta
		gotTools = append(gotTools, c.ToolCalls...)
		if c.FinishReason != "" {
			gotFinish = c.FinishReason
		}
		if c.Usage != nil {
			u := *c.Usage
			gotUsage = &u
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Stream failed: %v", err)
	}
	if gotThought != "thinking..." {
		t.Fatalf("expected thought 'thinking...', got %q", gotThought)
	}
	if gotText != "Hello world!" {
		t.Fatalf("expected text 'Hello world!', got %q", gotText)
	}
	if len(gotTools) != 1 || gotTools[0].Function.Name != "get_weather" {
		t.Fatalf("expected tool call get_weather, got %+v", gotTools)
	}
	if gotFinish != "tool_calls" {
		t.Fatalf("expected finish reason tool_calls, got %q", gotFinish)
	}
	if gotUsage == nil || gotUsage.InputTokens != 12 || gotUsage.OutputTokens != 8 || gotUsage.CachedInputTokens != 4 {
		t.Fatalf("unexpected usage: %+v", gotUsage)
	}
	if _, hasSys := seenBody["systemInstruction"]; !hasSys {
		t.Fatalf("expected systemInstruction in upstream Gemini request")
	}
}
