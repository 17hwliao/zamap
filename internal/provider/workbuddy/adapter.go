package workbuddy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"agentmesh/internal/provider"
	"agentmesh/internal/providerconfig"
	"agentmesh/internal/sse"
	"agentmesh/internal/telemetry"
)

const (
	defaultSystemPrompt = "You are a helpful assistant."
	smallTokenBudget    = 1024
)

type Config struct {
	ProviderID        string
	ProviderRevision  int
	CredentialID      string
	CredentialVersion int
	Site              string
	BaseURL           string
	RawCredential     string
	Models            map[string]string
	VisionModels      []string
	ToolModels        []string
	Runtime           *RuntimeStore
}

type Adapter struct {
	providerID        string
	providerRevision  int
	credentialID      string
	credentialVersion int
	site              string
	baseURL           string
	initialCred       Credentials
	client            *http.Client
	models            map[string]string
	visionModels      map[string]bool
	toolModels        map[string]bool
	runtime           *RuntimeStore
}

func New(cfg Config, client *http.Client) (*Adapter, error) {
	if !IsWorkBuddyKind(cfg.Site) {
		return nil, errors.New("invalid WorkBuddy site")
	}
	baseURL := strings.TrimSpace(cfg.BaseURL)
	if baseURL == "" {
		baseURL = DefaultEndpoint(cfg.Site)
	}
	normalizedBase, err := providerconfig.BaseURL(baseURL)
	if err != nil {
		return nil, errors.New("invalid WorkBuddy base URL")
	}
	cred, err := ParseCredentials(cfg.RawCredential)
	if err != nil {
		return nil, err
	}
	if err := ValidateSiteDomain(cfg.Site, cred.Domain); err != nil {
		return nil, err
	}
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second, Transport: telemetry.Transport{}}
	}
	copyClient := *client
	copyClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	models := make(map[string]string, len(cfg.Models))
	for alias, upstream := range cfg.Models {
		if strings.TrimSpace(alias) == "" || strings.TrimSpace(upstream) == "" {
			return nil, provider.ErrProtocol
		}
		models[alias] = upstream
	}
	vision := make(map[string]bool, len(cfg.VisionModels))
	for _, alias := range cfg.VisionModels {
		upstream := models[alias]
		if upstream == "" {
			return nil, provider.ErrProtocol
		}
		if !ForceTextOnly(cfg.Site, upstream) {
			vision[alias] = true
		}
	}
	tools := make(map[string]bool, len(cfg.ToolModels))
	for _, alias := range cfg.ToolModels {
		if models[alias] == "" {
			return nil, provider.ErrProtocol
		}
		tools[alias] = true
	}
	rt := cfg.Runtime
	if rt == nil {
		rt = NewRuntimeStore(nil)
	}
	return &Adapter{
		providerID:        cfg.ProviderID,
		providerRevision:  cfg.ProviderRevision,
		credentialID:      cfg.CredentialID,
		credentialVersion: cfg.CredentialVersion,
		site:              cfg.Site,
		baseURL:           normalizedBase,
		initialCred:       cred,
		client:            &copyClient,
		models:            models,
		visionModels:      vision,
		toolModels:        tools,
		runtime:           rt,
	}, nil
}

func (a *Adapter) Name() string { return a.site }

func (a *Adapter) SupportsImages(alias string) bool {
	upstream := a.models[alias]
	if ForceTextOnly(a.site, upstream) {
		return false
	}
	return a.visionModels[alias]
}

func (a *Adapter) SupportsTools(alias string) bool {
	return a.toolModels[alias]
}

func (a *Adapter) BillingModel(alias string) string {
	return a.models[alias]
}

func (a *Adapter) currentCredentials(ctx context.Context) Credentials {
	cred := a.runtime.Current(a.providerID, a.credentialID, a.providerRevision, a.initialCred)
	if cred.NeedsProactiveRefresh(time.Now()) {
		if refreshed, err := a.runtime.RefreshSingleflight(ctx, a.client, a.providerID, a.credentialID, a.providerRevision, a.credentialVersion, a.site, a.baseURL, cred); err == nil {
			cred = refreshed
		}
	}
	return a.runtime.EnsureAccountResolved(ctx, a.client, a.providerID, a.credentialID, a.providerRevision, a.site, a.baseURL, cred)
}

func (a *Adapter) Health(ctx context.Context) error {
	_, err := a.DiscoverModels(ctx)
	return err
}

// DiscoverModels queries GET <endpoint>/v3/config when supported and falls back
// to the site's built-in capability catalog, always enforcing site vision/effort
// rules.
func (a *Adapter) DiscoverModels(ctx context.Context) ([]ModelSpec, error) {
	cred := a.currentCredentials(ctx)
	if cred.Source == SourceKey && !strings.HasPrefix(cred.APIKey, "ck_") && !strings.HasPrefix(cred.APIKey, "pt_") {
		return BuiltInModels(a.site), nil
	}
	endpoint := ResolveEndpoint(a.site, a.baseURL, cred)
	doConfig := func(c Credentials) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/v3/config", nil)
		if err != nil {
			return nil, err
		}
		ApplyClientHeaders(req.Header, a.site, endpoint, c, false)
		return a.client.Do(req)
	}

	resp, err := doConfig(cred)
	if err != nil {
		return nil, provider.ErrUpstream
	}
	if resp.StatusCode == http.StatusUnauthorized && IsInvalidTokenResponse(resp.StatusCode, resp.Header) && cred.CanRefresh(time.Now()) {
		_ = resp.Body.Close()
		if refreshed, rErr := a.runtime.RefreshSingleflight(ctx, a.client, a.providerID, a.credentialID, a.providerRevision, a.credentialVersion, a.site, a.baseURL, cred); rErr == nil {
			cred = refreshed
			endpoint = ResolveEndpoint(a.site, a.baseURL, cred)
			resp, err = doConfig(cred)
			if err != nil {
				return nil, provider.ErrUpstream
			}
		} else {
			return nil, ClassifyError(http.StatusUnauthorized, nil, nil)
		}
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return BuiltInModels(a.site), nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, provider.ErrUpstream
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, ClassifyError(resp.StatusCode, resp.Header, body)
	}

	specs, ok := parseConfigModels(a.site, body)
	if !ok || len(specs) == 0 {
		return BuiltInModels(a.site), nil
	}
	return specs, nil
}

func parseConfigModels(site string, raw []byte) ([]ModelSpec, bool) {
	var env struct {
		Code any `json:"code"`
		Data struct {
			Models []struct {
				ID              string `json:"id"`
				Name            string `json:"name"`
				MaxInputTokens  int    `json:"maxInputTokens"`
				MaxOutputTokens int    `json:"maxOutputTokens"`
				SupportsImages  *bool  `json:"supportsImages"`
				OnlyReasoning   bool   `json:"onlyReasoning"`
				SupportsReason  bool   `json:"supportsReasoning"`
				Reasoning       *struct {
					SupportedEfforts   []string `json:"supportedEfforts"`
					DefaultEffort      string   `json:"defaultEffort"`
					Effort             string   `json:"effort"`
					CanDisableThinking *bool    `json:"canDisableThinking"`
				} `json:"reasoning"`
			} `json:"models"`
			Agents []struct {
				Name   string   `json:"name"`
				Models []string `json:"models"`
			} `json:"agents"`
		} `json:"data"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&env); err != nil || int(numberToInt64(env.Code)) != 0 {
		return nil, false
	}
	byID := map[string]int{}
	for idx, m := range env.Data.Models {
		if m.ID != "" {
			byID[m.ID] = idx
		}
	}
	var ordered []string
	seen := map[string]bool{}
	for _, ag := range env.Data.Agents {
		if ag.Name != "cli" {
			continue
		}
		for _, id := range ag.Models {
			if id != "" && !seen[id] {
				seen[id] = true
				ordered = append(ordered, id)
			}
		}
	}
	for _, m := range env.Data.Models {
		if strings.HasPrefix(m.ID, "custom:") && !seen[m.ID] {
			seen[m.ID] = true
			ordered = append(ordered, m.ID)
		}
	}
	if len(ordered) == 0 {
		for _, m := range env.Data.Models {
			if m.ID != "" && !seen[m.ID] {
				seen[m.ID] = true
				ordered = append(ordered, m.ID)
			}
		}
	}
	if len(ordered) == 0 {
		return nil, false
	}
	out := make([]ModelSpec, 0, len(ordered))
	for _, id := range ordered {
		fallback, _ := LookupModelSpec(site, id)
		spec := fallback
		spec.ID = id
		if idx, exists := byID[id]; exists {
			dm := env.Data.Models[idx]
			if dm.Name != "" {
				spec.DisplayName = dm.Name
			}
			if dm.MaxInputTokens > 0 {
				spec.ContextWindow = dm.MaxInputTokens
			}
			if dm.MaxOutputTokens > 0 {
				spec.MaxOutputTokens = dm.MaxOutputTokens
			}
			if dm.SupportsImages != nil {
				spec.Vision = *dm.SupportsImages
			}
			if dm.Reasoning != nil && len(dm.Reasoning.SupportedEfforts) > 0 {
				efforts := append([]string(nil), dm.Reasoning.SupportedEfforts...)
				canOff := (!dm.OnlyReasoning && (dm.Reasoning.CanDisableThinking == nil || *dm.Reasoning.CanDisableThinking)) || SupportsNoneEffort(id)
				if canOff && !containsStr(efforts, "none") {
					efforts = append([]string{"none"}, efforts...)
				}
				if UsesMessagesEndpoint(site, id) && !containsStr(efforts, "max") {
					efforts = append(efforts, "max")
				}
				spec.Efforts = efforts
				def := firstNonEmptyString(dm.Reasoning.DefaultEffort, dm.Reasoning.Effort)
				if def != "" && containsStr(efforts, def) {
					spec.DefaultEffort = def
				}
			} else if SupportsNoneEffort(id) && !containsStr(spec.Efforts, "none") {
				spec.Efforts = append([]string{"none"}, spec.Efforts...)
			}
		}
		if ForceTextOnly(site, id) {
			spec.Vision = false
		}
		spec.Tools = true
		out = append(out, spec)
	}
	return out, true
}

func (a *Adapter) Stream(ctx context.Context, input provider.ChatRequest, emit provider.Emit) error {
	if provider.ValidateChat(input) != nil {
		return provider.ErrProtocol
	}
	if !provider.Supports(a, input) {
		return provider.ErrUnsupportedInput
	}
	upstreamModel, ok := a.models[input.Model]
	if !ok || upstreamModel == "" {
		return provider.ErrProtocol
	}
	if ForceTextOnly(a.site, upstreamModel) && provider.HasImages(input.Messages) {
		return provider.ErrUnsupportedInput
	}

	cred := a.currentCredentials(ctx)
	if UsesMessagesEndpoint(a.site, upstreamModel) {
		return a.streamMessages(ctx, cred, upstreamModel, input, emit)
	}
	return a.streamChatCompletions(ctx, cred, upstreamModel, input, emit)
}

func (a *Adapter) streamChatCompletions(ctx context.Context, cred Credentials, upstreamModel string, input provider.ChatRequest, emit provider.Emit) error {
	payload, err := a.buildChatPayload(upstreamModel, input, false)
	if err != nil {
		return provider.ErrProtocol
	}
	resp, _, err := a.sendWithAuthAndChannelRetry(ctx, cred, "/v2/chat/completions", payload, input, func() ([]byte, bool) {
		moved, mErr := a.buildChatPayload(upstreamModel, input, true)
		if mErr != nil {
			return nil, false
		}
		return moved, true
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return a.consumeOpenAISSE(ctx, resp.Body, input, emit)
}

func (a *Adapter) buildChatPayload(upstreamModel string, input provider.ChatRequest, moveSystemToUser bool) ([]byte, error) {
	limit := input.MaxTokens
	spec, _ := LookupModelSpec(a.site, upstreamModel)
	if limit <= 0 {
		if spec.MaxOutputTokens > 0 {
			limit = min(spec.MaxOutputTokens, 16384)
		} else {
			limit = 4096
		}
	} else if spec.MaxOutputTokens > 0 && limit > spec.MaxOutputTokens {
		limit = spec.MaxOutputTokens
	}

	isKimiCallText := strings.HasPrefix(strings.ToLower(upstreamModel), "kimi-k3.1-pro")
	wireMsgs := make([]map[string]any, 0, len(input.Messages)+1)
	var systemParts []string

	for idx, m := range input.Messages {
		role := m.Role
		if role == "developer" {
			role = "system"
		}
		if moveSystemToUser && role == "system" && len(wireMsgs) == 0 {
			txt := strings.TrimSpace(SanitizePromptText(m.Text()))
			if txt != "" && txt != defaultSystemPrompt {
				systemParts = append(systemParts, txt)
			}
			continue
		}
		if moveSystemToUser && role == "system" {
			role = "user"
		}

		wm := map[string]any{"role": role}
		if m.Name != "" {
			wm["name"] = m.Name
		}
		if m.ToolCallID != "" {
			wm["tool_call_id"] = m.ToolCallID
		}
		if len(m.ToolCalls) > 0 {
			wm["tool_calls"] = m.ToolCalls
		}
		if role == "assistant" && m.Reasoning != "" {
			wm["reasoning"] = m.Reasoning
		}

		if m.Parts != nil {
			parts := make([]map[string]any, 0, len(m.Parts))
			for _, p := range m.Parts {
				switch p.Type {
				case "text":
					t := SanitizePromptText(p.Text)
					if t != "" || role != "system" {
						parts = append(parts, map[string]any{"type": "text", "text": t})
					}
				case "image_url":
					if p.ImageURL != nil {
						img := map[string]any{"url": p.ImageURL.URL}
						if p.ImageURL.Detail != "" && p.ImageURL.Detail != "original" {
							img["detail"] = p.ImageURL.Detail
						}
						parts = append(parts, map[string]any{"type": "image_url", "image_url": img})
					}
				}
			}
			if role == "system" && len(parts) == 0 {
				continue
			}
			wm["content"] = parts
		} else {
			txt := SanitizePromptText(m.Content)
			if role == "system" && strings.TrimSpace(txt) == "" {
				continue
			}
			if role == "assistant" && len(m.ToolCalls) > 0 && txt == "" {
				if isKimiCallText {
					wm["content"] = " "
				} else {
					wm["content"] = nil
				}
			} else {
				wm["content"] = txt
			}
		}
		_ = idx
		wireMsgs = append(wireMsgs, wm)
	}

	if moveSystemToUser && len(systemParts) > 0 {
		wrapped := "<instructions>\n" + strings.Join(systemParts, "\n\n") + "\n</instructions>"
		injected := false
		for _, wm := range wireMsgs {
			if wm["role"] != "user" {
				continue
			}
			switch cur := wm["content"].(type) {
			case string:
				wm["content"] = wrapped + "\n\n" + cur
			case []map[string]any:
				wm["content"] = append([]map[string]any{{"type": "text", "text": wrapped}}, cur...)
			default:
				wm["content"] = wrapped
			}
			injected = true
			break
		}
		if !injected {
			wireMsgs = append([]map[string]any{{"role": "user", "content": wrapped}}, wireMsgs...)
		}
	}

	if len(wireMsgs) == 0 || wireMsgs[0]["role"] != "system" {
		wireMsgs = append([]map[string]any{{"role": "system", "content": defaultSystemPrompt}}, wireMsgs...)
	}

	payload := map[string]any{
		"model":          upstreamModel,
		"messages":       wireMsgs,
		"stream":         true,
		"max_tokens":     limit,
		"stream_options": map[string]bool{"include_usage": true},
	}

	effort := strings.TrimSpace(input.ReasoningEffort)
	if effort == "" && limit > smallTokenBudget && spec.DefaultEffort != "" {
		effort = spec.DefaultEffort
	}
	if effort != "" {
		if effort == "none" && !SupportsNoneEffort(upstreamModel) && !containsStr(spec.Efforts, "none") {
			if containsStr(spec.Efforts, "low") {
				effort = "low"
			} else {
				effort = ""
			}
		}
		if effort != "" {
			payload["reasoning_effort"] = effort
		}
	}

	if input.Temperature != nil {
		payload["temperature"] = *input.Temperature
	}
	if len(input.Tools) > 0 {
		payload["tools"] = input.Tools
	}
	if len(input.ToolChoice) > 0 {
		payload["tool_choice"] = input.ToolChoice
	}
	if input.ParallelToolCalls != nil {
		payload["parallel_tool_calls"] = *input.ParallelToolCalls
	}
	if input.TopP != nil {
		payload["top_p"] = *input.TopP
	}
	if len(input.Stop) > 0 {
		payload["stop"] = input.Stop
	}
	if len(input.ResponseFormat) > 0 {
		payload["response_format"] = input.ResponseFormat
	}
	return json.Marshal(payload)
}

func (a *Adapter) streamMessages(ctx context.Context, cred Credentials, upstreamModel string, input provider.ChatRequest, emit provider.Emit) error {
	payload, err := a.buildMessagesPayload(upstreamModel, input)
	if err != nil {
		return provider.ErrProtocol
	}
	resp, _, err := a.sendWithAuthAndChannelRetry(ctx, cred, "/v1/messages", payload, input, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return a.consumeAnthropicSSE(ctx, resp.Body, input, emit)
}

func (a *Adapter) buildMessagesPayload(upstreamModel string, input provider.ChatRequest) ([]byte, error) {
	spec, _ := LookupModelSpec(a.site, upstreamModel)
	limit := input.MaxTokens
	if limit <= 0 {
		limit = 16384
	}
	if spec.MaxOutputTokens > 0 && limit > spec.MaxOutputTokens {
		limit = spec.MaxOutputTokens
	}

	var sysBlocks []map[string]any
	var msgs []map[string]any

	for _, m := range input.Messages {
		if m.Role == "system" || m.Role == "developer" {
			txt := strings.TrimSpace(SanitizePromptText(m.Text()))
			if txt != "" {
				sysBlocks = append(sysBlocks, map[string]any{"type": "text", "text": txt})
			}
			continue
		}
		if m.Role == "tool" {
			block := map[string]any{
				"type":        "tool_result",
				"tool_use_id": m.ToolCallID,
				"content":     m.Content,
			}
			if len(msgs) > 0 && msgs[len(msgs)-1]["role"] == "user" {
				if prevBlocks, ok := msgs[len(msgs)-1]["content"].([]map[string]any); ok {
					msgs[len(msgs)-1]["content"] = append(prevBlocks, block)
					continue
				}
			}
			msgs = append(msgs, map[string]any{"role": "user", "content": []map[string]any{block}})
			continue
		}

		var blocks []map[string]any
		if m.Parts != nil {
			for _, p := range m.Parts {
				switch p.Type {
				case "text":
					t := SanitizePromptText(p.Text)
					if t != "" {
						blocks = append(blocks, map[string]any{"type": "text", "text": t})
					}
				case "image_url":
					if p.ImageURL != nil {
						if imgBlock, ok := toAnthropicImageBlock(p.ImageURL.URL); ok {
							blocks = append(blocks, imgBlock)
						}
					}
				}
			}
		} else if txt := SanitizePromptText(m.Content); txt != "" {
			blocks = append(blocks, map[string]any{"type": "text", "text": txt})
		}

		for _, tc := range m.ToolCalls {
			var inputObj any = map[string]any{}
			_ = json.Unmarshal([]byte(tc.Function.Arguments), &inputObj)
			blocks = append(blocks, map[string]any{
				"type":  "tool_use",
				"id":    tc.ID,
				"name":  tc.Function.Name,
				"input": inputObj,
			})
		}
		if len(blocks) == 0 {
			blocks = []map[string]any{{"type": "text", "text": ""}}
		}
		msgs = append(msgs, map[string]any{"role": m.Role, "content": blocks})
	}

	msgs = StripUnsignedThinkingBlocks(msgs)

	payload := map[string]any{
		"model":      upstreamModel,
		"max_tokens": limit,
		"messages":   msgs,
		"stream":     true,
	}
	if len(sysBlocks) > 0 {
		payload["system"] = sysBlocks
	}
	if input.Temperature != nil {
		payload["temperature"] = *input.Temperature
	}
	if len(input.Tools) > 0 {
		tools := make([]map[string]any, 0, len(input.Tools))
		for _, t := range input.Tools {
			var schema any = map[string]any{"type": "object", "properties": map[string]any{}}
			_ = json.Unmarshal(t.Function.Parameters, &schema)
			tools = append(tools, map[string]any{
				"name":         t.Function.Name,
				"description":  t.Function.Description,
				"input_schema": schema,
			})
		}
		payload["tools"] = tools
	}

	effort := strings.ToLower(strings.TrimSpace(input.ReasoningEffort))
	if effort == "" && limit > smallTokenBudget && spec.DefaultEffort != "" {
		effort = spec.DefaultEffort
	}
	if effort != "" && effort != "none" && effort != "minimal" && limit > smallTokenBudget {
		mapped := effort
		if mapped == "ultra" {
			mapped = "max"
		}
		payload["thinking"] = map[string]any{"type": "adaptive"}
		payload["output_config"] = map[string]any{"effort": mapped}
	}
	return json.Marshal(payload)
}

func toAnthropicImageBlock(rawURL string) (map[string]any, bool) {
	if strings.HasPrefix(rawURL, "data:") {
		header, data, ok := strings.Cut(rawURL, ",")
		if !ok {
			return nil, false
		}
		mediaType := strings.TrimPrefix(header, "data:")
		mediaType = strings.TrimSuffix(mediaType, ";base64")
		if mediaType == "image/jpg" {
			mediaType = "image/jpeg"
		}
		return map[string]any{
			"type": "image",
			"source": map[string]any{
				"type":       "base64",
				"media_type": mediaType,
				"data":       data,
			},
		}, true
	}
	return map[string]any{
		"type": "image",
		"source": map[string]any{
			"type": "url",
			"url":  rawURL,
		},
	}, true
}

func (a *Adapter) sendWithAuthAndChannelRetry(
	ctx context.Context,
	cred Credentials,
	path string,
	body []byte,
	input provider.ChatRequest,
	channelFallback func() ([]byte, bool),
) (*http.Response, Credentials, error) {
	doPost := func(c Credentials, b []byte) (*http.Response, error) {
		endpoint := ResolveEndpoint(a.site, a.baseURL, c)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+path, bytes.NewReader(b))
		if err != nil {
			return nil, provider.ErrProtocol
		}
		req.Header.Set("Content-Type", "application/json")
		ApplyClientHeaders(req.Header, a.site, endpoint, c, true)
		ApplyCorrelationHeaders(req.Header, c, input)
		if path == "/v1/messages" {
			req.Header.Set("anthropic-version", "2023-06-01")
			req.Header.Set("Accept", "text/event-stream")
		}
		return a.client.Do(req)
	}

	resp, err := doPost(cred, body)
	if err != nil {
		if ctx.Err() != nil {
			return nil, cred, ctx.Err()
		}
		return nil, cred, provider.ErrUpstream
	}

	// Automatic singleflight token refresh + 1 retry on 401.
	if resp.StatusCode == http.StatusUnauthorized && IsInvalidTokenResponse(resp.StatusCode, resp.Header) && cred.CanRefresh(time.Now()) {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close()
		refreshed, rErr := a.runtime.RefreshSingleflight(ctx, a.client, a.providerID, a.credentialID, a.providerRevision, a.credentialVersion, a.site, a.baseURL, cred)
		if rErr != nil {
			return nil, cred, ClassifyError(http.StatusUnauthorized, resp.Header, errBody)
		}
		cred = refreshed
		resp, err = doPost(cred, body)
		if err != nil {
			if ctx.Err() != nil {
				return nil, cred, ctx.Err()
			}
			return nil, cred, provider.ErrUpstream
		}
	}

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp, cred, nil
	}

	errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	_ = resp.Body.Close()
	classified := ClassifyError(resp.StatusCode, resp.Header, errBody)

	// Retry once with system prompt moved to <instructions> in user message if
	// WorkBuddy's channel fingerprint check (11128) intercepted the system prompt.
	if classified.Code == "channel_prompt_intercepted" && channelFallback != nil {
		if fallbackBody, ok := channelFallback(); ok {
			resp2, err2 := doPost(cred, fallbackBody)
			if err2 != nil {
				if ctx.Err() != nil {
					return nil, cred, ctx.Err()
				}
				return nil, cred, provider.ErrUpstream
			}
			if resp2.StatusCode >= 200 && resp2.StatusCode < 300 {
				return resp2, cred, nil
			}
			errBody2, _ := io.ReadAll(io.LimitReader(resp2.Body, 256<<10))
			_ = resp2.Body.Close()
			return nil, cred, ClassifyError(resp2.StatusCode, resp2.Header, errBody2)
		}
	}

	return nil, cred, classified
}

func (a *Adapter) consumeOpenAISSE(ctx context.Context, body io.ReadCloser, input provider.ChatRequest, emit provider.Emit) error {
	reader := sse.NewReader(body)
	var toolStream provider.ToolStream
	if input.AgentMode {
		toolStream.MaxBytes = provider.MaxAgentToolBytes
		toolStream.MaxCalls = 64
	} else {
		toolStream.MaxCalls = 16
	}
	finishReason := ""
	finishEmitted := false
	usageSeen := false

	for {
		frame, err := reader.Next()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, sse.ErrLimit) {
				return provider.ErrProtocol
			}
			return provider.ErrUpstream
		}
		if frame.Type == "error" {
			return ClassifyError(http.StatusBadGateway, nil, []byte(frame.Data))
		}
		data := strings.TrimSpace(frame.Data)
		if data == "[DONE]" {
			if toolStream.Complete() != nil {
				return provider.ErrProtocol
			}
			if len(toolStream.Calls) > 0 && finishReason == "" {
				finishReason = "tool_calls"
			}
			if (len(toolStream.Calls) > 0) != (finishReason == "tool_calls") {
				return provider.ErrProtocol
			}
			return nil
		}

		var event struct {
			Code    any    `json:"code"`
			Msg     string `json:"msg"`
			Choices []struct {
				Delta struct {
					Content          string                   `json:"content"`
					ReasoningContent string                   `json:"reasoning_content"`
					Reasoning        string                   `json:"reasoning"`
					ToolCalls        []provider.ToolCallDelta `json:"tool_calls"`
				} `json:"delta"`
				FinishReason string `json:"finish_reason"`
			} `json:"choices"`
			Error json.RawMessage `json:"error"`
			Usage *struct {
				PromptTokens     *int `json:"prompt_tokens"`
				CompletionTokens *int `json:"completion_tokens"`
				CachedTokens     int  `json:"prompt_cache_hit_tokens"`
				PromptDetails    struct {
					CachedTokens int `json:"cached_tokens"`
				} `json:"prompt_tokens_details"`
			} `json:"usage"`
		}
		if err := json.Unmarshal([]byte(data), &event); err != nil {
			return provider.ErrUpstream
		}
		if (len(event.Error) > 0 && string(event.Error) != "null") || int(numberToInt64(event.Code)) != 0 {
			return ClassifyError(http.StatusBadGateway, nil, []byte(data))
		}

		for _, choice := range event.Choices {
			if choice.FinishReason != "" {
				finishReason = choice.FinishReason
			}
			if input.AgentMode {
				rDelta := choice.Delta.ReasoningContent
				if rDelta == "" {
					rDelta = choice.Delta.Reasoning
				}
				if rDelta != "" {
					if err := emit(provider.Chunk{ReasoningDelta: rDelta}); err != nil {
						return err
					}
				}
			}
			// WorkBuddy sends `"tool_calls": []` on ordinary text/reasoning deltas;
			// only non-empty tool_calls slices carry actual calls.
			if len(choice.Delta.ToolCalls) > 0 {
				if len(input.Tools) == 0 || toolStream.Add(choice.Delta.ToolCalls) != nil {
					return provider.ErrProtocol
				}
				if err := emit(provider.Chunk{ToolCalls: choice.Delta.ToolCalls}); err != nil {
					return err
				}
			}
			if choice.Delta.Content != "" {
				if err := emit(provider.Chunk{Delta: choice.Delta.Content}); err != nil {
					return err
				}
			}
		}

		if !finishEmitted && finishReason != "" && (len(input.Tools) > 0 || finishReason != "stop") {
			if finishReason == "tool_calls" && (len(toolStream.Calls) == 0 || toolStream.Complete() != nil) {
				return provider.ErrProtocol
			}
			if err := emit(provider.Chunk{FinishReason: finishReason}); err != nil {
				return err
			}
			finishEmitted = true
		}

		if event.Usage != nil && event.Usage.PromptTokens != nil && event.Usage.CompletionTokens != nil && !usageSeen {
			usageSeen = true
			cached := event.Usage.CachedTokens
			if event.Usage.PromptDetails.CachedTokens > cached {
				cached = event.Usage.PromptDetails.CachedTokens
			}
			if err := emit(provider.Chunk{Usage: &provider.Usage{
				InputTokens:       *event.Usage.PromptTokens,
				OutputTokens:      *event.Usage.CompletionTokens,
				CachedInputTokens: cached,
			}}); err != nil {
				return err
			}
		}
	}
}

func (a *Adapter) consumeAnthropicSSE(ctx context.Context, body io.ReadCloser, input provider.ChatRequest, emit provider.Emit) error {
	reader := sse.NewReader(body)
	var toolStream provider.ToolStream
	if input.AgentMode {
		toolStream.MaxBytes = provider.MaxAgentToolBytes
		toolStream.MaxCalls = 64
	}
	blockToToolIdx := map[int]int{}
	nextToolIdx := 0
	inputTokens := 0
	cachedTokens := 0
	cacheWriteTokens := 0
	outputTokens := 0
	finishReason := "stop"

	for {
		frame, err := reader.Next()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// A valid Anthropic SSE stream MUST terminate via `message_stop` (which
			// returns immediately below). Any EOF or read error before `message_stop`
			// indicates a truncated upstream stream and must fail with ErrProtocol.
			return provider.ErrProtocol
		}
		if frame.Type == "ping" {
			continue
		}
		data := strings.TrimSpace(frame.Data)
		if data == "" || data == "[DONE]" {
			continue
		}
		var ev map[string]any
		dec := json.NewDecoder(strings.NewReader(data))
		dec.UseNumber()
		if dec.Decode(&ev) != nil {
			return provider.ErrProtocol
		}
		evType := firstNonEmptyString(ev["type"], frame.Type)
		if evType == "ping" {
			continue
		}
		switch evType {
		case "error":
			return ClassifyError(http.StatusBadGateway, nil, []byte(data))
		case "message_start":
			if msg, ok := ev["message"].(map[string]any); ok {
				if u, ok := msg["usage"].(map[string]any); ok {
					in := int(numberToInt64(u["input_tokens"]))
					cacheRead := int(numberToInt64(u["cache_read_input_tokens"]))
					cacheCreate := int(numberToInt64(u["cache_creation_input_tokens"]))
					inputTokens = in + cacheRead + cacheCreate
					cachedTokens = cacheRead
					cacheWriteTokens = cacheCreate
					outputTokens = int(numberToInt64(u["output_tokens"]))
				}
			}
		case "content_block_start":
			blockIdx := int(numberToInt64(ev["index"]))
			cb, _ := ev["content_block"].(map[string]any)
			if cb != nil && cb["type"] == "tool_use" {
				tIdx := nextToolIdx
				nextToolIdx++
				blockToToolIdx[blockIdx] = tIdx
				callID := firstNonEmptyString(cb["id"])
				name := firstNonEmptyString(cb["name"])
				delta := []provider.ToolCallDelta{{
					Index:    tIdx,
					ID:       callID,
					Type:     "function",
					Function: provider.CallFunction{Name: name},
				}}
				if toolStream.Add(delta) != nil {
					return provider.ErrProtocol
				}
				if err := emit(provider.Chunk{ToolCalls: delta}); err != nil {
					return err
				}
			}
		case "content_block_delta":
			blockIdx := int(numberToInt64(ev["index"]))
			delta, _ := ev["delta"].(map[string]any)
			if delta == nil {
				continue
			}
			switch firstNonEmptyString(delta["type"]) {
			case "text_delta":
				if txt, _ := delta["text"].(string); txt != "" {
					if err := emit(provider.Chunk{Delta: txt}); err != nil {
						return err
					}
				}
			case "thinking_delta":
				if input.AgentMode {
					if th, _ := delta["thinking"].(string); th != "" {
						if err := emit(provider.Chunk{ReasoningDelta: th}); err != nil {
							return err
						}
					}
				}
			case "input_json_delta":
				if partial, _ := delta["partial_json"].(string); partial != "" {
					if tIdx, exists := blockToToolIdx[blockIdx]; exists {
						tcDelta := []provider.ToolCallDelta{{
							Index:    tIdx,
							Function: provider.CallFunction{Arguments: partial},
						}}
						if toolStream.Add(tcDelta) != nil {
							return provider.ErrProtocol
						}
						if err := emit(provider.Chunk{ToolCalls: tcDelta}); err != nil {
							return err
						}
					}
				}
			}
		case "message_delta":
			if d, ok := ev["delta"].(map[string]any); ok {
				switch firstNonEmptyString(d["stop_reason"]) {
				case "tool_use":
					finishReason = "tool_calls"
				case "max_tokens":
					finishReason = "length"
				case "refusal":
					finishReason = "content_filter"
				default:
					finishReason = "stop"
				}
			}
			if u, ok := ev["usage"].(map[string]any); ok {
				if out := int(numberToInt64(u["output_tokens"])); out > 0 {
					outputTokens = out
				}
			}
		case "message_stop":
			if len(toolStream.Calls) > 0 {
				if toolStream.Complete() != nil {
					return provider.ErrProtocol
				}
				finishReason = "tool_calls"
			}
			if finishReason != "stop" || len(input.Tools) > 0 {
				if err := emit(provider.Chunk{FinishReason: finishReason}); err != nil {
					return err
				}
			}
			if err := emit(provider.Chunk{Usage: &provider.Usage{
				InputTokens:           inputTokens,
				OutputTokens:          outputTokens,
				CachedInputTokens:     cachedTokens,
				CacheWriteInputTokens: cacheWriteTokens,
			}}); err != nil {
				return err
			}
			return nil
		}
	}
}

func containsStr(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}
