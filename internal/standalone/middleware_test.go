package standalone_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agentmesh/internal/mockopenai"
)

type middlewareUpstream struct {
	server  *httptest.Server
	records []middlewareRecord
}

type middlewareRecord struct {
	Model       string   `json:"model"`
	Temperature *float64 `json:"temperature"`
	TopP        *float64 `json:"top_p"`
	Messages    []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"messages"`
	System json.RawMessage `json:"system"`
}

func newMiddlewareUpstream(t *testing.T) *middlewareUpstream {
	t.Helper()
	upstream := &middlewareUpstream{}
	upstream.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" && r.URL.Path != "/v1/chat/completions" {
			upstream.writeModels(w)
			return
		}
		var record middlewareRecord
		raw, _ := io.ReadAll(r.Body)
		if json.Unmarshal(raw, &record) != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		upstream.records = append(upstream.records, record)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {\"id\":\"chatcmpl\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"plugin-ok\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"id\":\"chatcmpl\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"finish_reason\":\"stop\"}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"id\":\"chatcmpl\",\"object\":\"chat.completion.chunk\",\"choices\":[],\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":1,\"total_tokens\":2}}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	t.Cleanup(upstream.server.Close)
	return upstream
}

func (u *middlewareUpstream) writeModels(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"object": "list",
		"data":   []map[string]any{{"id": "target-model", "object": "model"}},
	})
}

func (u *middlewareUpstream) request() middlewareRecord {
	if len(u.records) == 0 {
		return middlewareRecord{}
	}
	return u.records[len(u.records)-1]
}

func TestS35jMiddlewareChatMessagesResponsesAndPersistence(t *testing.T) {
	upstream := newMiddlewareUpstream(t)
	dir := t.TempDir()
	app := newApp(t, dir)
	defer app.Close(context.Background())
	adminServer := httptest.NewServer(app.AdminHandler())
	defer adminServer.Close()
	dataServer := httptest.NewServer(app.DataHandler())
	defer dataServer.Close()
	admin := newAdminClient(t, adminServer.URL, app.AdminToken())
	key := app.LocalKeyOnce()

	raw := admin.must(http.MethodPost, "/admin/providers", map[string]any{
		"slug": "plugin", "name": "Plugin Upstream", "base_url": upstream.server.URL, "auth_type": "none",
	}, http.StatusCreated)
	var provider map[string]any
	if json.Unmarshal(raw, &provider) != nil {
		t.Fatal("invalid provider response")
	}
	providerID, _ := provider["id"].(string)
	admin.must(http.MethodPost, "/admin/providers/"+providerID+"/discover", nil, http.StatusOK)
	rawModels := admin.must(http.MethodGet, "/admin/models", nil, http.StatusOK)
	var models struct {
		Data []map[string]any `json:"data"`
	}
	if json.Unmarshal(rawModels, &models) != nil {
		t.Fatal("invalid models response")
	}
	modelID := ""
	for _, model := range models.Data {
		if model["public_id"] == "plugin/target-model" {
			modelID, _ = model["id"].(string)
		}
	}
	if modelID == "" {
		t.Fatalf("plugin/target-model missing: %s", rawModels)
	}
	admin.must(http.MethodPatch, "/admin/models/"+modelID, map[string]any{"enabled": true}, http.StatusOK)

	admin.must(http.MethodPut, "/admin/middleware", map[string]any{
		"enabled": true,
		"model_mappings": map[string]string{
			"old-model": "plugin/target-model",
			"grouped":   "plugin/target-model",
		},
		"system_prompt": "always answer briefly",
	}, http.StatusOK)

	status, body := chatRequest(t, dataServer.URL, key, "old-model")
	if status != http.StatusOK || !strings.Contains(body, "plugin-ok") {
		t.Fatalf("mapped chat status=%d body=%s", status, body)
	}
	record := upstream.request()
	if record.Model != "target-model" {
		t.Fatalf("upstream model=%q", record.Model)
	}
	if len(record.Messages) == 0 || record.Messages[0].Role != "system" {
		t.Fatalf("system prompt missing: %s", record.Messages)
	}
	if content := record.Messages[0].Content; !bytes.Contains(content, []byte("always answer briefly")) {
		t.Fatalf("system prompt content=%s", content)
	}

	anthropic := `{"model":"old-model","max_tokens":4096,"messages":[{"role":"user","content":"hello"}]}`
	request, _ := http.NewRequest(http.MethodPost, dataServer.URL+"/v1/messages", strings.NewReader(anthropic))
	request.Header.Set("Authorization", "Bearer "+key)
	request.Header.Set("anthropic-version", "2023-06-01")
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	rawAnthropic, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("anthropic status=%d body=%s", response.StatusCode, rawAnthropic)
	}
	record = upstream.request()
	if record.Model != "target-model" || len(record.Messages) == 0 ||
		record.Messages[0].Role != "system" ||
		!bytes.Contains(record.Messages[0].Content, []byte("always answer briefly")) {
		t.Fatalf("anthropic rewrite failed: %s", rawAnthropic)
	}

	responses := `{"model":"old-model","input":"hello"}`
	request, _ = http.NewRequest(http.MethodPost, dataServer.URL+"/v1/responses", strings.NewReader(responses))
	request.Header.Set("Authorization", "Bearer "+key)
	request.Header.Set("Content-Type", "application/json")
	response, err = http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	rawResponses, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("responses status=%d body=%s", response.StatusCode, rawResponses)
	}
	record = upstream.request()
	if record.Model != "target-model" || len(record.Messages) < 2 || record.Messages[0].Role != "system" {
		t.Fatalf("responses rewrite failed: %s", rawResponses)
	}

	admin.must(http.MethodPut, "/admin/middleware", map[string]any{
		"enabled": true, "model_mappings": map[string]string{"bad": "missing/model"}, "system_prompt": "",
	}, http.StatusUnprocessableEntity)

	dataServer.Close()
	adminServer.Close()
	if err := app.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	restarted := newApp(t, dir)
	defer restarted.Close(context.Background())
	adminRestartServer := httptest.NewServer(restarted.AdminHandler())
	defer adminRestartServer.Close()
	adminRestart := newAdminClient(t, adminRestartServer.URL, app.AdminToken())
	persisted := adminRestart.must(http.MethodGet, "/admin/middleware", nil, http.StatusOK)
	if !bytes.Contains(persisted, []byte(`"enabled":true`)) ||
		!bytes.Contains(persisted, []byte("always answer briefly")) {
		t.Fatalf("middleware settings did not persist: %s", persisted)
	}
}

func TestS35jMiddlewareDisabledPassThrough(t *testing.T) {
	upstream := mockopenai.New()
	defer upstream.Close()
	app := newApp(t, t.TempDir())
	defer app.Close(context.Background())
	adminServer := httptest.NewServer(app.AdminHandler())
	defer adminServer.Close()
	dataServer := httptest.NewServer(app.DataHandler())
	defer dataServer.Close()
	admin := newAdminClient(t, adminServer.URL, app.AdminToken())
	key := app.LocalKeyOnce()
	setupProvider(t, admin, upstream, "pass")
	admin.must(http.MethodPut, "/admin/middleware", map[string]any{
		"enabled": false,
		"model_mappings": map[string]string{
			"old-model": "pass/mock-small",
		},
		"system_prompt": "not applied",
	}, http.StatusOK)
	status, body := chatRequest(t, dataServer.URL, key, "pass/mock-small")
	if status != http.StatusOK || !strings.Contains(body, "hello from mock") {
		t.Fatalf("disabled middleware status=%d body=%s", status, body)
	}
}

type middlewareUpstreamWithContent struct {
	*middlewareUpstream
	Content   string
	Reasoning string
}

func newMiddlewareUpstreamWithContent(t *testing.T, content, reasoning string) *middlewareUpstreamWithContent {
	t.Helper()
	wrapper := &middlewareUpstreamWithContent{Content: content, Reasoning: reasoning}
	wrapper.middlewareUpstream = &middlewareUpstream{}
	wrapper.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" && r.URL.Path != "/v1/chat/completions" {
			wrapper.writeModels(w)
			return
		}
		var record middlewareRecord
		raw, _ := io.ReadAll(r.Body)
		if json.Unmarshal(raw, &record) != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		wrapper.records = append(wrapper.records, record)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if reasoning != "" {
			_, _ = w.Write([]byte("data: " + mustMiddlewareJSON(map[string]any{
				"id": "chatcmpl-reason", "object": "chat.completion.chunk",
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"reasoning_content": reasoning}}},
			}) + "\n\n"))
		}
		_, _ = w.Write([]byte("data: " + mustMiddlewareJSON(map[string]any{
			"id": "chatcmpl-content", "object": "chat.completion.chunk",
			"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": content}}},
		}) + "\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	t.Cleanup(wrapper.server.Close)
	return wrapper
}

func mustMiddlewareJSON(value any) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}

func TestMiddlewareParamOverridesAndWordGuard(t *testing.T) {
	upstream := newMiddlewareUpstreamWithContent(t, "the secret launch code is hidden", "")
	app := newApp(t, t.TempDir())
	defer app.Close(context.Background())
	adminServer := httptest.NewServer(app.AdminHandler())
	defer adminServer.Close()
	dataServer := httptest.NewServer(app.DataHandler())
	defer dataServer.Close()
	admin := newAdminClient(t, adminServer.URL, app.AdminToken())
	key := app.LocalKeyOnce()

	raw := admin.must(http.MethodPost, "/admin/providers", map[string]any{
		"slug": "ext", "name": "Ext Upstream", "base_url": upstream.server.URL, "auth_type": "none",
	}, http.StatusCreated)
	var provider map[string]any
	_ = json.Unmarshal(raw, &provider)
	providerID, _ := provider["id"].(string)
	admin.must(http.MethodPost, "/admin/providers/"+providerID+"/discover", nil, http.StatusOK)
	rawModels := admin.must(http.MethodGet, "/admin/models", nil, http.StatusOK)
	var models struct {
		Data []map[string]any `json:"data"`
	}
	_ = json.Unmarshal(rawModels, &models)
	modelID := ""
	for _, model := range models.Data {
		if model["public_id"] == "ext/target-model" {
			modelID, _ = model["id"].(string)
		}
	}
	admin.must(http.MethodPatch, "/admin/models/"+modelID, map[string]any{"enabled": true}, http.StatusOK)

	// param override: set temperature, delete top_p
	admin.must(http.MethodPut, "/admin/middleware", map[string]any{
		"enabled": true,
		"param_overrides": []map[string]any{
			{"match_model": "ext/target-model", "action": "set", "path": "temperature", "value": 0.2},
			{"match_model": "ext/target-model", "action": "delete", "path": "top_p"},
		},
	}, http.StatusOK)
	body := `{"model":"ext/target-model","stream":true,"top_p":0.9,"messages":[{"role":"user","content":"hi"}]}`
	request, _ := http.NewRequest(http.MethodPost, dataServer.URL+"/v1/chat/completions", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+key)
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	rawBody, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("param override status=%d body=%s", response.StatusCode, rawBody)
	}
	record := upstream.request()
	if record.Temperature == nil || *record.Temperature != 0.2 {
		t.Fatalf("temperature override not applied: %+v", record)
	}
	if record.TopP != nil {
		t.Fatalf("top_p should have been deleted: %+v", record)
	}

	// word guard block: request containing a forbidden word is rejected
	admin.must(http.MethodPut, "/admin/middleware", map[string]any{
		"enabled":    true,
		"word_guard": map[string]any{"enabled": true, "action": "block", "words": []string{"forbidden-word"}},
	}, http.StatusOK)
	status, respBody := chatRequestWithBody(t, dataServer.URL, key, `{"model":"ext/target-model","stream":true,"messages":[{"role":"user","content":"please mention forbidden-word here"}]}`)
	if status != http.StatusUnprocessableEntity || !strings.Contains(respBody, "middleware_word_guard_blocked") {
		t.Fatalf("word guard block status=%d body=%s", status, respBody)
	}

	// word guard mask: response text is masked
	admin.must(http.MethodPut, "/admin/middleware", map[string]any{
		"enabled":    true,
		"word_guard": map[string]any{"enabled": true, "action": "mask", "words": []string{"secret"}, "replacement": "***"},
	}, http.StatusOK)
	status, respBody = chatRequestWithBody(t, dataServer.URL, key, `{"model":"ext/target-model","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	if status != http.StatusOK || !strings.Contains(respBody, "*** launch code") {
		t.Fatalf("word guard mask status=%d body=%s", status, respBody)
	}
}

func TestMiddlewareThinkTags(t *testing.T) {
	upstream := newMiddlewareUpstreamWithContent(t, "<think>internal plan</think>the answer", "")
	app := newApp(t, t.TempDir())
	defer app.Close(context.Background())
	adminServer := httptest.NewServer(app.AdminHandler())
	defer adminServer.Close()
	dataServer := httptest.NewServer(app.DataHandler())
	defer dataServer.Close()
	admin := newAdminClient(t, adminServer.URL, app.AdminToken())
	key := app.LocalKeyOnce()
	raw := admin.must(http.MethodPost, "/admin/providers", map[string]any{
		"slug": "think", "name": "Think Upstream", "base_url": upstream.server.URL, "auth_type": "none",
	}, http.StatusCreated)
	var provider map[string]any
	_ = json.Unmarshal(raw, &provider)
	providerID, _ := provider["id"].(string)
	admin.must(http.MethodPost, "/admin/providers/"+providerID+"/discover", nil, http.StatusOK)
	rawModels := admin.must(http.MethodGet, "/admin/models", nil, http.StatusOK)
	var models struct {
		Data []map[string]any `json:"data"`
	}
	_ = json.Unmarshal(rawModels, &models)
	modelID := ""
	for _, model := range models.Data {
		if model["public_id"] == "think/target-model" {
			modelID, _ = model["id"].(string)
		}
	}
	admin.must(http.MethodPatch, "/admin/models/"+modelID, map[string]any{"enabled": true}, http.StatusOK)

	admin.must(http.MethodPut, "/admin/middleware", map[string]any{
		"enabled":    true,
		"think_tags": map[string]any{"enabled": true, "mode": "extract"},
	}, http.StatusOK)
	status, body := chatRequestWithBody(t, dataServer.URL, key, `{"model":"think/target-model","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	if status != http.StatusOK {
		t.Fatalf("think extract status=%d body=%s", status, body)
	}
	if !strings.Contains(body, `"reasoning_content":"internal plan"`) || strings.Contains(body, "<think>") {
		t.Fatalf("think extract failed: %s", body)
	}
}

func chatRequestWithBody(t *testing.T, url, key, body string) (int, string) {
	t.Helper()
	request, _ := http.NewRequest(http.MethodPost, url+"/v1/chat/completions", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+key)
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(raw)
}
