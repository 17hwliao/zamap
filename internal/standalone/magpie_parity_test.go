package standalone

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"agentmesh/internal/catalog"
	"agentmesh/internal/platform"
)

func TestMagpieFullParityEndpoints(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	// Mock OpenAI-compatible upstream (serves chat completions for intent + distill + privacy)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model    string `json:"model"`
			Stream   bool   `json:"stream"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		reply := "hello from " + req.Model
		if len(req.Messages) > 0 {
			prompt := req.Messages[len(req.Messages)-1].Content
			if strings.Contains(prompt, "Classify the following user request") {
				reply = "coding"
			} else if strings.Contains(prompt, "Extract durable facts") {
				reply = `[{"content":"Prefer Go stdlib","tags":["go","style"],"project":"zamap"}]`
			} else if strings.Contains(prompt, "AGM_PRIV_") {
				reply = "echo: " + prompt
			}
		}
		if req.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			chunk, _ := json.Marshal(map[string]any{
				"id":     "chatcmpl-test",
				"object": "chat.completion.chunk",
				"model":  req.Model,
				"choices": []map[string]any{{
					"index":         0,
					"delta":         map[string]string{"role": "assistant", "content": reply},
					"finish_reason": "stop",
				}},
				"usage": map[string]int{"prompt_tokens": 12, "completion_tokens": 8, "total_tokens": 20},
			})
			_, _ = w.Write([]byte("data: " + string(chunk) + "\n\ndata: [DONE]\n\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":     "chatcmpl-test",
			"object": "chat.completion",
			"model":  req.Model,
			"choices": []map[string]any{{
				"index":         0,
				"message":       map[string]string{"role": "assistant", "content": reply},
				"finish_reason": "stop",
			}},
			"usage": map[string]int{"prompt_tokens": 12, "completion_tokens": 8, "total_tokens": 20},
		})
	}))
	defer upstream.Close()

	app, err := New(ctx, Config{
		DataDir:        dataDir,
		DataAddr:       "127.0.0.1:0",
		AdminAddr:      "127.0.0.1:0",
		AllowLANListen: false,
	})
	if err != nil {
		t.Fatalf("New app failed: %v", err)
	}
	defer app.Close(ctx)

	// Override OS-touching hooks for safe testing.
	app.autoStart = platform.AutoStartManager{GOOS: "linux", TargetDir: t.TempDir(), Executable: "/bin/zamap"}
	app.keepAwakeController().SetHook(func(enable bool) error { return nil })
	app.versionRunner = func(ctx context.Context, binary string, args ...string) (string, error) {
		if binary == "claude" {
			return "2.0.1", nil
		}
		return "", os.ErrNotExist
	}

	adminSrv := httptest.NewServer(app.AdminHandler())
	defer adminSrv.Close()
	dataSrv := httptest.NewServer(app.DataHandler())
	defer dataSrv.Close()

	// Admin login (loopback)
	client := adminSrv.Client()
	loginReq, _ := http.NewRequest(http.MethodPost, adminSrv.URL+"/admin/session", bytes.NewReader([]byte(`{}`)))
	loginResp, err := client.Do(loginReq)
	if err != nil || loginResp.StatusCode != 200 {
		t.Fatalf("admin login failed: err=%v status=%v", err, loginResp)
	}
	var sess struct {
		CSRF string `json:"csrf"`
	}
	_ = json.NewDecoder(loginResp.Body).Decode(&sess)
	loginResp.Body.Close()
	cookies := loginResp.Cookies()

	adminDo := func(method, path string, body any) (int, []byte) {
		var rdr *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req, _ := http.NewRequest(method, adminSrv.URL+path, rdr)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		if method != http.MethodGet {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-CSRF-Token", sess.CSRF)
			req.Header.Set("Origin", adminSrv.URL)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("admin %s %s failed: %v", method, path, err)
		}
		defer resp.Body.Close()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		return resp.StatusCode, buf.Bytes()
	}

	// --- Module B: Provider with proxy_url masking ---
	proxyVal := "http://alice:supersecret@127.0.0.1:8888"
	enabled := true
	prov, err := app.manager.CreateProvider(ctx, ProviderInput{
		Slug: "mockp", Name: "Mock Provider", BaseURL: upstream.URL + "/v1",
		Kind: catalog.ProviderOpenAICompatible, AuthType: catalog.AuthBearer, APIKey: "sk-mock",
		ProxyURL: &proxyVal, Enabled: &enabled,
	})
	if err != nil {
		t.Fatalf("CreateProvider with proxy failed: %v", err)
	}
	// Clear proxy so actual calls go direct to local httptest upstream
	emptyProxy := ""
	if _, err := app.manager.UpdateProvider(ctx, prov.ID, ProviderInput{ProxyURL: &emptyProxy}); err != nil {
		t.Fatalf("clear proxy failed: %v", err)
	}
	if MaskProxyURL(proxyVal) != "http://alice:****@127.0.0.1:8888" {
		t.Fatalf("MaskProxyURL unexpected: %q", MaskProxyURL(proxyVal))
	}
	if _, err := ValidateProxyURL("http://bad\nproxy:8080"); err == nil {
		t.Fatal("expected newline proxy URL rejected")
	}

	mFast, err := app.manager.CreateModel(ctx, prov.ID, ModelInput{UpstreamID: "gpt-4o-mini", Enabled: &enabled})
	if err != nil {
		t.Fatal(err)
	}
	mCode, err := app.manager.CreateModel(ctx, prov.ID, ModelInput{UpstreamID: "gpt-4o", Enabled: &enabled})
	if err != nil {
		t.Fatal(err)
	}

	// --- Module B: models.dev sync + extended importers ---
	modelsDevSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"openai":{"id":"openai","models":{"gpt-4o":{"id":"gpt-4o","reasoning":true,"tool_call":true,"modalities":{"input":["text","image"]},"cost":{"input":2.5,"output":10},"limit":{"context":128000,"output":16384}}}}}`))
	}))
	defer modelsDevSrv.Close()
	if code, raw := adminDo(http.MethodPost, "/admin/presets/sync-modelsdev", map[string]any{"url": modelsDevSrv.URL}); code != 200 || !strings.Contains(string(raw), `"models_updated":1`) {
		t.Fatalf("sync-modelsdev failed: code=%d body=%s", code, string(raw))
	}
	if code, raw := adminDo(http.MethodPost, "/admin/presets/import", map[string]any{
		"source":  "codex",
		"content": "[model_providers.demo]\nname = \"Demo\"\nbase_url = \"https://demo.example.com/v1\"\napi_key = \"sk-demo\"\n",
		"confirm": false,
	}); code != 200 || !strings.Contains(string(raw), "demo.example.com") {
		t.Fatalf("presets/import codex preview failed: code=%d body=%s", code, string(raw))
	}

	// --- Module A: Routing group with Intent Routing + Rules + Trace ---
	_, err = app.manager.UpsertRoutingGroup(ctx, RoutingGroupInput{
		Name:         "smart-code",
		Strategy:     "cheap",
		AffinityMode: "auto",
		IntentModel:  mFast.PublicID,
		Rules: []catalog.RoutingRule{
			{Name: "code-intent", Intent: "coding", Target: mCode.PublicID},
		},
		Members: []RoutingMemberInput{
			{ModelID: mFast.ID, Priority: 1, Weight: 1},
			{ModelID: mCode.ID, Priority: 2, Weight: 1},
		},
	})
	if err != nil {
		t.Fatalf("UpsertRoutingGroup with rules/intent failed: %v", err)
	}

	// Enable privacy masking to test Module C privacy records too
	_, err = app.manager.SavePrivacySettings(ctx, catalog.PrivacySettings{
		Enabled:    true,
		Action:     PrivacyActionMask,
		Categories: []string{"email"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Send chat completion through data plane with an email so both routing trace & privacy record are captured
	chatBody := `{"model":"smart-code","messages":[{"role":"user","content":"Write Go code for alice@secret-corp.example"}]}`
	chatReq, _ := http.NewRequest(http.MethodPost, dataSrv.URL+"/v1/chat/completions", strings.NewReader(chatBody))
	chatReq.Header.Set("Authorization", "Bearer "+app.localKey)
	chatReq.Header.Set("Content-Type", "application/json")
	chatReq.Header.Set("X-Zamap-Agent", "claude-code")
	chatResp, err := dataSrv.Client().Do(chatReq)
	if err != nil || chatResp.StatusCode != 200 {
		t.Fatalf("data chat failed: err=%v status=%v", err, chatResp)
	}
	chatResp.Body.Close()

	// Check GET /admin/routing/trace
	code, raw := adminDo(http.MethodGet, "/admin/routing/trace", nil)
	if code != 200 || !strings.Contains(string(raw), `"matched_rule":"code-intent"`) || !strings.Contains(string(raw), `"intent":"coding"`) {
		t.Fatalf("routing trace unexpected: code=%d body=%s", code, string(raw))
	}

	// Check GET /admin/privacy/records (must contain [REDACTED] and NEVER contain plaintext email)
	code, raw = adminDo(http.MethodGet, "/admin/privacy/records", nil)
	if code != 200 || !strings.Contains(string(raw), "[REDACTED]") || strings.Contains(string(raw), "alice@secret-corp.example") {
		t.Fatalf("privacy records unexpected or leaked plaintext: code=%d body=%s", code, string(raw))
	}

	// --- Module C: POST /admin/memory/distill ---
	code, raw = adminDo(http.MethodPost, "/admin/memory/distill", map[string]any{
		"transcript": "User: Remember we always prefer Go stdlib in zamap.",
		"model":      mFast.PublicID,
		"project":    "zamap",
	})
	if code != 200 || !strings.Contains(string(raw), "Prefer Go stdlib") {
		t.Fatalf("memory distill failed: code=%d body=%s", code, string(raw))
	}

	// --- Module D: MCP tools/list has 7 tools including generate_video ---
	mcpReq, _ := http.NewRequest(http.MethodPost, dataSrv.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	mcpReq.Header.Set("Authorization", "Bearer "+app.localKey)
	mcpReq.Header.Set("Content-Type", "application/json")
	mcpResp, err := dataSrv.Client().Do(mcpReq)
	if err != nil || mcpResp.StatusCode != 200 {
		t.Fatalf("mcp tools/list failed: err=%v resp=%v", err, mcpResp)
	}
	var mcpOut struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	_ = json.NewDecoder(mcpResp.Body).Decode(&mcpOut)
	mcpResp.Body.Close()
	if len(mcpOut.Result.Tools) != 7 {
		t.Fatalf("expected 7 MCP tools, got %d: %+v", len(mcpOut.Result.Tools), mcpOut.Result.Tools)
	}

	// --- Module D: GET /admin/lan/info returns valid SVG QR ---
	code, raw = adminDo(http.MethodGet, "/admin/lan/info", nil)
	var lanOut LANInfo
	if code != 200 || json.Unmarshal(raw, &lanOut) != nil || !strings.HasPrefix(lanOut.QRSVG, "<svg") || lanOut.PrimaryURL == "" {
		t.Fatalf("lan/info unexpected: code=%d body=%s", code, string(raw))
	}

	// --- Module E: Platform endpoints ---
	code, raw = adminDo(http.MethodGet, "/admin/platform/status", nil)
	if code != 200 || !strings.Contains(string(raw), "keepawake") || !strings.Contains(string(raw), "update_status") {
		t.Fatalf("platform/status failed: code=%d body=%s", code, string(raw))
	}
	code, raw = adminDo(http.MethodPost, "/admin/platform/keepawake", map[string]any{"enabled": true})
	if code != 200 || !strings.Contains(string(raw), `"enabled":true`) {
		t.Fatalf("platform/keepawake failed: code=%d body=%s", code, string(raw))
	}
	code, raw = adminDo(http.MethodPost, "/admin/platform/autostart", map[string]any{"enabled": true})
	if code != 200 || !strings.Contains(string(raw), `"enabled":true`) {
		t.Fatalf("platform/autostart failed: code=%d body=%s", code, string(raw))
	}
	updatePayload := []byte("zamap-updated-binary-v0.9.0")
	updateSum := sha256.Sum256(updatePayload)
	updateHex := hex.EncodeToString(updateSum[:])
	assetName := platform.ExpectedAssetName(runtime.GOOS, runtime.GOARCH)
	var relSrv *httptest.Server
	relSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/checksums.txt":
			_, _ = w.Write([]byte(updateHex + "  " + assetName + "\n"))
		case "/bin":
			_, _ = w.Write(updatePayload)
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v0.9.0",
				"html_url": "https://github.com/17hwliao/zamap/releases/tag/v0.9.0",
				"assets": []platform.ReleaseAsset{
					{Name: assetName, DownloadURL: relSrv.URL + "/bin", Size: int64(len(updatePayload))},
					{Name: "checksums.txt", DownloadURL: relSrv.URL + "/checksums.txt", Size: 128},
				},
			})
		}
	}))
	defer relSrv.Close()
	code, raw = adminDo(http.MethodGet, "/admin/platform/check-update?url="+relSrv.URL, nil)
	if code != 200 || !strings.Contains(string(raw), `"update_available":true`) {
		t.Fatalf("platform/check-update failed: code=%d body=%s", code, string(raw))
	}
	code, raw = adminDo(http.MethodGet, "/admin/platform/status", nil)
	if code != 200 || !strings.Contains(string(raw), `"latest_version":"0.9.0"`) {
		t.Fatalf("platform/status missing cached update_status: code=%d body=%s", code, string(raw))
	}
	// apply-update requires confirm: true
	code, raw = adminDo(http.MethodPost, "/admin/platform/apply-update", map[string]any{"confirm": false, "endpoint": relSrv.URL})
	if code != 400 || !strings.Contains(string(raw), "update_confirm_required") {
		t.Fatalf("platform/apply-update should require confirm: code=%d body=%s", code, string(raw))
	}
	// apply-update with confirm: true writes to temp target binary
	fakeTarget := filepath.Join(t.TempDir(), assetName)
	if err := os.WriteFile(fakeTarget, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	app.cfg.UpdateTargetPath = fakeTarget
	code, raw = adminDo(http.MethodPost, "/admin/platform/apply-update", map[string]any{"confirm": true, "endpoint": relSrv.URL})
	if code != 200 || !strings.Contains(string(raw), `"updated":true`) || !strings.Contains(string(raw), `"restart_required":true`) {
		t.Fatalf("platform/apply-update failed: code=%d body=%s", code, string(raw))
	}
	gotUpdated, err := os.ReadFile(fakeTarget)
	if err != nil || !bytes.Equal(gotUpdated, updatePayload) {
		t.Fatalf("fake target binary not replaced: %q err=%v", string(gotUpdated), err)
	}
	code, raw = adminDo(http.MethodGet, "/admin/agents/versions", nil)
	if code != 200 || !strings.Contains(string(raw), `"version":"2.0.1"`) {
		t.Fatalf("agents/versions failed: code=%d body=%s", code, string(raw))
	}
	_ = filepath.Join(dataDir, "modelsdev-cache.json")
}
