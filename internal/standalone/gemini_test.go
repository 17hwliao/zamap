package standalone

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agentmesh/internal/catalog"
)

func TestGeminiGatewayUnaryStreamCountTokensAndUpstreamTranslation(t *testing.T) {
	ctx := context.Background()

	// 1. Mock OpenAI-compatible upstream (tests Gemini client -> OpenAI upstream).
	openaiMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			writeJSON(w, http.StatusOK, map[string]any{"data": []map[string]string{{"id": "gpt-test"}}})
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		chunks := []string{
			`{"id":"c1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"step 1","content":"Hello "}}]}`,
			`{"id":"c1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"Gemini!"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`,
		}
		for _, c := range chunks {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", c)
			if flusher != nil {
				flusher.Flush()
			}
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer openaiMock.Close()

	// 2. Mock Gemini native upstream (tests OpenAI client -> Gemini upstream AND Gemini -> Gemini).
	geminiMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/models") {
			writeJSON(w, http.StatusOK, map[string]any{"models": []map[string]string{{"name": "models/gemini-2.5-flash"}}})
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", `{"candidates":[{"content":{"role":"model","parts":[{"text":"From native Gemini"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":7,"candidatesTokenCount":3}}`)
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer geminiMock.Close()

	app, err := New(ctx, Config{
		DataDir:   t.TempDir(),
		DataAddr:  "127.0.0.1:0",
		AdminAddr: "127.0.0.1:0",
		Stdout:    io.Discard,
		Stderr:    io.Discard,
	})
	if err != nil {
		t.Fatalf("New standalone failed: %v", err)
	}
	defer app.Close(ctx)
	localKey := app.localKey
	if err := app.Start(); err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	enabled := true
	tools := true
	oaiProv, err := app.manager.CreateProvider(ctx, ProviderInput{
		Slug:     "oai",
		Name:     "OpenAI Mock",
		BaseURL:  openaiMock.URL + "/v1",
		Kind:     catalog.ProviderOpenAICompatible,
		AuthType: catalog.AuthBearer,
		APIKey:   "sk-test-oai",
		Enabled:  &enabled,
	})
	if err != nil {
		t.Fatalf("CreateProvider oai failed: %v", err)
	}
	if _, err := app.manager.CreateModel(ctx, oaiProv.ID, ModelInput{
		UpstreamID: "gpt-test",
		Enabled:    &enabled,
		Tools:      &tools,
	}); err != nil {
		t.Fatalf("CreateModel oai failed: %v", err)
	}

	gemProv, err := app.manager.CreateProvider(ctx, ProviderInput{
		Slug:     "google",
		Name:     "Gemini Mock",
		BaseURL:  geminiMock.URL,
		Kind:     catalog.ProviderGemini,
		AuthType: catalog.AuthBearer,
		APIKey:   "gk-test-gemini",
		Enabled:  &enabled,
	})
	if err != nil {
		t.Fatalf("CreateProvider google failed: %v", err)
	}
	if _, err := app.manager.CreateModel(ctx, gemProv.ID, ModelInput{
		UpstreamID: "gemini-2.5-flash",
		Enabled:    &enabled,
		Tools:      &tools,
	}); err != nil {
		t.Fatalf("CreateModel google failed: %v", err)
	}

	client := &http.Client{}

	// Test GET /v1beta/models with x-goog-api-key
	req, _ := http.NewRequest(http.MethodGet, app.DataURL()+"/v1beta/models", nil)
	req.Header.Set("x-goog-api-key", localKey)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET /v1beta/models failed: %v", err)
	}
	var modelsResp struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&modelsResp)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(modelsResp.Models) < 2 {
		t.Fatalf("unexpected /v1beta/models response: status=%d models=%+v", resp.StatusCode, modelsResp.Models)
	}

	// Test POST :countTokens with ?key=
	countBody := `{"contents":[{"role":"user","parts":[{"text":"hello world"}]}]}`
	resp, err = client.Post(app.DataURL()+"/v1beta/models/oai/gpt-test:countTokens?key="+localKey, "application/json", strings.NewReader(countBody))
	if err != nil {
		t.Fatalf("countTokens failed: %v", err)
	}
	var countResp struct {
		TotalTokens int `json:"totalTokens"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&countResp)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || countResp.TotalTokens <= 0 {
		t.Fatalf("unexpected countTokens: status=%d resp=%+v", resp.StatusCode, countResp)
	}

	// Test POST :generateContent (Gemini -> OpenAI upstream)
	genBody := `{"systemInstruction":{"parts":[{"text":"You are concise."}]},"contents":[{"role":"user","parts":[{"text":"Say hi"}]}]}`
	req, _ = http.NewRequest(http.MethodPost, app.DataURL()+"/v1beta/models/oai/gpt-test:generateContent", strings.NewReader(genBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", localKey)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("generateContent failed: %v", err)
	}
	var unaryResp geminiGenerateResponse
	_ = json.NewDecoder(resp.Body).Decode(&unaryResp)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(unaryResp.Candidates) != 1 {
		t.Fatalf("unexpected generateContent: status=%d resp=%+v", resp.StatusCode, unaryResp)
	}
	var sawThought, sawText bool
	for _, p := range unaryResp.Candidates[0].Content.Parts {
		if p.Thought && p.Text == "step 1" {
			sawThought = true
		}
		if !p.Thought && p.Text == "Hello Gemini!" {
			sawText = true
		}
	}
	if !sawThought || !sawText {
		t.Fatalf("expected thought + text parts, got %+v", unaryResp.Candidates[0].Content.Parts)
	}

	// Test POST :streamGenerateContent?alt=sse (Gemini -> OpenAI upstream)
	req, _ = http.NewRequest(http.MethodPost, app.DataURL()+"/v1beta/models/oai/gpt-test:streamGenerateContent?alt=sse", strings.NewReader(genBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", localKey)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("streamGenerateContent failed: %v", err)
	}
	streamRaw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(streamRaw), "Hello ") || !strings.Contains(string(streamRaw), "Gemini!") {
		t.Fatalf("unexpected streamGenerateContent: status=%d body=%s", resp.StatusCode, string(streamRaw))
	}

	// Test OpenAI Chat -> Gemini native upstream (cross-protocol translation!)
	oaiChatBody := `{"model":"google/gemini-2.5-flash","messages":[{"role":"user","content":"ping"}]}`
	req, _ = http.NewRequest(http.MethodPost, app.DataURL()+"/v1/chat/completions", bytes.NewBufferString(oaiChatBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+localKey)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("OpenAI -> Gemini failed: %v", err)
	}
	chatRaw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(chatRaw), "From native Gemini") {
		t.Fatalf("unexpected OpenAI->Gemini response: status=%d body=%s", resp.StatusCode, string(chatRaw))
	}
}
