package workbuddy_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agentmesh/internal/provider"
	"agentmesh/internal/provider/workbuddy"
)

const tinyPNGDataURL = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGP4z8AAAAMBAQDJ/pLvAAAAAElFTkSuQmCC"

func TestEnterpriseDomainRoutingAndSiteValidation(t *testing.T) {
	cases := []struct {
		site   string
		cred   workbuddy.Credentials
		expect string
	}{
		{
			site:   workbuddy.SiteCN,
			cred:   workbuddy.Credentials{Source: workbuddy.SourceOAuth, Domain: "copilot.tencent.com"},
			expect: "https://copilot.tencent.com",
		},
		{
			site:   workbuddy.SiteCN,
			cred:   workbuddy.Credentials{Source: workbuddy.SourceOAuth, Domain: "acme.sso.copilot.tencent.com"},
			expect: "https://acme.sso.copilot.tencent.com",
		},
		{
			site:   workbuddy.SiteCN,
			cred:   workbuddy.Credentials{Source: workbuddy.SourceOAuth, Domain: "corp-a.copilot.qq.com"},
			expect: "https://corp-a.copilot.qq.com",
		},
		{
			site:   workbuddy.SiteCN,
			cred:   workbuddy.Credentials{Source: workbuddy.SourceOAuth, Domain: "bank.sso.codebuddy.cn"},
			expect: "https://bank.sso.codebuddy.cn",
		},
		{
			// Tencent iOA host must stay on copilot.tencent.com.
			site:   workbuddy.SiteCN,
			cred:   workbuddy.Credentials{Source: workbuddy.SourceOAuth, Domain: "tencent.sso.copilot.tencent.com"},
			expect: "https://copilot.tencent.com",
		},
		{
			site:   workbuddy.SiteCN,
			cred:   workbuddy.Credentials{Source: workbuddy.SourceOAuth, Domain: "tencent.sso.codebuddy.cn"},
			expect: "https://copilot.tencent.com",
		},
		{
			// API key mode always uses default endpoint even if domain is present.
			site:   workbuddy.SiteCN,
			cred:   workbuddy.Credentials{Source: workbuddy.SourceKey, Domain: "acme.sso.copilot.tencent.com"},
			expect: "https://copilot.tencent.com",
		},
		{
			site:   workbuddy.SiteAI,
			cred:   workbuddy.Credentials{Source: workbuddy.SourceOAuth, Domain: "www.workbuddy.ai"},
			expect: "https://www.workbuddy.ai",
		},
	}
	for _, tc := range cases {
		if got := workbuddy.EnterpriseEndpoint(tc.site, tc.cred); got != tc.expect {
			t.Fatalf("site=%s domain=%q endpoint=%q want %q", tc.site, tc.cred.Domain, got, tc.expect)
		}
	}

	if err := workbuddy.ValidateSiteDomain(workbuddy.SiteAI, "copilot.tencent.com"); err == nil {
		t.Fatal("expected site mismatch when CN domain is used on workbuddy-ai")
	}
	if err := workbuddy.ValidateSiteDomain(workbuddy.SiteCN, "www.workbuddy.ai"); err == nil {
		t.Fatal("expected site mismatch when AI domain is used on workbuddy")
	}
}

func TestDesktopAuthReadOnlyAndEncryptedRejection(t *testing.T) {
	tempDir := t.TempDir()
	cnPath := workbuddy.DesktopInfoPath(workbuddy.SiteCN, tempDir, tempDir)
	if err := os.MkdirAll(filepath.Dir(cnPath), 0o700); err != nil {
		t.Fatal(err)
	}
	rawPlain := `{
  "auth": {
    "accessToken": "wb_desktop_acc_secret",
    "refreshToken": "wb_desktop_ref_secret",
    "expiresAt": 4102444800000,
    "domain": "acme.sso.copilot.tencent.com",
    "tokenType": "Bearer"
  },
  "account": {
    "uid": "uid_secret_987654",
    "nickname": "DevUser",
    "enterpriseId": "ent_42",
    "enterpriseName": "AcmeCorp"
  }
}`
	if err := os.WriteFile(cnPath, []byte(rawPlain), 0o600); err != nil {
		t.Fatal(err)
	}
	beforeStat, err := os.Stat(cnPath)
	if err != nil {
		t.Fatal(err)
	}

	cred, err := workbuddy.ReadDesktopAuth(workbuddy.SiteCN, cnPath)
	if err != nil {
		t.Fatalf("ReadDesktopAuth failed: %v", err)
	}
	if cred.Source != workbuddy.SourceDesktop || cred.UID != "uid_secret_987654" || cred.EnterpriseID != "ent_42" {
		t.Fatalf("unexpected desktop credentials: %+v", cred)
	}
	if got := cred.DisplayAccount(); got != "DevUser · AcmeCorp" || strings.Contains(got, "uid_secret") {
		t.Fatalf("DisplayAccount leaked uid or wrong format: %q", got)
	}
	if got := cred.Mask(); strings.Contains(got, "wb_desktop_acc_secret") || strings.Contains(got, "uid_secret_987654") {
		t.Fatalf("Mask leaked secret: %q", got)
	}

	afterBytes, err := os.ReadFile(cnPath)
	if err != nil {
		t.Fatal(err)
	}
	afterStat, err := os.Stat(cnPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterBytes) != rawPlain || !afterStat.ModTime().Equal(beforeStat.ModTime()) {
		t.Fatal("desktop .info file was modified during read-only import")
	}

	// Sealed $wbEncrypted desktop files must be rejected cleanly.
	aiPath := workbuddy.DesktopInfoPath(workbuddy.SiteAI, tempDir, tempDir)
	if err := os.MkdirAll(filepath.Dir(aiPath), 0o700); err != nil {
		t.Fatal(err)
	}
	encryptedJSON := `{"auth":{"accessToken":{"$wbEncrypted":"deadbeef"}},"account":{"uid":"u1"}}`
	if err := os.WriteFile(aiPath, []byte(encryptedJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := workbuddy.ReadDesktopAuth(workbuddy.SiteAI, aiPath); err != workbuddy.ErrDesktopEncrypted {
		t.Fatalf("expected ErrDesktopEncrypted, got %v", err)
	}
}

func TestAPIKeyHeadersAndVisionMatrix(t *testing.T) {
	var seenHeaders http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenHeaders = r.Header.Clone()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"pong\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":2}}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	adAI, err := workbuddy.New(workbuddy.Config{
		ProviderID:    "prv_ai",
		Site:          workbuddy.SiteAI,
		BaseURL:       srv.URL,
		RawCredential: "ck_live_1234567890abcdef",
		Models:        map[string]string{"m_glm": "glm-5.3", "m_ds": "deepseek-v4.1-flash"},
		VisionModels:  []string{"m_glm", "m_ds"},
		ToolModels:    []string{"m_glm", "m_ds"},
	}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}

	// International workbuddy-ai glm-* must force Vision=false even if caller passed VisionModels!
	if adAI.SupportsImages("m_glm") {
		t.Fatal("workbuddy-ai glm-5.3 must force Vision=false")
	}
	if !adAI.SupportsImages("m_ds") {
		t.Fatal("deepseek-v4.1-flash should support images")
	}

	// Domestic workbuddy glm-* must keep Vision=true!
	adCN, err := workbuddy.New(workbuddy.Config{
		ProviderID:    "prv_cn",
		Site:          workbuddy.SiteCN,
		BaseURL:       srv.URL,
		RawCredential: "pt_test_9988776655443322",
		Models:        map[string]string{"m_glm": "glm-5.3"},
		VisionModels:  []string{"m_glm"},
	}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if !adCN.SupportsImages("m_glm") {
		t.Fatal("domestic workbuddy glm-5.3 should support images")
	}

	var out strings.Builder
	err = adAI.Stream(context.Background(), provider.ChatRequest{
		Model:     "m_ds",
		MaxTokens: 128,
		SessionID: "sess_abc",
		Messages:  []provider.Message{{Role: "user", Content: "ping"}},
	}, func(c provider.Chunk) error {
		out.WriteString(c.Delta)
		return nil
	})
	if err != nil || out.String() != "pong" {
		t.Fatalf("Stream err=%v out=%q", err, out.String())
	}

	if got := seenHeaders.Get("X-User-Id"); got != "anonymous_90abcdef" {
		t.Fatalf("X-User-Id = %q, want anonymous_90abcdef", got)
	}
	if got := seenHeaders.Get("Authorization"); got != "Bearer ck_live_1234567890abcdef" {
		t.Fatalf("Authorization = %q", got)
	}
	if got := seenHeaders.Get("X-API-Key"); got != "ck_live_1234567890abcdef" {
		t.Fatalf("X-API-Key = %q", got)
	}
	if got := seenHeaders.Get("X-Domain"); got != "" {
		t.Fatalf("API key mode must not send X-Domain, got %q", got)
	}
	if got := seenHeaders.Get("User-Agent"); got != "WorkBuddy/5.9.3 workbuddy-ai/5.9.3 CLI/2.165.0" {
		t.Fatalf("User-Agent = %q", got)
	}
	for k, want := range map[string]string{
		"X-Product":        "SaaS",
		"X-IDE-Type":       "WorkBuddy",
		"X-IDE-Name":       "WorkBuddy",
		"X-IDE-Version":    "5.9.3",
		"X-Agent-Intent":   "craft",
		"X-Agent-Purpose":  "conversation",
		"X-Agent-Type":     "main",
		"X-Agent-Runtime":  "local-agent",
		"X-Requested-With": "XMLHttpRequest",
	} {
		if got := seenHeaders.Get(k); got != want {
			t.Fatalf("header %s = %q, want %q", k, got, want)
		}
	}
	if seenHeaders.Get("X-Conversation-ID") == "" || seenHeaders.Get("X-Conversation-Request-ID") == "" || seenHeaders.Get("X-Conversation-Message-ID") == "" {
		t.Fatalf("missing correlation headers: %v", seenHeaders)
	}

	// API Key quota must return "credits unknown with an API key" without network error.
	q, err := adAI.FetchQuota(context.Background())
	if err != nil || q.Status != workbuddy.APIKeyUnknownCreditsNote {
		t.Fatalf("APIKey FetchQuota = %+v, err=%v", q, err)
	}
}

func TestSingleflightRefreshEnterpriseHeadersAndClaudeMessages(t *testing.T) {
	var refreshCount atomic.Int32
	var accountsCount atomic.Int32
	var seenAnthropicBody map[string]any
	var seenAnthropicHeaders http.Header
	var mu sync.Mutex

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/plugin/auth/token/refresh":
			refreshCount.Add(1)
			time.Sleep(30 * time.Millisecond)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"code":0,"data":{"accessToken":"fresh_access_token","refreshToken":"fresh_refresh_token","expiresIn":3600,"domain":"copilot.tencent.com"}}`)
		case "/v2/plugin/accounts":
			accountsCount.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"code":0,"data":{"accounts":[{"uid":"u_ent_1","nickname":"Alice","enterpriseId":"ent_900","enterpriseName":"TencentTest","type":"ultimate","lastLogin":true}]}}`)
		case "/v1/messages":
			if r.Header.Get("Authorization") != "Bearer fresh_access_token" {
				w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(w, `{"error":"expired"}`)
				return
			}
			raw, _ := io.ReadAll(r.Body)
			mu.Lock()
			_ = json.Unmarshal(raw, &seenAnthropicBody)
			seenAnthropicHeaders = r.Header.Clone()
			mu.Unlock()
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":20}}}\n\n")
			_, _ = io.WriteString(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"analyzing image...\"}}\n\n")
			_, _ = io.WriteString(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"text_delta\",\"text\":\"claude answer\"}}\n\n")
			_, _ = io.WriteString(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":8}}\n\n")
			_, _ = io.WriteString(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
		case "/v2/chat/completions":
			if r.Header.Get("Authorization") != "Bearer fresh_access_token" {
				w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(w, `{"error":"expired"}`)
				return
			}
			var reqBody map[string]any
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &reqBody)
			w.Header().Set("Content-Type", "text/event-stream")
			effortVal, _ := reqBody["reasoning_effort"].(string)
			_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"effort=%s\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":3}}\n\n", effortVal)
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var persisted atomic.Int32
	rt := workbuddy.NewRuntimeStore(func(_, _ string, _, _ int, updated workbuddy.Credentials) (int, bool) {
		if updated.AccessToken == "fresh_access_token" {
			persisted.Add(1)
		}
		return 2, true
	})

	oauthCred := `{"source":"oauth","access_token":"stale_access_token","refresh_token":"shared_refresh_token","expires_at_ms":4102444800000,"type":"ultimate"}`
	ad, err := workbuddy.New(workbuddy.Config{
		ProviderID:    "prv_wb_cn",
		Site:          workbuddy.SiteCN,
		BaseURL:       srv.URL,
		RawCredential: oauthCred,
		Models:        map[string]string{"m_claude": "claude-sonnet-4-6", "m_ds": "deepseek-v4.1-flash"},
		VisionModels:  []string{"m_claude", "m_ds"},
		ToolModels:    []string{"m_claude", "m_ds"},
		Runtime:       rt,
	}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}

	// Launch 4 concurrent streams with expired token -> singleflight must refresh only once!
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var got strings.Builder
			e := ad.Stream(context.Background(), provider.ChatRequest{
				Model:           "m_ds",
				MaxTokens:       1024,
				ReasoningEffort: "none",
				AgentMode:       true,
				Messages:        []provider.Message{{Role: "user", Content: "fast check"}},
			}, func(c provider.Chunk) error {
				got.WriteString(c.Delta)
				return nil
			})
			if e != nil {
				errs <- e
				return
			}
			if got.String() != "effort=none" {
				errs <- fmt.Errorf("unexpected ds output %q", got.String())
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatal(e)
	}
	if got := refreshCount.Load(); got != 1 {
		t.Fatalf("expected singleflight refresh count = 1, got %d", got)
	}
	if persisted.Load() == 0 {
		t.Fatal("expected refreshed OAuth credential callback to fire")
	}

	// Test domestic claude-* /v1/messages adaptive thinking, image block conversion, and prompt sanitization.
	var reasoning, answer strings.Builder
	err = ad.Stream(context.Background(), provider.ChatRequest{
		Model:           "m_claude",
		MaxTokens:       16000,
		ReasoningEffort: "high",
		AgentMode:       true,
		Messages: []provider.Message{
			{Role: "system", Content: "x-anthropic-billing-header: secret=1\nYou are Claude Code, Anthropic's official CLI for Claude.\nFollow repo rules."},
			{
				Role: "user",
				Parts: []provider.ContentPart{
					{Type: "text", Text: "Inspect this screenshot"},
					{Type: "image_url", ImageURL: &provider.ImageURL{URL: tinyPNGDataURL}},
				},
			},
		},
	}, func(c provider.Chunk) error {
		reasoning.WriteString(c.ReasoningDelta)
		answer.WriteString(c.Delta)
		return nil
	})
	if err != nil {
		t.Fatalf("claude /v1/messages stream failed: %v", err)
	}
	if reasoning.String() != "analyzing image..." || answer.String() != "claude answer" {
		t.Fatalf("unexpected claude stream reasoning=%q answer=%q", reasoning.String(), answer.String())
	}

	mu.Lock()
	defer mu.Unlock()
	if seenAnthropicHeaders.Get("X-Enterprise-Id") != "ent_900" || seenAnthropicHeaders.Get("X-Tenant-Id") != "ent_900" {
		t.Fatalf("enterprise headers missing: %v", seenAnthropicHeaders)
	}
	bodyJSON, _ := json.Marshal(seenAnthropicBody)
	if strings.Contains(string(bodyJSON), "x-anthropic-billing-header") || strings.Contains(string(bodyJSON), "official CLI for Claude") {
		t.Fatalf("prompt sanitization did not scrub flagged lines: %s", bodyJSON)
	}
	if !strings.Contains(string(bodyJSON), `"adaptive"`) || !strings.Contains(string(bodyJSON), `"effort":"high"`) {
		t.Fatalf("adaptive thinking not forwarded on /v1/messages: %s", bodyJSON)
	}
	if !strings.Contains(string(bodyJSON), `"media_type":"image/png"`) {
		t.Fatalf("base64 image block not converted for /v1/messages: %s", bodyJSON)
	}
}

func TestWorkBuddyErrorCodesAndChannel11128Fallback(t *testing.T) {
	// Verify ClassifyError mappings for 10085, 11140, 14018.
	err10085 := workbuddy.ClassifyError(403, nil, []byte(`{"code":10085,"msg":"illegal client request"}`))
	if provider.UpstreamCode(err10085) != "illegal_client_header" {
		t.Fatalf("10085 code = %q", provider.UpstreamCode(err10085))
	}
	err11140 := workbuddy.ClassifyError(403, nil, []byte(`{"code":11140,"msg":"restricted"}`))
	if provider.UpstreamCode(err11140) != "account_restricted" || provider.UpstreamCooldown(err11140) < 6*time.Hour {
		t.Fatalf("11140 classification = code:%q cooldown:%v", provider.UpstreamCode(err11140), provider.UpstreamCooldown(err11140))
	}
	err14018 := workbuddy.ClassifyError(400, nil, []byte(`{"code":14018,"msg":"package exhausted"}`))
	st14018, _ := provider.UpstreamStatus(err14018)
	if provider.UpstreamCode(err14018) != "insufficient_quota" || st14018 != http.StatusTooManyRequests {
		t.Fatalf("14018 classification = status:%d code:%q", st14018, provider.UpstreamCode(err14018))
	}

	// Verify 11128 automatic <instructions> fallback retry.
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		raw, _ := io.ReadAll(r.Body)
		if n == 1 {
			if !strings.Contains(string(raw), `"role":"system"`) {
				t.Errorf("first attempt expected system role")
			}
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"code":11128,"msg":"prompt intercepted"}`)
			return
		}
		var retryPayload struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(raw, &retryPayload)
		hasCustomSys := false
		hasInstrInUser := false
		for _, m := range retryPayload.Messages {
			if m.Role == "system" && strings.Contains(m.Content, "Keep answers short.") {
				hasCustomSys = true
			}
			if m.Role == "user" && strings.Contains(m.Content, "<instructions>\nKeep answers short.\n</instructions>") {
				hasInstrInUser = true
			}
		}
		if hasCustomSys || !hasInstrInUser {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"code":11128,"msg":"custom system prompt was not moved to user instructions"}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"recovered\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":6,\"completion_tokens\":2}}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	ad, err := workbuddy.New(workbuddy.Config{
		ProviderID:    "prv_11128",
		Site:          workbuddy.SiteCN,
		BaseURL:       srv.URL,
		RawCredential: "ck_test_11128000",
		Models:        map[string]string{"m": "glm-5.3"},
	}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	err = ad.Stream(context.Background(), provider.ChatRequest{
		Model:     "m",
		MaxTokens: 64,
		Messages: []provider.Message{
			{Role: "system", Content: "Keep answers short."},
			{Role: "user", Content: "hi"},
		},
	}, func(c provider.Chunk) error {
		text.WriteString(c.Delta)
		return nil
	})
	if err != nil || text.String() != "recovered" || calls.Load() != 2 {
		t.Fatalf("11128 retry err=%v text=%q calls=%d", err, text.String(), calls.Load())
	}
}

func TestEnsureAccountResolvedRetriesAfterLookupFailure(t *testing.T) {
	var accountsCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/plugin/accounts" {
			http.NotFound(w, r)
			return
		}
		if accountsCalls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"code":503,"msg":"temporarily unavailable"}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"code":0,"data":{"accounts":[{"uid":"u_ent_1","enterpriseId":"ent_900","enterpriseName":"TencentTest","type":"ultimate","lastLogin":true}]}}`)
	}))
	defer srv.Close()

	rt := workbuddy.NewRuntimeStore(nil)
	cred := workbuddy.Credentials{
		Source:       workbuddy.SourceOAuth,
		AccessToken:  "access-token",
		UID:          "u_ent_1",
		EnterpriseID: "ent_900",
	}

	first := rt.EnsureAccountResolved(context.Background(), srv.Client(), "prv_account_retry", "cred_1", 1, workbuddy.SiteCN, srv.URL, cred)
	if first.EnterpriseName != "" || accountsCalls.Load() != 1 {
		t.Fatalf("failed lookup must not be cached: cred=%+v calls=%d", first, accountsCalls.Load())
	}

	second := rt.EnsureAccountResolved(context.Background(), srv.Client(), "prv_account_retry", "cred_1", 1, workbuddy.SiteCN, srv.URL, cred)
	if second.EnterpriseName != "TencentTest" || accountsCalls.Load() != 2 {
		t.Fatalf("second lookup should resolve account: cred=%+v calls=%d", second, accountsCalls.Load())
	}

	third := rt.EnsureAccountResolved(context.Background(), srv.Client(), "prv_account_retry", "cred_1", 1, workbuddy.SiteCN, srv.URL, cred)
	if third.EnterpriseName != "TencentTest" || accountsCalls.Load() != 2 {
		t.Fatalf("successful lookup should be cached: cred=%+v calls=%d", third, accountsCalls.Load())
	}
}

func TestDiscoverModelsTreatsNetworkFailureAsFailure(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	baseURL := srv.URL
	srv.Close()

	cred := `{"source":"oauth","uid":"u_models","access_token":"access-token"}`
	ad, err := workbuddy.New(workbuddy.Config{
		ProviderID:    "prv_models_network",
		Site:          workbuddy.SiteCN,
		BaseURL:       baseURL,
		RawCredential: cred,
	}, http.DefaultClient)
	if err != nil {
		t.Fatal(err)
	}
	if models, err := ad.DiscoverModels(context.Background()); err == nil || len(models) != 0 {
		t.Fatalf("network failure must not be reported as a successful built-in catalog: models=%d err=%v", len(models), err)
	}
}

func TestDiscoverModelsKeepsBuiltInFallbackForUnsupportedConfig(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()

	cred := `{"source":"oauth","uid":"u_models","access_token":"access-token"}`
	ad, err := workbuddy.New(workbuddy.Config{
		ProviderID:    "prv_models_404",
		Site:          workbuddy.SiteCN,
		BaseURL:       srv.URL,
		RawCredential: cred,
	}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	models, err := ad.DiscoverModels(context.Background())
	if err != nil || len(models) != len(workbuddy.BuiltInModels(workbuddy.SiteCN)) {
		t.Fatalf("unsupported /v3/config should use built-in catalog: models=%d err=%v", len(models), err)
	}
}

func TestQuotaPersonalAndEnterpriseMeterParsing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/billing/meter/get-user-resource-summary":
			if r.Method == http.MethodGet {
				// Exercise 405 Method Not Allowed -> POST {} fallback!
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{
				"code": 0,
				"data": {
					"IsPaidUser": true,
					"SubscriptionPackageCode": "TCACA_code_002_AkiJS3ZHF5",
					"Packages": [
						{
							"PackageCode": "TCACA_code_002_AkiJS3ZHF5",
							"CycleTotalCapacity": 500,
							"CycleUsedCapacity": 120.5,
							"CycleRemainCapacity": 379.5,
							"CycleEndTime": "2026-12-01 08:00:00",
							"ExpiredTime": "2026-12-15 08:00:00"
						},
						{
							"PackageCode": "ADDON_PACK_01",
							"CycleTotalCapacity": 200,
							"CycleUsedCapacity": 50,
							"CycleRemainCapacity": 150,
							"ExpiredTime": "2027-01-01 08:00:00"
						}
					]
				}
			}`)
		case "/billing/meter/get-enterprise-user-usage":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{
				"code": 0,
				"data": {
					"limitNum": 2000,
					"credit": 350.25,
					"cycleResetTime": "2026-12-01 08:00:00"
				}
			}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// 1. Personal Pro account
	personalCred := `{"source":"oauth","uid":"u_priv_1","nickname":"Bob","access_token":"tok_bob"}`
	adPersonal, err := workbuddy.New(workbuddy.Config{
		ProviderID:    "prv_p",
		Site:          workbuddy.SiteCN,
		BaseURL:       srv.URL,
		RawCredential: personalCred,
	}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	qPersonal, err := adPersonal.FetchQuota(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if qPersonal.Account != "Bob · 个人版" || qPersonal.Plan != "Pro" || qPersonal.Status != "ok" || len(qPersonal.Windows) != 2 {
		t.Fatalf("unexpected personal quota: %+v", qPersonal)
	}
	if qPersonal.Windows[0].Name != "Credits" || qPersonal.Windows[0].Used != 120.5 || qPersonal.Windows[0].Remaining != 379.5 || qPersonal.Windows[0].ResetsAt != "2026-12-01T00:00:00Z" {
		t.Fatalf("unexpected Credits window: %+v", qPersonal.Windows[0])
	}
	if qPersonal.Windows[1].Name != "Extra credits" || qPersonal.Windows[1].Remaining != 150 {
		t.Fatalf("unexpected Extra credits window: %+v", qPersonal.Windows[1])
	}

	// 2. Enterprise account
	entCred := `{"source":"oauth","uid":"u_ent_99","nickname":"Carol","enterprise_id":"ent_88","enterprise_name":"MegaEnt","access_token":"tok_carol"}`
	adEnt, err := workbuddy.New(workbuddy.Config{
		ProviderID:    "prv_e",
		Site:          workbuddy.SiteCN,
		BaseURL:       srv.URL,
		RawCredential: entCred,
	}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	qEnt, err := adEnt.FetchQuota(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if qEnt.Account != "Carol · MegaEnt" || qEnt.Plan != "Enterprise" || len(qEnt.Windows) != 1 || qEnt.Windows[0].Remaining != 1649.75 {
		t.Fatalf("unexpected enterprise quota: %+v", qEnt)
	}

	rawCheck, _ := json.Marshal(qEnt)
	if strings.Contains(string(rawCheck), "u_ent_99") || strings.Contains(string(rawCheck), "tok_carol") {
		t.Fatalf("quota summary leaked uid or token: %s", rawCheck)
	}
	_ = base64.StdEncoding
}
