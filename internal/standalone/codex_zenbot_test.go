package standalone_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agentmesh/internal/agentconfig"
	"agentmesh/internal/catalog"
	"agentmesh/internal/provider"
	"agentmesh/internal/provider/workbuddy"
	"agentmesh/internal/secrets"
	"agentmesh/internal/standalone"
)

func makePNGDataURL(t *testing.T) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, G: 0, B: 0, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func makeGIFDataURL(t *testing.T) string {
	t.Helper()
	pal := []color.Color{color.Black, color.White}
	img := image.NewPaletted(image.Rect(0, 0, 2, 2), pal)
	var buf bytes.Buffer
	if err := gif.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return "data:image/gif;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func makeWebPDataURL() string {
	// Valid 1x1 VP8L lossless WebP header + minimal frame.
	raw := []byte{
		'R', 'I', 'F', 'F',
		20, 0, 0, 0,
		'W', 'E', 'B', 'P',
		'V', 'P', '8', 'L',
		8, 0, 0, 0,
		0x2f, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	}
	return "data:image/webp;base64," + base64.StdEncoding.EncodeToString(raw)
}

type mockWorkBuddyServer struct {
	srv         *httptest.Server
	mu          sync.Mutex
	chatBodies  []map[string]any
	msgBodies   []map[string]any
	meterHits   atomic.Int32
	forceCode   int
	usedCredits float64
}

func newMockWorkBuddyServer(t *testing.T) *mockWorkBuddyServer {
	t.Helper()
	m := &mockWorkBuddyServer{usedCredits: 120.5}
	m.srv = httptest.NewServer(http.HandlerFunc(m.handle))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mockWorkBuddyServer) handle(w http.ResponseWriter, r *http.Request) {
	// Enforce anti-10085 headers on chat/messages endpoints.
	if r.URL.Path == "/v2/chat/completions" || r.URL.Path == "/v1/messages" {
		if !strings.HasPrefix(r.Header.Get("User-Agent"), "WorkBuddy/") || r.Header.Get("X-Product") != "SaaS" || r.Header.Get("X-IDE-Type") != "WorkBuddy" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"code":10085,"msg":"illegal client request"}`)
			return
		}
		m.mu.Lock()
		code := m.forceCode
		m.mu.Unlock()
		if code == 11140 {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"code":11140,"msg":"account restricted"}`)
			return
		}
		if code == 14018 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"code":14018,"msg":"package exhausted"}`)
			return
		}
	}

	switch r.URL.Path {
	case "/v3/config":
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{
			"code": 0,
			"data": {
				"models": [
					{"id": "deepseek-v4.1-flash", "name": "DeepSeek V4.1 Flash", "maxInputTokens": 1000000, "maxOutputTokens": 64000, "supportsImages": true, "reasoning": {"supportedEfforts": ["low", "medium", "high"], "defaultEffort": "medium", "canDisableThinking": true}},
					{"id": "glm-5.3", "name": "GLM-5.3", "maxInputTokens": 200000, "maxOutputTokens": 32000, "supportsImages": true, "reasoning": {"supportedEfforts": ["low", "medium", "high"], "defaultEffort": "medium"}},
					{"id": "claude-sonnet-4-6", "name": "Claude Sonnet 4.6", "maxInputTokens": 200000, "maxOutputTokens": 64000, "supportsImages": true, "reasoning": {"supportedEfforts": ["low", "medium", "high", "max"], "defaultEffort": "medium"}}
				],
				"agents": [{"name": "cli", "models": ["deepseek-v4.1-flash", "glm-5.3", "claude-sonnet-4-6"]}]
			}
		}`)

	case "/billing/meter/get-user-resource-summary":
		m.meterHits.Add(1)
		m.mu.Lock()
		used := m.usedCredits
		m.mu.Unlock()
		rem := 500.0 - used
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{
			"code": 0,
			"data": {
				"IsPaidUser": true,
				"SubscriptionPackageCode": "TCACA_code_002_AkiJS3ZHF5",
				"Packages": [{
					"PackageCode": "TCACA_code_002_AkiJS3ZHF5",
					"CycleTotalCapacity": 500,
					"CycleUsedCapacity": %.1f,
					"CycleRemainCapacity": %.1f,
					"CycleEndTime": "2026-12-01 08:00:00",
					"ExpiredTime": "2026-12-15 08:00:00"
				}]
			}
		}`, used, rem)

	case "/v1/messages":
		raw, _ := io.ReadAll(r.Body)
		var doc map[string]any
		_ = json.Unmarshal(raw, &doc)
		m.mu.Lock()
		m.msgBodies = append(m.msgBodies, doc)
		m.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":40}}}\n\n")
		_, _ = io.WriteString(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"claude deep thought\"}}\n\n")
		_, _ = io.WriteString(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"text_delta\",\"text\":\"claude response ok\"}}\n\n")
		_, _ = io.WriteString(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":12}}\n\n")
		_, _ = io.WriteString(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")

	case "/v2/chat/completions":
		raw, _ := io.ReadAll(r.Body)
		var doc map[string]any
		_ = json.Unmarshal(raw, &doc)
		m.mu.Lock()
		m.chatBodies = append(m.chatBodies, doc)
		m.mu.Unlock()

		bodyStr := string(raw)
		w.Header().Set("Content-Type", "text/event-stream")

		switch {
		case strings.Contains(bodyStr, "TRIGGER_APPLY_PATCH"):
			// Stream custom tool call in two split JSON argument chunks to verify incremental unescaping!
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_patch_1\",\"type\":\"function\",\"function\":{\"name\":\"apply_patch\",\"arguments\":\"{\\\"input\\\":\\\"*** Begin Patch\\\\n*** Add File: hello.txt\\\\n\"}}]}}]}\n\n")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"+hello world\\\\n*** End Patch\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}],\"usage\":{\"prompt_tokens\":30,\"completion_tokens\":20}}\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")

		case strings.Contains(bodyStr, "TRIGGER_EXEC_CMD"):
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_exec_1\",\"type\":\"function\",\"function\":{\"name\":\"exec_command\",\"arguments\":\"{\\\"cmd\\\":\\\"go version\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}],\"usage\":{\"prompt_tokens\":25,\"completion_tokens\":10}}\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")

		default:
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"step-by-step\"}}]}\n\n")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"done: all checks green\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":50,\"completion_tokens\":15}}\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
		}

	default:
		http.NotFound(w, r)
	}
}

func TestWorkBuddyResponsesMultimodalToolsAndReasoningE2E(t *testing.T) {
	wbCN := newMockWorkBuddyServer(t)
	wbAI := newMockWorkBuddyServer(t)

	isolatedRoot := t.TempDir()
	localAppData := filepath.Join(isolatedRoot, "LocalAppData")
	codexHome := filepath.Join(isolatedRoot, "CodexHome")
	desktopAuthFiles := []string{
		filepath.Join(localAppData, "CodeBuddyExtension", "Data", "Public", "auth", "workbuddy-desktop.info"),
		filepath.Join(isolatedRoot, ".local", "share", "CodeBuddyExtension", "Data", "Public", "auth", "workbuddy-desktop.info"),
		filepath.Join(isolatedRoot, "Library", "Application Support", "CodeBuddyExtension", "Data", "Public", "auth", "workbuddy-desktop.info"),
	}
	desktopAuthFile := desktopAuthFiles[0]
	desktopJSON := `{
		"auth": {
			"accessToken": "secret_cn_access_tok",
			"refreshToken": "secret_cn_refresh_tok",
			"expiresAt": 4102444800000,
			"domain": "copilot.tencent.com"
		},
		"account": {
			"uid": "uid_internal_778899",
			"nickname": "ZenDeveloper"
		}
	}`
	for _, desktopAuthFile := range desktopAuthFiles {
		if err := os.MkdirAll(filepath.Dir(desktopAuthFile), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(desktopAuthFile, []byte(desktopJSON), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	app, err := standalone.New(context.Background(), standalone.Config{
		DataDir:             filepath.Join(isolatedRoot, "data"),
		DataAddr:            "127.0.0.1:0",
		AdminAddr:           "127.0.0.1:0",
		DailyTokenLimit:     2_000_000,
		AgentEnv:            agentconfig.Env{Home: isolatedRoot, LocalAppData: localAppData, CodexHome: codexHome},
		Stdout:              io.Discard,
		Stderr:              io.Discard,
		MaxConcurrent:       0,
		IPRequestsPerMinute: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close(context.Background())

	adminSrv := httptest.NewServer(app.AdminHandler())
	defer adminSrv.Close()
	dataSrv := httptest.NewServer(app.DataHandler())
	defer dataSrv.Close()

	admin := newAdminClient(t, adminSrv.URL, app.AdminToken())
	clientKey := app.LocalKeyOnce()

	// 1. Read-only import domestic WorkBuddy desktop login via Admin API, then run /discover to pull /v3/config models (including claude-sonnet-4-6).
	importRaw := admin.must(http.MethodPost, "/admin/providers/workbuddy/import-desktop", map[string]any{
		"site":     "workbuddy",
		"base_url": wbCN.srv.URL,
		"confirm":  true,
	}, http.StatusCreated)
	if bytes.Contains(importRaw, []byte("secret_cn_access_tok")) || bytes.Contains(importRaw, []byte("uid_internal_778899")) {
		t.Fatalf("import response leaked secret/uid: %s", importRaw)
	}
	var imported struct {
		Provider map[string]any `json:"provider"`
	}
	_ = json.Unmarshal(importRaw, &imported)
	cnProvID, _ := imported.Provider["id"].(string)
	admin.must(http.MethodPost, "/admin/providers/"+cnProvID+"/discover", nil, http.StatusOK)

	// Verify original desktop .info file was never modified!
	afterDesktop, _ := os.ReadFile(desktopAuthFile)
	if string(afterDesktop) != desktopJSON {
		t.Fatal("desktop .info file was mutated")
	}

	// 2. Add international WorkBuddy AI provider and discover models.
	aiProvRaw := admin.must(http.MethodPost, "/admin/providers", map[string]any{
		"slug":      "workbuddy-ai",
		"name":      "WorkBuddy AI",
		"kind":      "workbuddy-ai",
		"base_url":  wbAI.srv.URL,
		"auth_type": "bearer",
		"api_key":   "ck_intl_key_12345678",
	}, http.StatusCreated)
	var aiProv map[string]any
	_ = json.Unmarshal(aiProvRaw, &aiProv)
	aiProvID, _ := aiProv["id"].(string)
	admin.must(http.MethodPost, "/admin/providers/"+aiProvID+"/discover", nil, http.StatusOK)

	// Enable workbuddy-ai/glm-5.3 and workbuddy-ai/deepseek-v4.1-flash, and create routing group `coding`.
	modelsRaw := admin.must(http.MethodGet, "/admin/models", nil, http.StatusOK)
	var modelList struct {
		Data []map[string]any `json:"data"`
	}
	_ = json.Unmarshal(modelsRaw, &modelList)
	idByPublic := map[string]string{}
	for _, m := range modelList.Data {
		pub, _ := m["public_id"].(string)
		id, _ := m["id"].(string)
		idByPublic[pub] = id
		if strings.HasPrefix(pub, "workbuddy-ai/") || strings.HasPrefix(pub, "workbuddy/") {
			admin.must(http.MethodPatch, "/admin/models/"+id, map[string]any{"enabled": true}, http.StatusOK)
		}
	}

	admin.must(http.MethodPost, "/admin/routing-groups", map[string]any{
		"name":    "coding",
		"enabled": true,
		"members": []map[string]any{
			{"model_id": idByPublic["workbuddy/deepseek-v4.1-flash"], "priority": 1, "weight": 100, "enabled": true},
			{"model_id": idByPublic["workbuddy-ai/deepseek-v4.1-flash"], "priority": 2, "weight": 100, "enabled": true},
		},
	}, http.StatusCreated)

	// 3. Test multimodal PNG + GIF + WebP images + `reasoning: {effort: "none"}` + `max_output_tokens: 32000`.
	multiImgReq := map[string]any{
		"model":             "workbuddy/deepseek-v4.1-flash",
		"stream":            true,
		"instructions":      "Inspect all 3 uploaded images.",
		"max_output_tokens": 32000,
		"reasoning":         map[string]any{"effort": "none"},
		"prompt_cache_key":  "zenbot_thread_01",
		"input": []any{
			map[string]any{
				"type": "message",
				"role": "user",
				"content": []any{
					map[string]any{"type": "input_text", "text": "Compare these UI states"},
					map[string]any{"type": "input_image", "image_url": makePNGDataURL(t)},
					map[string]any{"type": "input_image", "image_url": makeGIFDataURL(t)},
					map[string]any{"type": "input_image", "image_url": map[string]any{"url": makeWebPDataURL(), "detail": "high"}},
				},
			},
		},
	}
	status, sseBody := postResponses(t, dataSrv.URL, clientKey, multiImgReq)
	if status != http.StatusOK {
		t.Fatalf("multimodal /v1/responses status=%d body=%s", status, sseBody)
	}
	for _, want := range []string{
		"event: response.created",
		"event: response.in_progress",
		"event: response.reasoning_summary_text.delta",
		"event: response.output_text.delta",
		"done: all checks green",
		"event: response.completed",
	} {
		if !strings.Contains(sseBody, want) {
			t.Fatalf("SSE missing %q:\n%s", want, sseBody)
		}
	}
	wbCN.mu.Lock()
	lastChat := wbCN.chatBodies[len(wbCN.chatBodies)-1]
	wbCN.mu.Unlock()
	if lastChat["reasoning_effort"] != "none" {
		t.Fatalf("expected reasoning_effort=none on deepseek-v4.1-flash, got %v", lastChat["reasoning_effort"])
	}

	// 4. International workbuddy-ai/glm-5.3 must reject image input with 400 before hitting upstream!
	beforeAIChats := len(wbAI.chatBodies)
	glmImgReq := map[string]any{
		"model": "workbuddy-ai/glm-5.3",
		"input": []any{
			map[string]any{
				"type": "message",
				"role": "user",
				"content": []any{
					map[string]any{"type": "input_text", "text": "look"},
					map[string]any{"type": "input_image", "image_url": makePNGDataURL(t)},
				},
			},
		},
	}
	glmStatus, glmBody := postResponses(t, dataSrv.URL, clientKey, glmImgReq)
	if glmStatus != http.StatusBadRequest || !strings.Contains(glmBody, "model_does_not_support_images") {
		t.Fatalf("expected 400 model_does_not_support_images for workbuddy-ai/glm-5.3, got %d %s", glmStatus, glmBody)
	}
	if len(wbAI.chatBodies) != beforeAIChats {
		t.Fatal("text-only workbuddy-ai/glm-5.3 image request must not hit upstream")
	}

	// 5. Custom freeform `apply_patch` tool round-trip (`custom_tool_call` SSE deltas + `custom_tool_call_output` follow-up)!
	patchTurn1 := map[string]any{
		"model":  "workbuddy/deepseek-v4.1-flash",
		"stream": true,
		"tools": []any{
			map[string]any{
				"type":        "custom",
				"name":        "apply_patch",
				"description": "Patch files",
				"format": map[string]any{
					"type":       "grammar",
					"syntax":     "lark",
					"definition": "start: /.+/",
				},
			},
			map[string]any{
				"type":        "function",
				"name":        "exec_command",
				"description": "Run shell command",
				"parameters": map[string]any{
					"type":       "object",
					"properties": map[string]any{"cmd": map[string]any{"type": "string", "encrypted": false}},
					"required":   []string{"cmd"},
				},
			},
		},
		"input": "TRIGGER_APPLY_PATCH",
	}
	pStatus, pSSE := postResponses(t, dataSrv.URL, clientKey, patchTurn1)
	if pStatus != http.StatusOK {
		t.Fatalf("custom tool turn 1 status=%d body=%s", pStatus, pSSE)
	}
	for _, want := range []string{
		`"type":"custom_tool_call"`,
		`"name":"apply_patch"`,
		`event: response.custom_tool_call_input.delta`,
		`*** Begin Patch\n*** Add File: hello.txt\n`,
		`+hello world\n*** End Patch`,
		`event: response.custom_tool_call_input.done`,
	} {
		if !strings.Contains(pSSE, want) {
			t.Fatalf("custom_tool_call SSE missing %q:\n%s", want, pSSE)
		}
	}

	// Turn 2: feed back `custom_tool_call` + `custom_tool_call_output` AND trigger standard `function_call`!
	patchTurn2 := map[string]any{
		"model":  "workbuddy/deepseek-v4.1-flash",
		"stream": true,
		"tools":  patchTurn1["tools"],
		"input": []any{
			map[string]any{"type": "message", "role": "user", "content": "Create hello.txt then check go version"},
			map[string]any{
				"type":    "custom_tool_call",
				"call_id": "call_patch_1",
				"name":    "apply_patch",
				"input":   "*** Begin Patch\n*** Add File: hello.txt\n+hello world\n*** End Patch",
			},
			map[string]any{
				"type":    "custom_tool_call_output",
				"call_id": "call_patch_1",
				"output":  "Success. Updated 1 file: TRIGGER_EXEC_CMD",
			},
		},
	}
	t2Status, t2SSE := postResponses(t, dataSrv.URL, clientKey, patchTurn2)
	if t2Status != http.StatusOK || !strings.Contains(t2SSE, `"type":"function_call"`) || !strings.Contains(t2SSE, `response.function_call_arguments.delta`) {
		t.Fatalf("turn 2 function_call status=%d body=%s", t2Status, t2SSE)
	}

	// Turn 3: feed back `function_call` + `function_call_output` to final completion!
	turn3 := map[string]any{
		"model":  "workbuddy/deepseek-v4.1-flash",
		"stream": false,
		"tools":  patchTurn1["tools"],
		"input": []any{
			map[string]any{"type": "message", "role": "user", "content": "Check go version"},
			map[string]any{
				"type":      "function_call",
				"call_id":   "call_exec_1",
				"name":      "exec_command",
				"arguments": `{"cmd":"go version"}`,
			},
			map[string]any{
				"type":    "function_call_output",
				"call_id": "call_exec_1",
				"output":  "go version go1.24.0 windows/amd64",
			},
		},
	}
	t3Status, t3Body := postResponses(t, dataSrv.URL, clientKey, turn3)
	if t3Status != http.StatusOK || !strings.Contains(t3Body, "done: all checks green") {
		t.Fatalf("turn 3 completion status=%d body=%s", t3Status, t3Body)
	}

	// 6. Domestic `workbuddy/claude-sonnet-4-6` via `/v1/responses` -> `/v1/messages` with adaptive thinking!
	claudeReq := map[string]any{
		"model":     "workbuddy/claude-sonnet-4-6",
		"stream":    true,
		"reasoning": map[string]any{"effort": "max"},
		"input":     "Review architecture",
	}
	cStatus, cSSE := postResponses(t, dataSrv.URL, clientKey, claudeReq)
	if cStatus != http.StatusOK || !strings.Contains(cSSE, "claude deep thought") || !strings.Contains(cSSE, "claude response ok") {
		t.Fatalf("claude responses status=%d body=%s", cStatus, cSSE)
	}

	// 7. `codex-auto-review` automatic fallback to enabled model!
	arStatus, arBody := postResponses(t, dataSrv.URL, clientKey, map[string]any{
		"model": "codex-auto-review",
		"input": "Review diff",
	})
	if arStatus != http.StatusOK || !strings.Contains(arBody, `"model":"codex-auto-review"`) {
		t.Fatalf("codex-auto-review fallback failed: status=%d body=%s", arStatus, arBody)
	}

	// 8. Upstream `14018` -> 429 `insufficient_quota`, and `11140` -> long cooldown + routing group failover!
	wbCN.mu.Lock()
	wbCN.forceCode = 14018
	wbCN.mu.Unlock()
	qStatus, qBody := postResponses(t, dataSrv.URL, clientKey, map[string]any{
		"model": "workbuddy/glm-5.3",
		"input": "hello",
	})
	if qStatus != http.StatusTooManyRequests || !strings.Contains(qBody, "insufficient_quota") {
		t.Fatalf("expected 429 insufficient_quota on 14018, got %d %s", qStatus, qBody)
	}

	wbCN.mu.Lock()
	wbCN.forceCode = 11140
	wbCN.mu.Unlock()
	// Route through `group/coding`: primary (`workbuddy`) returns 11140 -> enters 6h cooldown -> automatically fails over to `workbuddy-ai`!
	failoverStatus, failoverBody := postResponses(t, dataSrv.URL, clientKey, map[string]any{
		"model": "group/coding",
		"input": "failover test",
	})
	if failoverStatus != http.StatusOK || !strings.Contains(failoverBody, "done: all checks green") {
		t.Fatalf("group/coding failover on 11140 failed: %d %s", failoverStatus, failoverBody)
	}
	cds := app.Manager().Cooldowns()
	foundLongCooldown := false
	for _, until := range cds {
		if time.Until(until) > 5*time.Hour {
			foundLongCooldown = true
		}
	}
	if !foundLongCooldown {
		t.Fatalf("expected >=6h cooldown after 11140, got %v", cds)
	}
}

func TestCodexModelsEndpointAndIsolatedConfigInjection(t *testing.T) {
	wbCN := newMockWorkBuddyServer(t)
	wbAI := newMockWorkBuddyServer(t)

	isolatedRoot := t.TempDir()
	codexHome := filepath.Join(isolatedRoot, "codex-sandbox")
	configPath := filepath.Join(codexHome, "config.toml")
	catalogPath := filepath.Join(codexHome, "agentmesh-models.json")

	// Seed an existing magpie-style config.toml inside the isolated sandbox to prove non-destructive injection & rollback!
	originalTOML := `# User comment preserved
model = "magpie/old-model"
model_provider = "magpie"

[projects."C:\\Work\\zenbot"]
trust_level = "trusted"

[mcp_servers.playwright]
command = "npx"

[model_providers.magpie]
name = "Magpie"
base_url = "http://127.0.0.1:3099/v1"
wire_api = "responses"
experimental_bearer_token = "magpie_existing_secret_token"
`
	if err := os.MkdirAll(codexHome, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, []byte(originalTOML), 0o600); err != nil {
		t.Fatal(err)
	}

	app, err := standalone.New(context.Background(), standalone.Config{
		DataDir:   filepath.Join(isolatedRoot, "data"),
		DataAddr:  "127.0.0.1:0",
		AdminAddr: "127.0.0.1:0",
		AgentEnv:  agentconfig.Env{Home: isolatedRoot, CodexHome: codexHome},
		Stdout:    io.Discard,
		Stderr:    io.Discard,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close(context.Background())

	adminSrv := httptest.NewServer(app.AdminHandler())
	defer adminSrv.Close()
	dataSrv := httptest.NewServer(app.DataHandler())
	defer dataSrv.Close()
	admin := newAdminClient(t, adminSrv.URL, app.AdminToken())
	fullKey := app.LocalKeyOnce()

	// Setup workbuddy (CN) and workbuddy-ai (Intl) + group/fast.
	for _, item := range []struct {
		slug, name, kind, url, key string
	}{
		{"workbuddy", "WorkBuddy", "workbuddy", wbCN.srv.URL, `{"source":"oauth","uid":"u1","access_token":"t1"}`},
		{"workbuddy-ai", "WorkBuddy AI", "workbuddy-ai", wbAI.srv.URL, "ck_ai_87654321"},
	} {
		raw := admin.must(http.MethodPost, "/admin/providers", map[string]any{
			"slug": item.slug, "name": item.name, "kind": item.kind, "base_url": item.url, "auth_type": "bearer", "api_key": item.key,
		}, http.StatusCreated)
		var p map[string]any
		_ = json.Unmarshal(raw, &p)
		pid, _ := p["id"].(string)
		admin.must(http.MethodPost, "/admin/providers/"+pid+"/discover", nil, http.StatusOK)
	}

	modelsRaw := admin.must(http.MethodGet, "/admin/models", nil, http.StatusOK)
	var models struct {
		Data []map[string]any `json:"data"`
	}
	_ = json.Unmarshal(modelsRaw, &models)
	var cnFlashID string
	for _, m := range models.Data {
		id, _ := m["id"].(string)
		pub, _ := m["public_id"].(string)
		admin.must(http.MethodPatch, "/admin/models/"+id, map[string]any{"enabled": true}, http.StatusOK)
		if pub == "workbuddy/deepseek-v4.1-flash" {
			cnFlashID = id
		}
	}
	admin.must(http.MethodPost, "/admin/routing-groups", map[string]any{
		"name":    "fast",
		"enabled": true,
		"members": []map[string]any{{"model_id": cnFlashID, "priority": 1, "weight": 1, "enabled": true}},
	}, http.StatusCreated)

	// Create a restricted ClientKey that only allows `workbuddy/deepseek-v4.1-flash`.
	scopedKeyRaw := admin.must(http.MethodPost, "/admin/client-keys", map[string]any{
		"name":            "zenbot-scoped",
		"model_allowlist": []string{"workbuddy/deepseek-v4.1-flash"},
	}, http.StatusCreated)
	var scopedCreated map[string]any
	_ = json.Unmarshal(scopedKeyRaw, &scopedCreated)
	scopedKey, _ := scopedCreated["plaintext_key"].(string)

	// 1. Verify GET /v1/codex/models?client_version=0.171.0-alpha.13.2 for fullKey vs scopedKey.
	req, _ := http.NewRequest(http.MethodGet, dataSrv.URL+"/v1/codex/models?client_version=0.171.0-alpha.13.2", nil)
	req.Header.Set("Authorization", "Bearer "+fullKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/codex/models status=%d body=%s", resp.StatusCode, body)
	}
	var cat struct {
		Models []struct {
			Slug            string   `json:"slug"`
			BaseInstr       string   `json:"base_instructions"`
			InputModalities []string `json:"input_modalities"`
			ShellType       string   `json:"shell_type"`
			ApplyPatch      string   `json:"apply_patch_tool_type"`
			EffectivePct    int      `json:"effective_context_window_percent"`
			AutoReview      string   `json:"auto_review_model_override"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &cat); err != nil {
		t.Fatal(err)
	}
	bySlug := map[string][]string{}
	for _, m := range cat.Models {
		bySlug[m.Slug] = m.InputModalities
		if m.BaseInstr == "" || m.ShellType != "unified_exec" || m.ApplyPatch != "freeform" || m.EffectivePct != 95 || m.AutoReview != m.Slug {
			t.Fatalf("invalid catalog entry %+v", m)
		}
	}
	if !slices.Equal(bySlug["workbuddy/glm-5.3"], []string{"text", "image"}) {
		t.Fatalf("domestic workbuddy/glm-5.3 modalities = %v", bySlug["workbuddy/glm-5.3"])
	}
	if !slices.Equal(bySlug["workbuddy-ai/glm-5.3"], []string{"text"}) {
		t.Fatalf("international workbuddy-ai/glm-5.3 modalities = %v, want [text]", bySlug["workbuddy-ai/glm-5.3"])
	}
	if _, ok := bySlug["group/fast"]; !ok {
		t.Fatalf("missing group/fast in /v1/codex/models: %v", bySlug)
	}

	// Restricted key must only see its allowlisted model!
	reqScoped, _ := http.NewRequest(http.MethodGet, dataSrv.URL+"/v1/codex/models", nil)
	reqScoped.Header.Set("Authorization", "Bearer "+scopedKey)
	respScoped, err := http.DefaultClient.Do(reqScoped)
	if err != nil {
		t.Fatal(err)
	}
	defer respScoped.Body.Close()
	scopedBody, _ := io.ReadAll(respScoped.Body)
	var scopedCat struct {
		Models []struct {
			Slug string `json:"slug"`
		} `json:"models"`
	}
	_ = json.Unmarshal(scopedBody, &scopedCat)
	if len(scopedCat.Models) != 1 || scopedCat.Models[0].Slug != "workbuddy/deepseek-v4.1-flash" {
		t.Fatalf("scoped key leaked unauthorized models: %s", scopedBody)
	}

	// 2. Test /admin/agents/codex preview (secret redaction), apply, and rollback in isolated CODEX_HOME!
	previewRaw := admin.must(http.MethodPost, "/admin/agents/codex/preview", map[string]any{
		"model":            "workbuddy/deepseek-v4.1-flash",
		"base_url":         dataSrv.URL,
		"api_key":          fullKey,
		"reasoning_effort": "high",
	}, http.StatusOK)
	if bytes.Contains(previewRaw, []byte(fullKey)) || bytes.Contains(previewRaw, []byte("magpie_existing_secret_token")) {
		t.Fatalf("codex preview leaked plaintext bearer token: %s", previewRaw)
	}
	if !bytes.Contains(previewRaw, []byte("{{REDACTED}}")) {
		t.Fatalf("codex preview missing {{REDACTED}}: %s", previewRaw)
	}

	applyRaw := admin.must(http.MethodPost, "/admin/agents/codex/apply", map[string]any{
		"model":            "workbuddy/deepseek-v4.1-flash",
		"base_url":         dataSrv.URL,
		"api_key":          fullKey,
		"reasoning_effort": "high",
		"confirm":          true,
	}, http.StatusOK)
	var applied struct {
		BackupID string `json:"backup_id"`
		Verified bool   `json:"verified"`
	}
	_ = json.Unmarshal(applyRaw, &applied)
	if !applied.Verified || applied.BackupID == "" {
		t.Fatalf("unexpected codex apply result: %s", applyRaw)
	}

	writtenTOML, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`# User comment preserved`,
		`model = "workbuddy/deepseek-v4.1-flash"`,
		`model_reasoning_effort = "high"`,
		`model_provider = "agentmesh"`,
		`model_catalog_json =`,
		`[projects."C:\\Work\\zenbot"]`,
		`[mcp_servers.playwright]`,
		`[model_providers.magpie]`,
		`[model_providers.agentmesh]`,
		`wire_api = "responses"`,
		`experimental_bearer_token = "` + fullKey + `"`,
	} {
		if !strings.Contains(string(writtenTOML), want) {
			t.Fatalf("written config.toml missing %q:\n%s", want, writtenTOML)
		}
	}
	writtenCatalog, err := os.ReadFile(catalogPath)
	if err != nil {
		t.Fatalf("expected agentmesh-models.json to be written: %v", err)
	}
	if !bytes.Contains(writtenCatalog, []byte(`"workbuddy/deepseek-v4.1-flash"`)) || !bytes.Contains(writtenCatalog, []byte(`"group/fast"`)) {
		t.Fatalf("agentmesh-models.json missing active catalog models: %s", writtenCatalog)
	}

	// Rollback must restore original config.toml byte-for-byte AND delete newly created agentmesh-models.json!
	admin.must(http.MethodPost, "/admin/agents/codex/rollback", map[string]any{
		"backup_id": applied.BackupID,
		"confirm":   true,
	}, http.StatusOK)
	restoredTOML, _ := os.ReadFile(configPath)
	if string(restoredTOML) != originalTOML {
		t.Fatalf("rollback mismatch:\n%s", restoredTOML)
	}
	if _, err := os.Stat(catalogPath); !os.IsNotExist(err) {
		t.Fatalf("expected agentmesh-models.json to be cleaned up on rollback, got %v", err)
	}

	// 3. A restricted Client Key must receive a restricted static Codex catalog too.
	scopedApplyRaw := admin.must(http.MethodPost, "/admin/agents/codex/apply", map[string]any{
		"model":            "workbuddy/deepseek-v4.1-flash",
		"base_url":         dataSrv.URL,
		"api_key":          scopedKey,
		"reasoning_effort": "high",
		"confirm":          true,
	}, http.StatusOK)
	var scopedApplied struct {
		BackupID string `json:"backup_id"`
		Verified bool   `json:"verified"`
	}
	_ = json.Unmarshal(scopedApplyRaw, &scopedApplied)
	if !scopedApplied.Verified || scopedApplied.BackupID == "" {
		t.Fatalf("unexpected restricted codex apply result: %s", scopedApplyRaw)
	}
	scopedCatalog, err := os.ReadFile(catalogPath)
	if err != nil {
		t.Fatalf("expected restricted agentmesh-models.json to be written: %v", err)
	}
	if !bytes.Contains(scopedCatalog, []byte(`"workbuddy/deepseek-v4.1-flash"`)) {
		t.Fatalf("restricted catalog missing allowlisted model: %s", scopedCatalog)
	}
	if bytes.Contains(scopedCatalog, []byte(`"group/fast"`)) || bytes.Contains(scopedCatalog, []byte(`"workbuddy/glm-5.3"`)) {
		t.Fatalf("restricted catalog leaked non-allowlisted models: %s", scopedCatalog)
	}
	admin.must(http.MethodPost, "/admin/agents/codex/rollback", map[string]any{
		"backup_id": scopedApplied.BackupID,
		"confirm":   true,
	}, http.StatusOK)
	restoredScopedTOML, _ := os.ReadFile(configPath)
	if string(restoredScopedTOML) != originalTOML {
		t.Fatalf("restricted apply rollback mismatch:\n%s", restoredScopedTOML)
	}
	if _, err := os.Stat(catalogPath); !os.IsNotExist(err) {
		t.Fatalf("expected restricted agentmesh-models.json to be cleaned up on rollback, got %v", err)
	}
}

func TestUsageQuotaCacheRateLimitAndTenantIsolation(t *testing.T) {
	wbCN := newMockWorkBuddyServer(t)
	isolatedRoot := t.TempDir()

	app, err := standalone.New(context.Background(), standalone.Config{
		DataDir:         filepath.Join(isolatedRoot, "data"),
		DataAddr:        "127.0.0.1:0",
		AdminAddr:       "127.0.0.1:0",
		DailyTokenLimit: 2_000_000,
		AgentEnv:        agentconfig.Env{Home: isolatedRoot, CodexHome: filepath.Join(isolatedRoot, "codex")},
		Stdout:          io.Discard,
		Stderr:          io.Discard,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close(context.Background())

	// Configure fast deterministic cache intervals for test (60s TTL, 150ms min refresh).
	app.Manager().SetQuotaCachePolicy(60*time.Second, 150*time.Millisecond)

	adminSrv := httptest.NewServer(app.AdminHandler())
	defer adminSrv.Close()
	dataSrv := httptest.NewServer(app.DataHandler())
	defer dataSrv.Close()
	admin := newAdminClient(t, adminSrv.URL, app.AdminToken())
	localKey := app.LocalKeyOnce()

	rawProv := admin.must(http.MethodPost, "/admin/providers", map[string]any{
		"slug":      "workbuddy",
		"name":      "WorkBuddy",
		"kind":      "workbuddy",
		"base_url":  wbCN.srv.URL,
		"auth_type": "bearer",
		"api_key":   `{"source":"oauth","uid":"uid_secret_do_not_leak","nickname":"QuotaTester","access_token":"tok_secret_do_not_leak"}`,
	}, http.StatusCreated)
	var prov map[string]any
	_ = json.Unmarshal(rawProv, &prov)
	provID, _ := prov["id"].(string)
	admin.must(http.MethodPost, "/admin/providers/"+provID+"/discover", nil, http.StatusOK)

	modelsRaw := admin.must(http.MethodGet, "/admin/models", nil, http.StatusOK)
	var models struct {
		Data []map[string]any `json:"data"`
	}
	_ = json.Unmarshal(modelsRaw, &models)
	for _, m := range models.Data {
		id, _ := m["id"].(string)
		admin.must(http.MethodPatch, "/admin/models/"+id, map[string]any{"enabled": true}, http.StatusOK)
	}

	// Generate token usage on `localKey` (50 prompt + 15 completion = 65 tokens).
	st, _ := postResponses(t, dataSrv.URL, localKey, map[string]any{
		"model": "workbuddy/deepseek-v4.1-flash",
		"input": "hello",
	})
	if st != http.StatusOK {
		t.Fatalf("seed usage request failed: %d", st)
	}

	// Create a second ClientKey blocked from WorkBuddy (`other/*` allowlist, daily_tokens: 50000).
	otherKeyRaw := admin.must(http.MethodPost, "/admin/client-keys", map[string]any{
		"name":            "other-tenant",
		"daily_tokens":    50000,
		"model_allowlist": []string{"other/*"},
	}, http.StatusCreated)
	var otherCreated map[string]any
	_ = json.Unmarshal(otherKeyRaw, &otherCreated)
	otherKey, _ := otherCreated["plaintext_key"].(string)

	// 1. First GET /v1/usage/quota hits upstream meter once and returns exact Contract 1.3 structure.
	q1 := getQuota(t, dataSrv.URL, localKey, false)
	if wbCN.meterHits.Load() != 1 {
		t.Fatalf("meterHits = %d, want 1", wbCN.meterHits.Load())
	}
	if !strings.Contains(q1, `"daily_token_used":65`) || !strings.Contains(q1, `"daily_token_limit":2000000`) || !strings.Contains(q1, `"remaining":379.5`) {
		t.Fatalf("unexpected quota payload: %s", q1)
	}
	for _, forbidden := range []string{"uid_secret_do_not_leak", "tok_secret_do_not_leak", provID} {
		if strings.Contains(q1, forbidden) {
			t.Fatalf("GET /v1/usage/quota leaked sensitive field %q: %s", forbidden, q1)
		}
	}

	// 2. Second GET /v1/usage/quota within 60s serves from cache (meterHits stays 1 even if upstream changed!).
	wbCN.mu.Lock()
	wbCN.usedCredits = 200.0
	wbCN.mu.Unlock()
	q2 := getQuota(t, dataSrv.URL, localKey, false)
	if wbCN.meterHits.Load() != 1 || !strings.Contains(q2, `"used":120.5`) {
		t.Fatalf("expected cached 120.5 credits, meterHits=%d body=%s", wbCN.meterHits.Load(), q2)
	}

	// 3. Immediate `?refresh=1` within minRefresh window (150ms) is rate-limited (still serves cache!).
	_ = getQuota(t, dataSrv.URL, localKey, true)
	if wbCN.meterHits.Load() != 1 {
		t.Fatalf("expected rate-limited refresh to keep meterHits=1, got %d", wbCN.meterHits.Load())
	}

	// 4. After minRefresh window elapses, `?refresh=1` refreshes from upstream!
	time.Sleep(180 * time.Millisecond)
	q3 := getQuota(t, dataSrv.URL, localKey, true)
	if wbCN.meterHits.Load() != 2 || !strings.Contains(q3, `"used":200`) || !strings.Contains(q3, `"remaining":300`) {
		t.Fatalf("expected refreshed 200 credits, meterHits=%d body=%s", wbCN.meterHits.Load(), q3)
	}

	// 5. Tenant isolation: `otherKey` sees 0 used tokens, 50000 limit, and 0 WorkBuddy providers!
	qOther := getQuota(t, dataSrv.URL, otherKey, false)
	if !strings.Contains(qOther, `"name":"other-tenant"`) || !strings.Contains(qOther, `"daily_token_used":0`) || !strings.Contains(qOther, `"daily_token_limit":50000`) || !strings.Contains(qOther, `"providers":[]`) {
		t.Fatalf("tenant isolation failed for otherKey: %s", qOther)
	}
}

func postResponses(t *testing.T, baseURL, key string, payload map[string]any) (int, string) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, baseURL+"/v1/responses", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func getQuota(t *testing.T, baseURL, key string, refresh bool) string {
	t.Helper()
	u := baseURL + "/v1/usage/quota"
	if refresh {
		u += "?refresh=1"
	}
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s status=%d body=%s", u, resp.StatusCode, body)
	}
	return string(body)
}

func TestS37AcceptanceResponseFailureSemantics(t *testing.T) {
	cases := []struct {
		name         string
		model        string
		upstreamSSE  string
		stream       bool
		wantStatus   int
		wantSubstr   []string
		forbidSubstr []string
	}{
		{
			name:         "truncated_claude_stream",
			model:        "claude-sonnet-4-6",
			upstreamSSE:  "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"partial\"}}\n\n",
			stream:       true,
			wantStatus:   http.StatusOK,
			wantSubstr:   []string{"event: response.failed", `"status":"failed"`},
			forbidSubstr: []string{"response.completed", `"status":"completed"`},
		},
		{
			name:         "truncated_claude_nonstream",
			model:        "claude-sonnet-4-6",
			upstreamSSE:  "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"partial\"}}\n\n",
			stream:       false,
			wantStatus:   http.StatusBadGateway,
			wantSubstr:   []string{`"error"`, `"provider_unavailable"`},
			forbidSubstr: []string{"event:", "response.completed"},
		},
		{
			name:         "output_limit_stream",
			model:        "deepseek-v4.1-flash",
			upstreamSSE:  "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"},\"finish_reason\":\"length\"}],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":16}}\n\ndata: [DONE]\n\n",
			stream:       true,
			wantStatus:   http.StatusOK,
			wantSubstr:   []string{"event: response.incomplete", `"status":"incomplete"`, `"reason":"max_output_tokens"`, `"output_tokens":16`},
			forbidSubstr: []string{"response.completed", `"status":"completed"`},
		},
		{
			name:         "output_limit_nonstream",
			model:        "deepseek-v4.1-flash",
			upstreamSSE:  "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"},\"finish_reason\":\"length\"}],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":16}}\n\ndata: [DONE]\n\n",
			stream:       false,
			wantStatus:   http.StatusOK,
			wantSubstr:   []string{`"status":"incomplete"`, `"reason":"max_output_tokens"`, `"output_tokens":16`},
			forbidSubstr: []string{`"status":"completed"`, "event:"},
		},
		{
			name:         "claude_max_tokens_stream",
			model:        "claude-sonnet-4-6",
			upstreamSSE:  "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":9}}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"cut\"}}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"max_tokens\"},\"usage\":{\"output_tokens\":20}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
			stream:       true,
			wantStatus:   http.StatusOK,
			wantSubstr:   []string{"event: response.incomplete", `"status":"incomplete"`, `"reason":"max_output_tokens"`, `"output_tokens":20`},
			forbidSubstr: []string{"response.completed"},
		},
		{
			name:         "nonstream_late_error_14018",
			model:        "deepseek-v4.1-flash",
			upstreamSSE:  "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\nevent: error\ndata: {\"code\":14018}\n\n",
			stream:       false,
			wantStatus:   http.StatusTooManyRequests,
			wantSubstr:   []string{`"insufficient_quota"`},
			forbidSubstr: []string{"event:", "response.completed", "response.failed"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, tc.upstreamSSE)
			}))
			defer upstream.Close()

			app := newApp(t, t.TempDir())
			defer app.Close(context.Background())
			key := app.LocalKeyOnce()

			prov, err := app.Manager().CreateProvider(context.Background(), standalone.ProviderInput{
				Slug:    "probe",
				Name:    "probe",
				Kind:    "workbuddy",
				BaseURL: upstream.URL,
				APIKey:  "ck_acceptance_fixture",
			})
			if err != nil {
				t.Fatal(err)
			}
			enabled := true
			if _, err := app.Manager().CreateModel(context.Background(), prov.ID, standalone.ModelInput{
				UpstreamID: tc.model,
				Enabled:    &enabled,
			}); err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(app.DataHandler())
			defer server.Close()

			status, body := postResponses(t, server.URL, key, map[string]any{
				"model":  "probe/" + tc.model,
				"input":  "hello",
				"stream": tc.stream,
			})
			if status != tc.wantStatus {
				t.Fatalf("status=%d want=%d body=%s", status, tc.wantStatus, body)
			}
			if !tc.stream && !json.Valid([]byte(body)) {
				t.Fatalf("non-stream response must be valid JSON, got: %s", body)
			}
			for _, sub := range tc.wantSubstr {
				if !strings.Contains(body, sub) {
					t.Fatalf("missing %q in body:\n%s", sub, body)
				}
			}
			for _, bad := range tc.forbidSubstr {
				if strings.Contains(body, bad) {
					t.Fatalf("forbidden %q found in body:\n%s", bad, body)
				}
			}
		})
	}
}

func TestS37AcceptanceRotationDuringRefresh(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var enteredOnce sync.Once
	var lastChatAuth atomic.Value

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/plugin/auth/token/refresh":
			enteredOnce.Do(func() { close(entered) })
			<-release
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"code":0,"data":{"accessToken":"old-refreshed-fixture","refreshToken":"old-renewed-fixture","expiresIn":3600}}`)
		case "/v2/chat/completions":
			authHeader := r.Header.Get("Authorization")
			if authHeader == "Bearer old-fixture" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			lastChatAuth.Store(authHeader)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":4,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	dir := t.TempDir()
	app := newApp(t, dir)
	defer app.Close(context.Background())

	oldCred, _ := workbuddy.EncodeCredentials(workbuddy.Credentials{
		Source:       "oauth",
		UID:          "fixture-old",
		AccessToken:  "old-fixture",
		RefreshToken: "refresh-fixture",
		ExpiresAtMs:  time.Now().Add(time.Hour).UnixMilli(),
	})
	prov, err := app.Manager().CreateProvider(context.Background(), standalone.ProviderInput{
		Slug:    "refresh",
		Name:    "refresh",
		Kind:    "workbuddy",
		BaseURL: upstream.URL,
		APIKey:  oldCred,
	})
	if err != nil {
		t.Fatal(err)
	}
	enabled := true
	if _, err := app.Manager().CreateModel(context.Background(), prov.ID, standalone.ModelInput{
		UpstreamID: "deepseek-v4.1-flash",
		Enabled:    &enabled,
	}); err != nil {
		t.Fatal(err)
	}
	key := app.LocalKeyOnce()
	server := httptest.NewServer(app.DataHandler())
	defer server.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		postResponses(t, server.URL, key, map[string]any{
			"model": "refresh/deepseek-v4.1-flash",
			"input": "hello",
		})
	}()

	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("refresh never started")
	}

	newCred, _ := workbuddy.EncodeCredentials(workbuddy.Credentials{
		Source:       "oauth",
		UID:          "fixture-new",
		AccessToken:  "new-admin-fixture",
		RefreshToken: "new-admin-refresh-fixture",
		ExpiresAtMs:  time.Now().Add(2 * time.Hour).UnixMilli(),
	})
	_, err = app.Manager().UpdateProvider(context.Background(), prov.ID, standalone.ProviderInput{APIKey: newCred})
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	<-done

	data, err := app.Manager().ListData(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cred := data.Credentials[prov.ID]
	keyring, err := secrets.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := keyring.Decrypt(cred.Ciphertext, cred.Nonce, cred.KeyID, fmt.Sprintf("%s/%s/%d", prov.ID, cred.ID, cred.Version))
	if err != nil {
		t.Fatal(err)
	}
	persisted, err := workbuddy.ParseCredentials(string(plain))
	if err != nil {
		t.Fatal(err)
	}
	if persisted.AccessToken != "new-admin-fixture" {
		t.Fatalf("late refresh overwrote administrator rotation: got %q, want new-admin-fixture", persisted.AccessToken)
	}

	// Subsequent requests must also use the newly rotated credential, never a stale in-memory token.
	st, _ := postResponses(t, server.URL, key, map[string]any{
		"model": "refresh/deepseek-v4.1-flash",
		"input": "after rotation",
	})
	if st != http.StatusOK || lastChatAuth.Load() != "Bearer new-admin-fixture" {
		t.Fatalf("subsequent chat used auth=%v status=%d", lastChatAuth.Load(), st)
	}
}

func TestS37AcceptanceQuotaAfterAccountRotation(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var enteredOnce sync.Once

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer old-fixture" {
			enteredOnce.Do(func() { close(entered) })
			<-release
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"code":0,"data":{"PlanName":"fixture-plan","Packages":[]}}`)
	}))
	defer upstream.Close()

	app := newApp(t, t.TempDir())
	defer app.Close(context.Background())

	oldCred, _ := workbuddy.EncodeCredentials(workbuddy.Credentials{
		Source:      "oauth",
		UID:         "old-fixture",
		Nickname:    "old-account-fixture",
		AccessToken: "old-fixture",
	})
	prov, err := app.Manager().CreateProvider(context.Background(), standalone.ProviderInput{
		Slug:    "quota",
		Name:    "quota",
		Kind:    "workbuddy",
		BaseURL: upstream.URL,
		APIKey:  oldCred,
	})
	if err != nil {
		t.Fatal(err)
	}

	keyID := app.Manager().Snapshot().Keys[0].ID
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = app.Manager().ClientQuota(context.Background(), keyID, false)
	}()

	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("billing never started")
	}

	newCred, _ := workbuddy.EncodeCredentials(workbuddy.Credentials{
		Source:      "oauth",
		UID:         "new-fixture",
		Nickname:    "new-account-fixture",
		AccessToken: "new-fixture",
	})
	_, err = app.Manager().UpdateProvider(context.Background(), prov.ID, standalone.ProviderInput{APIKey: newCred})
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	<-done

	quota, err := app.Manager().ClientQuota(context.Background(), keyID, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(quota.Providers) != 1 || !strings.Contains(quota.Providers[0].Account, "new-account-fixture") {
		t.Fatalf("old inflight billing overwrote invalidation; account=%q", quota.Providers[0].Account)
	}
}

func TestS37AcceptanceOldSnapshotCannotEraseCurrentCredentialCache(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"code":0,"data":{"accessToken":"refreshed-new-fixture","refreshToken":"rotated-new-fixture","expiresIn":3600}}`)
	}))
	defer upstream.Close()

	rt := workbuddy.NewRuntimeStore(nil)
	currentBase := workbuddy.Credentials{
		Source:       "oauth",
		UID:          "fixture-new",
		AccessToken:  "expired-new-fixture",
		RefreshToken: "new-refresh-fixture",
	}
	if _, err := rt.RefreshSingleflight(context.Background(), upstream.Client(), "provider-fixture", "credential-fixture", 2, 2, "workbuddy", upstream.URL, currentBase); err != nil {
		t.Fatal(err)
	}
	before := rt.Current("provider-fixture", "credential-fixture", 2, currentBase)
	if before.AccessToken != "refreshed-new-fixture" {
		t.Fatalf("refresh did not populate current cache: %q", before.AccessToken)
	}

	oldBase := workbuddy.Credentials{
		Source:       "oauth",
		UID:          "fixture-old",
		AccessToken:  "old-account-fixture",
		RefreshToken: "old-refresh-fixture",
		ExpiresAtMs:  time.Now().Add(2 * time.Hour).UnixMilli(),
	}
	gotOld := rt.Current("provider-fixture", "credential-fixture", 1, oldBase)
	if gotOld.AccessToken != "old-account-fixture" {
		t.Fatalf("stale caller should receive its own base credential, got %q", gotOld.AccessToken)
	}

	// Even if the stale caller also triggers a late refresh or account lookup,
	// it must never overwrite revision 2's cached token.
	_, _ = rt.RefreshSingleflight(context.Background(), upstream.Client(), "provider-fixture", "old-cred-id", 1, 1, "workbuddy", upstream.URL, oldBase)

	after := rt.Current("provider-fixture", "credential-fixture", 2, currentBase)
	if after.AccessToken != "refreshed-new-fixture" || after.RefreshToken != "rotated-new-fixture" {
		t.Fatalf("stale snapshot operation erased or overwrote current credential cache: %+v", after)
	}
}

func TestS37AcceptanceStaleSnapshotAfterRotationKeepsNewAccountHealthy(t *testing.T) {
	var newRefreshCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/plugin/auth/token/refresh" {
			if r.Header.Get("X-Refresh-Token") == "new-refresh-once-fixture" {
				if newRefreshCalls.Add(1) > 1 {
					// Simulate one-time refresh token rotation: reusing the old refresh token fails.
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"code":0,"data":{"accessToken":"new-valid-fixture","refreshToken":"new-rotated-fixture","expiresIn":3600}}`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"code":0,"data":{"accessToken":"old-late-fixture","refreshToken":"old-late-rotated","expiresIn":3600}}`)
			return
		}
		if r.Header.Get("Authorization") == "Bearer new-expired-fixture" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":1}}\n\ndata: [DONE]\n\n")
	}))
	defer upstream.Close()

	app := newApp(t, t.TempDir())
	defer app.Close(context.Background())
	// Expire recentRenew quickly so the test deterministically exercises s.states retention.
	app.Manager().SetWorkBuddyRecentRenewTTL(20 * time.Millisecond)

	oldCred, _ := workbuddy.EncodeCredentials(workbuddy.Credentials{
		Source:       "oauth",
		UID:          "fixture-old",
		AccessToken:  "old-fixture",
		RefreshToken: "old-refresh-fixture",
	})
	prov, err := app.Manager().CreateProvider(context.Background(), standalone.ProviderInput{
		Slug:    "late",
		Name:    "late",
		Kind:    "workbuddy",
		BaseURL: upstream.URL,
		APIKey:  oldCred,
	})
	if err != nil {
		t.Fatal(err)
	}
	enabled := true
	if _, err := app.Manager().CreateModel(context.Background(), prov.ID, standalone.ModelInput{
		UpstreamID: "deepseek-v4.1-flash",
		Enabled:    &enabled,
	}); err != nil {
		t.Fatal(err)
	}

	// Capture an Adapter from the pre-rotation Snapshot (revision 1).
	oldAdapter := app.Manager().Snapshot().Providers[0].Adapter

	// Rotate to a new account (revision 2) whose initial access token is expired
	// and whose refresh token is single-use.
	newCred, _ := workbuddy.EncodeCredentials(workbuddy.Credentials{
		Source:       "oauth",
		UID:          "fixture-new",
		AccessToken:  "new-expired-fixture",
		RefreshToken: "new-refresh-once-fixture",
		ExpiresAtMs:  time.Now().Add(-time.Hour).UnixMilli(),
	})
	if _, err := app.Manager().UpdateProvider(context.Background(), prov.ID, standalone.ProviderInput{APIKey: newCred}); err != nil {
		t.Fatal(err)
	}

	key := app.LocalKeyOnce()
	server := httptest.NewServer(app.DataHandler())
	defer server.Close()
	payload := map[string]any{"model": "late/deepseek-v4.1-flash", "input": "hello"}

	status, body := postResponses(t, server.URL, key, payload)
	if status != http.StatusOK {
		t.Fatalf("new account first refreshed call failed: status=%d body=%s", status, body)
	}

	// Wait past recentRenewTTL, then execute a delayed call on the old Snapshot's Adapter.
	time.Sleep(40 * time.Millisecond)
	if err := oldAdapter.Stream(context.Background(), provider.ChatRequest{
		Model:     "late/deepseek-v4.1-flash",
		Messages:  []provider.Message{{Role: "user", Content: "old delayed request"}},
		MaxTokens: 16,
	}, func(provider.Chunk) error { return nil }); err != nil {
		t.Fatal(err)
	}

	// Subsequent new-account requests must continue using the cached refreshed token (HTTP 200, zero extra refresh attempts).
	status, body = postResponses(t, server.URL, key, payload)
	if status != http.StatusOK || newRefreshCalls.Load() != 1 {
		t.Fatalf("stale adapter read broke healthy new-account requests: status=%d newRefreshCalls=%d body=%s", status, newRefreshCalls.Load(), body)
	}
}

func TestS37AcceptanceRejectedSnapshotMustPreserveActiveCredentials(t *testing.T) {
	var refreshCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/plugin/auth/token/refresh" {
			if refreshCalls.Add(1) > 1 {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"code":0,"data":{"accessToken":"fresh-fixture","refreshToken":"next-refresh-fixture","expiresIn":3600}}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer fresh-fixture" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":1}}\n\ndata: [DONE]\n\n")
	}))
	defer upstream.Close()

	dir := t.TempDir()
	app := newApp(t, dir)
	defer app.Close(context.Background())

	rawCredential, _ := workbuddy.EncodeCredentials(workbuddy.Credentials{
		Source:       "oauth",
		UID:          "fixture-user",
		AccessToken:  "expired-fixture",
		RefreshToken: "once-refresh-fixture",
		ExpiresAtMs:  time.Now().Add(-time.Hour).UnixMilli(),
	})
	prov, err := app.Manager().CreateProvider(context.Background(), standalone.ProviderInput{
		Slug:    "active",
		Name:    "active",
		Kind:    "workbuddy",
		BaseURL: upstream.URL,
		APIKey:  rawCredential,
	})
	if err != nil {
		t.Fatal(err)
	}
	enabled := true
	if _, err := app.Manager().CreateModel(context.Background(), prov.ID, standalone.ModelInput{
		UpstreamID: "deepseek-v4.1-flash",
		Enabled:    &enabled,
	}); err != nil {
		t.Fatal(err)
	}

	data, err := app.Manager().ListData(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	keyring, err := secrets.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}

	// 1. Direct BuildSnapshotWithRuntime candidate compilation must be side-effect-free.
	rt := workbuddy.NewRuntimeStore(nil)
	rt.SetRecentRenewTTL(0)
	active, err := standalone.BuildSnapshotWithRuntime(data, keyring, rt)
	if err != nil {
		t.Fatal(err)
	}
	req := provider.ChatRequest{
		Model:     "active/deepseek-v4.1-flash",
		Messages:  []provider.Message{{Role: "user", Content: "hello"}},
		MaxTokens: 16,
	}
	adapter := active.Providers[0].Adapter
	if err := adapter.Stream(context.Background(), req, func(provider.Chunk) error { return nil }); err != nil {
		t.Fatalf("active snapshot not healthy before rejected candidate: %v", err)
	}

	candidate := data
	candidate.Providers = append([]catalog.Provider(nil), data.Providers...)
	candidate.Providers[0].Revision++
	candidate.Providers = append(candidate.Providers, catalog.Provider{
		ID:       "bad-fixture",
		Slug:     "zz-bad",
		Name:     "bad",
		BaseURL:  "://invalid",
		Kind:     catalog.ProviderOpenAICompatible,
		AuthType: catalog.AuthNone,
		Enabled:  true,
		Revision: 1,
	})
	if _, err := standalone.BuildSnapshotWithRuntime(candidate, keyring, rt); err == nil {
		t.Fatal("bad candidate unexpectedly compiled")
	}
	if err := adapter.Stream(context.Background(), req, func(provider.Chunk) error { return nil }); err != nil {
		t.Fatalf("rejected candidate invalidated active snapshot credentials: error=%v refreshCalls=%d", err, refreshCalls.Load())
	}

	// 2. End-to-end Manager.mutate rollback path: inject an invalid provider row into SQLite,
	// attempt an UpdateProvider that increments Revision and fails candidate compilation,
	// and verify the live DataHandler continues serving HTTP 200 on the active Snapshot.
	refreshCalls.Store(0)
	app.Manager().SetWorkBuddyRecentRenewTTL(0)
	key := app.LocalKeyOnce()
	server := httptest.NewServer(app.DataHandler())
	defer server.Close()

	st1, body1 := postResponses(t, server.URL, key, map[string]any{
		"model": "active/deepseek-v4.1-flash",
		"input": "before failed mutate",
	})
	if st1 != http.StatusOK {
		t.Fatalf("initial live call failed: status=%d body=%s", st1, body1)
	}

	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := app.Store().DB.ExecContext(context.Background(),
		`INSERT INTO providers(id,slug,name,base_url,kind,auth_type,tls_insecure,enabled,revision,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		"prv_corrupt", "zz-corrupt", "corrupt", "://bad-url", catalog.ProviderOpenAICompatible, catalog.AuthNone, 0, 1, 1, nowStr, nowStr,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Manager().UpdateProvider(context.Background(), prov.ID, standalone.ProviderInput{Name: "active-renamed"}); err == nil {
		t.Fatal("expected UpdateProvider candidate compilation to fail due to corrupt peer provider")
	}

	st2, body2 := postResponses(t, server.URL, key, map[string]any{
		"model": "active/deepseek-v4.1-flash",
		"input": "after failed mutate",
	})
	if st2 != http.StatusOK || refreshCalls.Load() != 1 {
		t.Fatalf("failed mutate rollback broke active credentials: status=%d refreshCalls=%d body=%s", st2, refreshCalls.Load(), body2)
	}
}
