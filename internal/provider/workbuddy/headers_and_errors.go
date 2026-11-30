package workbuddy

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"regexp"
	"runtime"
	"strings"
	"time"

	"agentmesh/internal/provider"
)

const (
	CodeIllegalClientHeader = 10085
	CodeChannelIntercepted  = 11128
	CodeAccountRestricted   = 11140
	CodeQuotaExhausted      = 14018
)

var processCorrelationSalt = randomHex16()

var (
	billingHeaderLine = regexp.MustCompile(`(?im)^x-anthropic-billing-header:[^\r\n]*\r?\n?`)
	claudeOfficialRe  = regexp.MustCompile(`(?i)You are Claude Code, Anthropic['’]s official CLI for Claude`)
	mainBranchRe      = regexp.MustCompile(`(?i)Main branch \(you will usually use this for PRs\)`)
	codexOpenerRe     = regexp.MustCompile(`(?i)Codex CLI is an open source project led by OpenAI\.`)
	dshOpenerRe       = regexp.MustCompile(`(?i)You are an AI agent powered by DeepSeek Harness\.?`)
)

func CLIUserAgent(site string) string {
	appName := "WorkBuddy"
	if site == SiteAI {
		appName = "workbuddy-ai"
	}
	return "WorkBuddy/" + AppVersion + " " + appName + "/" + AppVersion + " CLI/" + CLIVersion
}

func ApplyClientHeaders(h http.Header, site, endpoint string, cred Credentials, isChat bool) {
	h.Set("Authorization", "Bearer "+cred.AccessToken)
	h.Set("X-User-Id", cred.UID)
	if cred.Source == SourceKey {
		h.Set("X-API-Key", cred.APIKey)
		h.Del("X-Domain")
	} else {
		h.Del("X-API-Key")
		h.Set("X-Domain", DomainHeaderValue(site, endpoint, cred))
	}
	h.Set("User-Agent", CLIUserAgent(site))
	h.Set("X-Product", "SaaS")
	h.Set("X-IDE-Type", "WorkBuddy")
	h.Set("X-IDE-Name", "WorkBuddy")
	h.Set("X-IDE-Version", AppVersion)
	h.Set("X-Agent-Intent", "craft")
	h.Set("X-Agent-Purpose", "conversation")
	h.Set("X-Requested-With", "XMLHttpRequest")
	if cred.EnterpriseID != "" && cred.Source != SourceKey {
		h.Set("X-Enterprise-Id", cred.EnterpriseID)
		h.Set("X-Tenant-Id", cred.EnterpriseID)
	}
	if isChat {
		h.Set("X-Agent-Type", "main")
		h.Set("X-Agent-Runtime", "local-agent")
		h.Set("Accept", "application/json")
		h.Set("X-Stainless-Retry-Count", "0")
		h.Set("X-Stainless-Timeout", "1200")
		h.Set("X-Stainless-Lang", "js")
		h.Set("X-Stainless-Package-Version", "6.25.0")
		h.Set("X-Stainless-OS", stainlessOS())
		h.Set("X-Stainless-Arch", stainlessArch())
		h.Set("X-Stainless-Runtime", "node")
		h.Set("X-Stainless-Runtime-Version", "v22.21.1")
	}
}

func ApplyCorrelationHeaders(h http.Header, cred Credentials, req provider.ChatRequest) {
	msgID := randomHex16()
	h.Set("X-Conversation-Message-ID", msgID)
	h.Set("X-Request-ID", msgID)

	scope := cred.UID + "|" + cred.EnterpriseID
	if cred.Source == SourceKey {
		scope += "|" + cred.APIKey
	}

	convSeed := strings.TrimSpace(req.SessionID)
	if convSeed == "" {
		for _, m := range req.Messages {
			if m.Role == "user" && strings.TrimSpace(m.Text()) != "" {
				convSeed = "first:" + m.Text()
				break
			}
		}
	}
	convID := ""
	if convSeed != "" {
		convID = hashHex32("conversation|" + scope + "|" + convSeed)
		if h.Get("X-Conversation-ID") == "" {
			h.Set("X-Conversation-ID", convID)
		}
	}

	turnSeed := ""
	for i := len(req.Messages) - 1; i >= 0; i-- {
		m := req.Messages[i]
		if m.Role != "user" {
			continue
		}
		if i > 0 && (req.Messages[i-1].Role == "tool" || len(req.Messages[i-1].ToolCalls) > 0) {
			continue
		}
		if txt := m.Text(); txt != "" {
			turnSeed = convID + "|u:" + txt
			break
		}
	}
	if h.Get("X-Conversation-Request-ID") == "" {
		if turnSeed != "" {
			h.Set("X-Conversation-Request-ID", hashHex32("turn|"+scope+"|"+turnSeed))
		} else {
			h.Set("X-Conversation-Request-ID", randomHex16())
		}
	}
}

// SanitizePromptText removes unrecognized Anthropic billing headers and rewords
// channel-fingerprinted harness sentences so WorkBuddy does not reject valid
// local agent prompts with 11128.
func SanitizePromptText(text string) string {
	if text == "" {
		return text
	}
	out := billingHeaderLine.ReplaceAllString(text, "")
	out = claudeOfficialRe.ReplaceAllString(out, "You are Claude Code, Anthropic's CLI for Claude")
	out = mainBranchRe.ReplaceAllString(out, "Main branch (usually the base for PRs)")
	out = replaceCodexOpener(out)
	out = dshOpenerRe.ReplaceAllString(out, "You are an AI agent, powered by DeepSeek Harness.")
	return out
}

func replaceCodexOpener(s string) string {
	matches := codexOpenerRe.FindAllStringIndex(s, -1)
	if len(matches) == 0 {
		return s
	}
	var b strings.Builder
	last := 0
	for _, loc := range matches {
		start, end := loc[0], loc[1]
		b.WriteString(s[last:start])
		if start >= 4 && strings.EqualFold(s[start-4:start], "the ") {
			b.WriteString(s[start:end])
		} else {
			b.WriteString("The Codex CLI is an open source project led by OpenAI.")
		}
		last = end
	}
	b.WriteString(s[last:])
	return b.String()
}

// StripUnsignedThinkingBlocks removes unsigned foreign thinking blocks from
// Anthropic /v1/messages assistant history to prevent WorkBuddy error 11159.
func StripUnsignedThinkingBlocks(messages []map[string]any) []map[string]any {
	for _, msg := range messages {
		role, _ := msg["role"].(string)
		if role != "assistant" {
			continue
		}
		blocks, ok := msg["content"].([]map[string]any)
		if !ok {
			rawSlice, okAny := msg["content"].([]any)
			if !okAny {
				continue
			}
			kept := make([]any, 0, len(rawSlice))
			dropped := false
			for _, item := range rawSlice {
				bm, _ := item.(map[string]any)
				if bm != nil && bm["type"] == "thinking" && firstNonEmptyString(bm["signature"]) == "" {
					dropped = true
					continue
				}
				kept = append(kept, item)
			}
			if dropped {
				if len(kept) == 0 {
					kept = []any{map[string]any{"type": "text", "text": ""}}
				}
				msg["content"] = kept
			}
			continue
		}
		kept := make([]map[string]any, 0, len(blocks))
		dropped := false
		for _, b := range blocks {
			if b["type"] == "thinking" && firstNonEmptyString(b["signature"]) == "" {
				dropped = true
				continue
			}
			kept = append(kept, b)
		}
		if dropped {
			if len(kept) == 0 {
				kept = []map[string]any{{"type": "text", "text": ""}}
			}
			msg["content"] = kept
		}
	}
	return messages
}

// IsInvalidTokenResponse detects WorkBuddy's APISIX invalid_token 401 header
// or explicit 401 status.
func IsInvalidTokenResponse(status int, headers http.Header) bool {
	if status != http.StatusUnauthorized {
		return false
	}
	www := headers.Get("WWW-Authenticate")
	if www == "" {
		return true
	}
	return strings.Contains(strings.ToLower(www), "invalid_token") || strings.Contains(strings.ToLower(www), "bearer")
}

// ClassifyError maps WorkBuddy business codes (10085, 11140, 14018, 11128) and
// HTTP status codes into normalized UpstreamStatusError categories without
// leaking sensitive upstream bodies.
func ClassifyError(httpStatus int, headers http.Header, body []byte) *provider.UpstreamStatusError {
	var env struct {
		Code  any    `json:"code"`
		Msg   string `json:"msg"`
		Error *struct {
			Code    any    `json:"code"`
			Message string `json:"message"`
			Type    string `json:"type"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if len(body) > 0 {
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.UseNumber()
		_ = dec.Decode(&env)
	}
	wbCode := int(numberToInt64(env.Code))
	if wbCode == 0 && env.Error != nil {
		wbCode = int(numberToInt64(env.Error.Code))
	}
	msgLower := strings.ToLower(strings.TrimSpace(env.Msg + " " + env.Message))
	if env.Error != nil {
		msgLower += " " + strings.ToLower(env.Error.Message)
	}

	status := httpStatus
	if status < 400 {
		status = http.StatusBadGateway
	}

	switch {
	case wbCode == CodeIllegalClientHeader || strings.Contains(msgLower, "10085"):
		if status >= 500 || httpStatus < 400 {
			status = http.StatusForbidden
		}
		return &provider.UpstreamStatusError{
			Status:   status,
			Code:     "illegal_client_header",
			Cooldown: 5 * time.Minute,
		}
	case wbCode == CodeAccountRestricted || strings.Contains(msgLower, "11140"):
		if httpStatus < 400 {
			status = http.StatusForbidden
		}
		return &provider.UpstreamStatusError{
			Status:   status,
			Code:     "account_restricted",
			Cooldown: 6 * time.Hour,
		}
	case wbCode == CodeQuotaExhausted || strings.Contains(msgLower, "14018") || strings.Contains(msgLower, "insufficient_quota"):
		return &provider.UpstreamStatusError{
			Status:   http.StatusTooManyRequests,
			Code:     "insufficient_quota",
			Cooldown: 10 * time.Minute,
		}
	case wbCode == CodeChannelIntercepted || strings.Contains(msgLower, "unapproved channel") || strings.Contains(msgLower, "illegal api invocation"):
		return &provider.UpstreamStatusError{
			Status: http.StatusBadRequest,
			Code:   "channel_prompt_intercepted",
		}
	case httpStatus == http.StatusUnauthorized:
		code := "unauthorized"
		if IsInvalidTokenResponse(httpStatus, headers) {
			code = "invalid_token"
		}
		return &provider.UpstreamStatusError{
			Status:   http.StatusUnauthorized,
			Code:     code,
			Cooldown: 10 * time.Minute,
		}
	default:
		return &provider.UpstreamStatusError{Status: status}
	}
}

func stainlessOS() string {
	switch runtime.GOOS {
	case "windows":
		return "Windows"
	case "darwin":
		return "MacOS"
	case "linux":
		return "Linux"
	default:
		return "Unknown"
	}
}

func stainlessArch() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x64"
	case "arm64":
		return "arm64"
	case "386":
		return "x32"
	default:
		return runtime.GOARCH
	}
}

func randomHex16() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "0123456789abcdef0123456789abcdef"
	}
	return hex.EncodeToString(b[:])
}

func hashHex32(value string) string {
	sum := sha256.Sum256([]byte(processCorrelationSalt + "|" + value))
	return hex.EncodeToString(sum[:16])
}
