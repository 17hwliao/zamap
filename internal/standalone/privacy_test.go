package standalone_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type privacyUpstream struct {
	server *httptest.Server
	mu     sync.Mutex
	bodies []string
}

func newPrivacyUpstream(t *testing.T) *privacyUpstream {
	t.Helper()
	upstream := &privacyUpstream{}
	upstream.server = httptest.NewServer(http.HandlerFunc(upstream.handle))
	t.Cleanup(upstream.server.Close)
	return upstream
}

func (u *privacyUpstream) URL() string { return u.server.URL }

func (u *privacyUpstream) requests() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]string(nil), u.bodies...)
}

func (u *privacyUpstream) handle(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/models":
		writePrivacyJSON(w, map[string]any{
			"object": "list",
			"data":   []map[string]any{{"id": "echo-model", "object": "model"}},
		})
	case "/chat/completions":
		raw, _ := io.ReadAll(r.Body)
		u.mu.Lock()
		u.bodies = append(u.bodies, string(raw))
		u.mu.Unlock()
		var input struct {
			Model    string `json:"model"`
			Stream   bool   `json:"stream"`
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(raw, &input); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		content := ""
		for index := len(input.Messages) - 1; index >= 0; index-- {
			if input.Messages[index].Role == "user" {
				content = privacyMessageText(input.Messages[index].Content)
				break
			}
		}
		if input.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			chunks := []string{content}
			if marker := strings.Index(content, "{{AGM_PRIV_"); marker >= 0 {
				split := marker + 12
				if split < len(content) {
					chunks = []string{content[:split], content[split:]}
				}
			}
			for _, chunk := range chunks {
				writePrivacySSE(w, map[string]any{
					"id": "chatcmpl-privacy", "object": "chat.completion.chunk",
					"choices": []any{map[string]any{
						"index": 0, "delta": map[string]any{"content": chunk},
					}},
				})
			}
			writePrivacySSE(w, map[string]any{
				"id": "chatcmpl-privacy", "object": "chat.completion.chunk",
				"choices": []any{map[string]any{
					"index": 0, "delta": map[string]any{}, "finish_reason": "stop",
				}},
			})
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			return
		}
		writePrivacyJSON(w, map[string]any{
			"id": "chatcmpl-privacy", "object": "chat.completion",
			"model": input.Model,
			"choices": []any{map[string]any{
				"index": 0, "message": map[string]any{"role": "assistant", "content": content},
				"finish_reason": "stop",
			}},
		})
	default:
		http.NotFound(w, r)
	}
}

func privacyMessageText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var out strings.Builder
	for _, part := range parts {
		if part.Type == "text" {
			out.WriteString(part.Text)
		}
	}
	return out.String()
}

func writePrivacySSE(w http.ResponseWriter, payload any) {
	raw, _ := json.Marshal(payload)
	_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}

func writePrivacyJSON(w http.ResponseWriter, payload any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(payload)
}

func TestS35gPrivacyMasksRequestRestoresStreamAndPersists(t *testing.T) {
	dir := t.TempDir()
	upstream := newPrivacyUpstream(t)
	app := newApp(t, dir)
	defer app.Close(context.Background())
	adminToken := app.AdminToken()
	localKey := app.LocalKeyOnce()
	dataServer := httptest.NewServer(app.DataHandler())
	adminServer := httptest.NewServer(app.AdminHandler())
	defer dataServer.Close()
	defer adminServer.Close()
	admin := newAdminClient(t, adminServer.URL, adminToken)

	rawProvider := admin.must(http.MethodPost, "/admin/providers", map[string]any{
		"slug": "privacy", "name": "Privacy Echo", "base_url": upstream.URL(), "auth_type": "none",
	}, http.StatusCreated)
	var provider map[string]any
	_ = json.Unmarshal(rawProvider, &provider)
	providerID, _ := provider["id"].(string)
	admin.must(http.MethodPost, "/admin/providers/"+providerID+"/discover", nil, http.StatusOK)
	rawModels := admin.must(http.MethodGet, "/admin/models", nil, http.StatusOK)
	var models struct {
		Data []map[string]any `json:"data"`
	}
	_ = json.Unmarshal(rawModels, &models)
	modelID := ""
	for _, model := range models.Data {
		if model["public_id"] == "privacy/echo-model" {
			modelID, _ = model["id"].(string)
		}
	}
	if modelID == "" {
		t.Fatalf("privacy/echo-model missing: %s", rawModels)
	}
	admin.must(http.MethodPatch, "/admin/models/"+modelID, map[string]any{"enabled": true}, http.StatusOK)

	admin.must(http.MethodPut, "/admin/privacy", map[string]any{
		"enabled":      true,
		"action":       "mask",
		"categories":   []string{"email", "phone"},
		"custom_words": []string{},
	}, http.StatusOK)

	sensitive := "email alice@example.com and phone 13800138000"
	status, body := privacyChat(t, dataServer.URL, localKey, "privacy/echo-model", sensitive, true)
	if status != http.StatusOK || !strings.Contains(body, "[DONE]") {
		t.Fatalf("stream status=%d body=%s", status, body)
	}
	if strings.Contains(body, "AGM_PRIV_") {
		t.Fatalf("placeholder leaked to client: %s", body)
	}
	if !strings.Contains(body, "alice@example.com") || !strings.Contains(body, "13800138000") {
		t.Fatalf("stream did not restore original values: %s", body)
	}
	catalogBytes, err := os.ReadFile(filepath.Join(dir, "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(catalogBytes, []byte("alice@example.com")) || bytes.Contains(catalogBytes, []byte("13800138000")) {
		t.Fatal("plaintext sensitive value was persisted in catalog.db")
	}
	requests := upstream.requests()
	if len(requests) != 1 {
		t.Fatalf("upstream chat requests = %d, want 1", len(requests))
	}
	upstreamChat := requests[len(requests)-1]
	if strings.Contains(upstreamChat, sensitive) || !strings.Contains(upstreamChat, "AGM_PRIV_") {
		t.Fatalf("upstream request was not masked: %s", upstreamChat)
	}

	status, body = privacyChat(t, dataServer.URL, localKey, "privacy/echo-model", sensitive, false)
	if status != http.StatusOK || strings.Contains(body, "AGM_PRIV_") {
		t.Fatalf("non-stream status=%d body=%s", status, body)
	}
	var completion struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal([]byte(body), &completion); err != nil || completion.Choices[0].Message.Content != sensitive {
		t.Fatalf("non-stream restore failed: %v %s", err, body)
	}

	privacyState := admin.must(http.MethodGet, "/admin/privacy", nil, http.StatusOK)
	if !bytes.Contains(privacyState, []byte(`"category":"`)) && !bytes.Contains(privacyState, []byte(`"email"`)) {
		t.Fatalf("privacy events missing categories: %s", privacyState)
	}
	preview := admin.must(http.MethodPost, "/admin/privacy/test", map[string]any{
		"text": "card 4111 1111 1111 1111 email alice@example.com",
	}, http.StatusOK)
	if !bytes.Contains(preview, []byte("[REDACTED]")) || !bytes.Contains(preview, []byte(`"categories":["email"]`)) {
		t.Fatalf("privacy preview missing redaction: %s", preview)
	}

	beforeBlock := len(upstream.requests())
	admin.must(http.MethodPut, "/admin/privacy", map[string]any{
		"enabled":    true,
		"action":     "block",
		"categories": []string{"email"},
	}, http.StatusOK)
	status, body = privacyChat(t, dataServer.URL, localKey, "privacy/echo-model", sensitive, true)
	if status != http.StatusUnprocessableEntity || !strings.Contains(body, "privacy_blocked") {
		t.Fatalf("block status=%d body=%s", status, body)
	}
	if len(upstream.requests()) != beforeBlock {
		t.Fatal("blocked request reached upstream")
	}

	dataServer.Close()
	adminServer.Close()
	if err := app.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	restarted := newApp(t, dir)
	defer restarted.Close(context.Background())
	admin2Server := httptest.NewServer(restarted.AdminHandler())
	defer admin2Server.Close()
	admin2 := newAdminClient(t, admin2Server.URL, adminToken)
	persisted := admin2.must(http.MethodGet, "/admin/privacy", nil, http.StatusOK)
	if !bytes.Contains(persisted, []byte(`"enabled":true`)) || !bytes.Contains(persisted, []byte(`"action":"block"`)) {
		t.Fatalf("privacy settings did not persist: %s", persisted)
	}
}

func privacyChat(t *testing.T, url, key, model, content string, stream bool) (int, string) {
	t.Helper()
	payload, _ := json.Marshal(map[string]any{
		"model": model, "stream": stream,
		"messages": []map[string]string{{"role": "user", "content": content}},
	})
	request, _ := http.NewRequest(http.MethodPost, url+"/v1/chat/completions", bytes.NewReader(payload))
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

func TestPrivacyWarnNeverMaskAndPerKeyProfile(t *testing.T) {
	upstream := newPrivacyUpstream(t)
	app := newApp(t, t.TempDir())
	defer app.Close(context.Background())
	adminServer := httptest.NewServer(app.AdminHandler())
	defer adminServer.Close()
	dataServer := httptest.NewServer(app.DataHandler())
	defer dataServer.Close()
	admin := newAdminClient(t, adminServer.URL, app.AdminToken())
	localKey := app.LocalKeyOnce()

	rawProvider := admin.must(http.MethodPost, "/admin/providers", map[string]any{
		"slug": "pv", "name": "PV Echo", "base_url": upstream.URL(), "auth_type": "none",
	}, http.StatusCreated)
	var provider map[string]any
	_ = json.Unmarshal(rawProvider, &provider)
	providerID, _ := provider["id"].(string)
	admin.must(http.MethodPost, "/admin/providers/"+providerID+"/discover", nil, http.StatusOK)
	rawModels := admin.must(http.MethodGet, "/admin/models", nil, http.StatusOK)
	var models struct {
		Data []map[string]any `json:"data"`
	}
	_ = json.Unmarshal(rawModels, &models)
	modelID := ""
	for _, model := range models.Data {
		if model["public_id"] == "pv/echo-model" {
			modelID, _ = model["id"].(string)
		}
	}
	admin.must(http.MethodPatch, "/admin/models/"+modelID, map[string]any{"enabled": true}, http.StatusOK)

	sensitive := "email alice@example.com"
	admin.must(http.MethodPut, "/admin/privacy", map[string]any{
		"enabled": true, "action": "warn", "categories": []string{"email"},
	}, http.StatusOK)
	status, body := privacyChat(t, dataServer.URL, localKey, "pv/echo-model", sensitive, false)
	if status != http.StatusOK {
		t.Fatalf("warn status=%d body=%s", status, body)
	}
	if !strings.Contains(body, "alice@example.com") {
		t.Fatalf("warn must not modify content: %s", body)
	}
	if len(upstream.requests()) != 1 || !strings.Contains(upstream.requests()[0], "alice@example.com") {
		t.Fatalf("warn must pass plaintext upstream: %v", upstream.requests())
	}

	admin.must(http.MethodPut, "/admin/privacy", map[string]any{
		"enabled": true, "action": "mask", "categories": []string{"email"},
		"never_mask": []string{"alice@example.com"},
	}, http.StatusOK)
	status, body = privacyChat(t, dataServer.URL, localKey, "pv/echo-model", sensitive, false)
	if status != http.StatusOK {
		t.Fatalf("never_mask status=%d body=%s", status, body)
	}
	if strings.Contains(upstream.requests()[1], "AGM_PRIV_") {
		t.Fatalf("never_mask value was masked: %s", upstream.requests()[1])
	}

	admin.must(http.MethodPut, "/admin/privacy", map[string]any{
		"enabled": true, "action": "mask", "categories": []string{"email"},
		"key_profiles": map[string]any{"key-relaxed": map[string]any{"action": "warn"}},
	}, http.StatusOK)
	relaxedRaw := admin.must(http.MethodPost, "/admin/client-keys", map[string]any{"name": "relaxed"}, http.StatusCreated)
	var relaxed struct {
		Plaintext string `json:"plaintext_key"`
	}
	_ = json.Unmarshal(relaxedRaw, &relaxed)
	var keyList struct {
		Data []map[string]any `json:"data"`
	}
	_ = json.Unmarshal(admin.must(http.MethodGet, "/admin/client-keys", nil, http.StatusOK), &keyList)
	keyID := ""
	for _, item := range keyList.Data {
		if item["name"] == "relaxed" {
			keyID, _ = item["id"].(string)
		}
	}
	admin.must(http.MethodPut, "/admin/privacy", map[string]any{
		"enabled": true, "action": "mask", "categories": []string{"email"},
		"key_profiles": map[string]any{keyID: map[string]any{"action": "warn"}},
	}, http.StatusOK)
	status, body = privacyChat(t, dataServer.URL, relaxed.Plaintext, "pv/echo-model", "email bob@example.com", false)
	if status != http.StatusOK || !strings.Contains(body, "bob@example.com") {
		t.Fatalf("per-key warn status=%d body=%s", status, body)
	}
	if last := upstream.requests()[len(upstream.requests())-1]; strings.Contains(last, "AGM_PRIV_") {
		t.Fatalf("per-key warn must pass plaintext: %s", last)
	}
}
