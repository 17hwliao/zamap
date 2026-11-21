package standalone_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentmesh/internal/mockopenai"
)

func isolateAgentHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	appData := filepath.Join(home, "appdata")
	localAppData := filepath.Join(home, "localappdata")
	for _, dir := range []string{appData, localAppData} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", appData)
	t.Setenv("LOCALAPPDATA", localAppData)
	return home
}

func TestAgentConfigAdminAPI(t *testing.T) {
	home := isolateAgentHome(t)
	path := filepath.Join(home, ".config", "opencode", "opencode.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	original := `{
  "theme": "system",
  "provider": {"other": {"options": {"baseURL": "http://127.0.0.1:1/v1"}}}
}
`
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}

	upstream := mockopenai.New()
	defer upstream.Close()
	app := newApp(t, t.TempDir())
	defer app.Close(context.Background())
	adminServer := httptest.NewServer(app.AdminHandler())
	defer adminServer.Close()
	dataServer := httptest.NewServer(app.DataHandler())
	defer dataServer.Close()
	admin := newAdminClient(t, adminServer.URL, app.AdminToken())
	_, _ = setupProvider(t, admin, upstream, "agent")

	raw := admin.must(http.MethodGet, "/admin/agents", nil, http.StatusOK)
	var listing struct {
		Data []struct {
			ID         string `json:"id"`
			Support    string `json:"support"`
			ConfigPath string `json:"config_path"`
			Exists     bool   `json:"exists"`
			Current    struct {
				Model string `json:"model"`
			} `json:"current"`
		} `json:"data"`
		Models []string `json:"models"`
	}
	if err := json.Unmarshal(raw, &listing); err != nil {
		t.Fatal(err)
	}
	if len(listing.Models) == 0 {
		t.Fatal("no enabled models in agent listing")
	}
	var opencode bool
	for _, state := range listing.Data {
		if state.ID == "opencode" {
			opencode = state.Exists && state.ConfigPath == path && state.Support == "full"
		}
	}
	if !opencode {
		t.Fatalf("opencode state missing: %s", raw)
	}

	target := map[string]any{
		"model": "agent/mock-small", "base_url": dataServer.URL, "api_key": "agm-agent-key",
	}
	previewRaw := admin.must(http.MethodPost, "/admin/agents/opencode/preview", target, http.StatusOK)
	if !bytes.Contains(previewRaw, []byte("agentmesh/agent/mock-small")) {
		t.Fatalf("bad preview: %s", previewRaw)
	}
	if bytes.Contains(previewRaw, []byte("agm-agent-key")) {
		t.Fatal("preview leaked the api key")
	}

	apply := map[string]any{
		"model": "agent/mock-small", "base_url": dataServer.URL, "api_key": "agm-agent-key", "confirm": true,
	}
	applyRaw := admin.must(http.MethodPost, "/admin/agents/opencode/apply", apply, http.StatusOK)
	var applied struct {
		BackupID string `json:"backup_id"`
		Verified bool   `json:"verified"`
	}
	if err := json.Unmarshal(applyRaw, &applied); err != nil {
		t.Fatal(err)
	}
	if applied.BackupID == "" || !applied.Verified {
		t.Fatalf("bad apply result: %s", applyRaw)
	}
	updated, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(updated, []byte(`"model": "agentmesh/agent/mock-small"`)) ||
		!bytes.Contains(updated, []byte(`"theme": "system"`)) {
		t.Fatalf("unexpected config:\n%s", updated)
	}

	backupRaw := admin.must(http.MethodGet, "/admin/agents/opencode/backups", nil, http.StatusOK)
	if !bytes.Contains(backupRaw, []byte(applied.BackupID)) {
		t.Fatalf("backup not listed: %s", backupRaw)
	}

	admin.must(http.MethodPost, "/admin/agents/opencode/rollback", map[string]any{
		"backup_id": applied.BackupID, "confirm": true,
	}, http.StatusOK)
	restored, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(restored) != original {
		t.Fatalf("rollback mismatch:\n%s", restored)
	}

	auditRaw := admin.must(http.MethodGet, "/admin/audit", nil, http.StatusOK)
	if !bytes.Contains(auditRaw, []byte("agent.configure")) {
		t.Fatalf("agent apply missing from audit: %s", auditRaw)
	}
}

func TestAgentApplyRequiresConfirmAndRejectsUnknownModel(t *testing.T) {
	isolateAgentHome(t)
	upstream := mockopenai.New()
	defer upstream.Close()
	app := newApp(t, t.TempDir())
	defer app.Close(context.Background())
	adminServer := httptest.NewServer(app.AdminHandler())
	defer adminServer.Close()
	dataServer := httptest.NewServer(app.DataHandler())
	defer dataServer.Close()
	admin := newAdminClient(t, adminServer.URL, app.AdminToken())
	_, _ = setupProvider(t, admin, upstream, "agent")

	admin.must(http.MethodPost, "/admin/agents/opencode/apply", map[string]any{
		"model": "agent/mock-small", "base_url": dataServer.URL,
	}, http.StatusUnprocessableEntity)
	admin.must(http.MethodPost, "/admin/agents/opencode/apply", map[string]any{
		"model": "missing/model", "base_url": dataServer.URL, "confirm": true,
	}, http.StatusUnprocessableEntity)
}

func TestAnthropicMessagesForClaudeCode(t *testing.T) {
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
	_, _ = setupProvider(t, admin, upstream, "claude")

	body := `{"model":"claude/mock-small","max_tokens":4096,"system":"be brief","messages":[{"role":"user","content":"hello"}]}`
	request, _ := http.NewRequest(http.MethodPost, dataServer.URL+"/v1/messages", strings.NewReader(body))
	request.Header.Set("x-api-key", key)
	request.Header.Set("anthropic-version", "2023-06-01")
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.StatusCode, raw)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("invalid json: %v %s", err, raw)
	}
	if payload["type"] != "message" || payload["role"] != "assistant" {
		t.Fatalf("unexpected anthropic message: %s", raw)
	}
	if !bytes.Contains(raw, []byte("hello from mock")) {
		t.Fatalf("mock text missing: %s", raw)
	}

	streamBody := `{"model":"claude/mock-small","max_tokens":4096,"stream":true,"messages":[{"role":"user","content":"hello"}]}`
	request, _ = http.NewRequest(http.MethodPost, dataServer.URL+"/v1/messages", strings.NewReader(streamBody))
	request.Header.Set("Authorization", "Bearer "+key)
	request.Header.Set("Content-Type", "application/json")
	streamResponse, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer streamResponse.Body.Close()
	streamRaw, _ := io.ReadAll(streamResponse.Body)
	if streamResponse.StatusCode != http.StatusOK ||
		!bytes.Contains(streamRaw, []byte("message_start")) ||
		!bytes.Contains(streamRaw, []byte("message_stop")) {
		t.Fatalf("bad anthropic SSE: status=%d body=%s", streamResponse.StatusCode, streamRaw)
	}

	compatBody := `{"model":"claude/mock-small","max_tokens":32000,"service_tier":"auto","thinking":{"type":"enabled","budget_tokens":1024},"messages":[{"role":"user","content":"hello"}]}`
	request, _ = http.NewRequest(http.MethodPost, dataServer.URL+"/v1/messages", strings.NewReader(compatBody))
	request.Header.Set("x-api-key", key)
	request.Header.Set("Content-Type", "application/json")
	compatResponse, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer compatResponse.Body.Close()
	compatRaw, _ := io.ReadAll(compatResponse.Body)
	if compatResponse.StatusCode != http.StatusOK {
		t.Fatalf("compat status=%d body=%s", compatResponse.StatusCode, compatRaw)
	}
	if got := compatResponse.Header.Get("X-AgentMesh-Max-Tokens-Clamped"); got != "4096" {
		t.Fatalf("max tokens clamp header = %q", got)
	}
	if got := compatResponse.Header.Get("X-AgentMesh-Dropped-Fields"); !strings.Contains(got, "service_tier") {
		t.Fatalf("dropped fields header = %q", got)
	}

	request, _ = http.NewRequest(http.MethodPost, dataServer.URL+"/v1/messages/count_tokens", strings.NewReader(body))
	request.Header.Set("x-api-key", key)
	request.Header.Set("Content-Type", "application/json")
	countResponse, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer countResponse.Body.Close()
	countRaw, _ := io.ReadAll(countResponse.Body)
	if countResponse.StatusCode != http.StatusOK || !bytes.Contains(countRaw, []byte("input_tokens")) {
		t.Fatalf("count tokens: status=%d body=%s", countResponse.StatusCode, countRaw)
	}
}
