// Package gemini implements an upstream provider adapter for the Google Gemini
// Generative Language API (/v1beta/models/{model}:streamGenerateContent).
package gemini

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"agentmesh/internal/provider"
)

type Config struct {
	BaseURL      string
	APIKey       string
	Name         string
	Models       map[string]string
	NoAuth       bool
	VisionModels []string
	ToolModels   []string
}

type Adapter struct {
	name         string
	baseURL      string
	apiKey       string
	noAuth       bool
	models       map[string]string
	visionModels map[string]bool
	toolModels   map[string]bool
	client       *http.Client
}

func New(cfg Config, client *http.Client) (*Adapter, error) {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		return nil, errors.New("gemini base URL required")
	}
	if _, err := url.ParseRequestURI(base); err != nil {
		return nil, fmt.Errorf("invalid gemini base URL: %w", err)
	}
	if !cfg.NoAuth && strings.TrimSpace(cfg.APIKey) == "" {
		return nil, errors.New("gemini API key required")
	}
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	name := strings.TrimSpace(cfg.Name)
	if name == "" {
		name = "gemini"
	}
	models := make(map[string]string, len(cfg.Models))
	for k, v := range cfg.Models {
		models[k] = v
	}
	vision := make(map[string]bool, len(cfg.VisionModels))
	for _, m := range cfg.VisionModels {
		vision[m] = true
	}
	tools := make(map[string]bool, len(cfg.ToolModels))
	for _, m := range cfg.ToolModels {
		tools[m] = true
	}
	return &Adapter{
		name:         name,
		baseURL:      base,
		apiKey:       strings.TrimSpace(cfg.APIKey),
		noAuth:       cfg.NoAuth,
		models:       models,
		visionModels: vision,
		toolModels:   tools,
		client:       client,
	}, nil
}

func (a *Adapter) Name() string { return a.name }

func (a *Adapter) SupportsImages(model string) bool { return a.visionModels[model] }

func (a *Adapter) SupportsTools(model string) bool { return a.toolModels[model] }

func (a *Adapter) Health(ctx context.Context) error {
	endpoint := a.modelsEndpoint()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	if !a.noAuth && a.apiKey != "" {
		req.Header.Set("x-goog-api-key", a.apiKey)
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	return mapStatusError(resp.StatusCode)
}

func (a *Adapter) modelsEndpoint() string {
	if strings.HasSuffix(a.baseURL, "/v1beta") || strings.HasSuffix(a.baseURL, "/v1") {
		return a.baseURL + "/models"
	}
	return a.baseURL + "/v1beta/models"
}

func (a *Adapter) streamEndpoint(upstreamModel string) string {
	modelPath := strings.TrimPrefix(upstreamModel, "models/")
	if strings.HasSuffix(a.baseURL, "/v1beta") || strings.HasSuffix(a.baseURL, "/v1") {
		return fmt.Sprintf("%s/models/%s:streamGenerateContent?alt=sse", a.baseURL, url.PathEscape(modelPath))
	}
	return fmt.Sprintf("%s/v1beta/models/%s:streamGenerateContent?alt=sse", a.baseURL, url.PathEscape(modelPath))
}

func (a *Adapter) Stream(ctx context.Context, req provider.ChatRequest, emit provider.Emit) error {
	upstreamModel, ok := a.models[req.Model]
	if !ok {
		upstreamModel = req.Model
	}
	payload, err := buildGeminiRequest(req)
	if err != nil {
		return err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, a.streamEndpoint(upstreamModel), bytes.NewReader(body))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	if !a.noAuth && a.apiKey != "" {
		httpReq.Header.Set("x-goog-api-key", a.apiKey)
	}

	resp, err := a.client.Do(httpReq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return mapStatusError(resp.StatusCode)
	}

	return parseGeminiSSEStream(resp.Body, emit)
}

func mapStatusError(status int) error {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return &provider.UpstreamStatusError{Status: status, Code: "upstream_auth_failed"}
	case status == http.StatusTooManyRequests:
		return &provider.UpstreamStatusError{Status: status, Code: "upstream_rate_limited"}
	case status >= 500:
		return &provider.UpstreamStatusError{Status: status, Code: "upstream_unavailable"}
	default:
		return &provider.UpstreamStatusError{Status: status, Code: "upstream_protocol_error"}
	}
}

type apiRequest struct {
	SystemInstruction *apiContent          `json:"systemInstruction,omitempty"`
	Contents          []apiContent         `json:"contents"`
	Tools             []apiTool            `json:"tools,omitempty"`
	ToolConfig        *apiToolConfig       `json:"toolConfig,omitempty"`
	GenerationConfig  *apiGenerationConfig `json:"generationConfig,omitempty"`
}

type apiContent struct {
	Role  string    `json:"role,omitempty"`
	Parts []apiPart `json:"parts"`
}

type apiPart struct {
	Text             string               `json:"text,omitempty"`
	Thought          bool                 `json:"thought,omitempty"`
	InlineData       *apiInlineData       `json:"inlineData,omitempty"`
	FunctionCall     *apiFunctionCall     `json:"functionCall,omitempty"`
	FunctionResponse *apiFunctionResponse `json:"functionResponse,omitempty"`
}

type apiInlineData struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
}

type apiFunctionCall struct {
	ID   string         `json:"id,omitempty"`
	Name string         `json:"name"`
	Args map[string]any `json:"args,omitempty"`
}

type apiFunctionResponse struct {
	ID       string         `json:"id,omitempty"`
	Name     string         `json:"name"`
	Response map[string]any `json:"response"`
}

type apiTool struct {
	FunctionDeclarations []apiFunctionDeclaration `json:"functionDeclarations,omitempty"`
}

type apiFunctionDeclaration struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Parameters  any    `json:"parameters,omitempty"`
}

type apiToolConfig struct {
	FunctionCallingConfig *apiFunctionCallingConfig `json:"functionCallingConfig,omitempty"`
}

type apiFunctionCallingConfig struct {
	Mode                 string   `json:"mode,omitempty"`
	AllowedFunctionNames []string `json:"allowedFunctionNames,omitempty"`
}

type apiGenerationConfig struct {
	Temperature      *float64           `json:"temperature,omitempty"`
	TopP             *float64           `json:"topP,omitempty"`
	MaxOutputTokens  int                `json:"maxOutputTokens,omitempty"`
	StopSequences    []string           `json:"stopSequences,omitempty"`
	ResponseMimeType string             `json:"responseMimeType,omitempty"`
	ResponseSchema   any                `json:"responseSchema,omitempty"`
	ThinkingConfig   *apiThinkingConfig `json:"thinkingConfig,omitempty"`
}

type apiThinkingConfig struct {
	IncludeThoughts bool   `json:"includeThoughts,omitempty"`
	ThinkingBudget  int    `json:"thinkingBudget,omitempty"`
	ThinkingLevel   string `json:"thinkingLevel,omitempty"`
}

func buildGeminiRequest(req provider.ChatRequest) (apiRequest, error) {
	out := apiRequest{}
	var systemParts []apiPart
	callNames := map[string]string{}

	for _, msg := range req.Messages {
		role := strings.ToLower(strings.TrimSpace(msg.Role))
		switch role {
		case "system", "developer":
			if text := msg.Text(); strings.TrimSpace(text) != "" {
				systemParts = append(systemParts, apiPart{Text: text})
			}
		case "user":
			parts := buildUserParts(msg)
			if len(parts) > 0 {
				out.Contents = append(out.Contents, apiContent{Role: "user", Parts: parts})
			}
		case "assistant", "model":
			var parts []apiPart
			if strings.TrimSpace(msg.Reasoning) != "" {
				parts = append(parts, apiPart{Text: msg.Reasoning, Thought: true})
			}
			if text := msg.Text(); text != "" {
				parts = append(parts, apiPart{Text: text})
			}
			for _, tc := range msg.ToolCalls {
				callNames[tc.ID] = tc.Function.Name
				args := map[string]any{}
				if strings.TrimSpace(tc.Function.Arguments) != "" {
					_ = json.Unmarshal([]byte(tc.Function.Arguments), &args)
				}
				parts = append(parts, apiPart{
					FunctionCall: &apiFunctionCall{
						ID:   tc.ID,
						Name: tc.Function.Name,
						Args: args,
					},
				})
			}
			if len(parts) > 0 {
				out.Contents = append(out.Contents, apiContent{Role: "model", Parts: parts})
			}
		case "tool":
			name := strings.TrimSpace(msg.Name)
			if name == "" {
				name = callNames[msg.ToolCallID]
			}
			if name == "" {
				name = "tool"
			}
			respObj := map[string]any{}
			rawText := msg.Text()
			if err := json.Unmarshal([]byte(rawText), &respObj); err != nil {
				respObj = map[string]any{"output": rawText}
			}
			out.Contents = append(out.Contents, apiContent{
				Role: "user",
				Parts: []apiPart{{
					FunctionResponse: &apiFunctionResponse{
						ID:       msg.ToolCallID,
						Name:     name,
						Response: respObj,
					},
				}},
			})
		}
	}
	if len(systemParts) > 0 {
		out.SystemInstruction = &apiContent{Parts: systemParts}
	}

	if len(req.Tools) > 0 {
		decls := make([]apiFunctionDeclaration, 0, len(req.Tools))
		for _, t := range req.Tools {
			var params any
			if len(t.Function.Parameters) > 0 {
				_ = json.Unmarshal(t.Function.Parameters, &params)
			}
			decls = append(decls, apiFunctionDeclaration{
				Name:        t.Function.Name,
				Description: t.Function.Description,
				Parameters:  params,
			})
		}
		out.Tools = []apiTool{{FunctionDeclarations: decls}}
	}

	if len(req.ToolChoice) > 0 && string(req.ToolChoice) != "null" {
		var mode string
		if json.Unmarshal(req.ToolChoice, &mode) == nil {
			switch mode {
			case "auto":
				out.ToolConfig = &apiToolConfig{FunctionCallingConfig: &apiFunctionCallingConfig{Mode: "AUTO"}}
			case "none":
				out.ToolConfig = &apiToolConfig{FunctionCallingConfig: &apiFunctionCallingConfig{Mode: "NONE"}}
			case "required":
				out.ToolConfig = &apiToolConfig{FunctionCallingConfig: &apiFunctionCallingConfig{Mode: "ANY"}}
			}
		} else {
			var chosen struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			}
			if json.Unmarshal(req.ToolChoice, &chosen) == nil && chosen.Function.Name != "" {
				out.ToolConfig = &apiToolConfig{
					FunctionCallingConfig: &apiFunctionCallingConfig{
						Mode:                 "ANY",
						AllowedFunctionNames: []string{chosen.Function.Name},
					},
				}
			}
		}
	}

	cfg := &apiGenerationConfig{
		Temperature:     req.Temperature,
		TopP:            req.TopP,
		MaxOutputTokens: req.MaxTokens,
	}
	hasCfg := cfg.Temperature != nil || cfg.TopP != nil || cfg.MaxOutputTokens > 0
	if len(req.Stop) > 0 && string(req.Stop) != "null" {
		var one string
		var many []string
		if json.Unmarshal(req.Stop, &one) == nil && one != "" {
			cfg.StopSequences = []string{one}
			hasCfg = true
		} else if json.Unmarshal(req.Stop, &many) == nil && len(many) > 0 {
			cfg.StopSequences = many
			hasCfg = true
		}
	}
	if len(req.ResponseFormat) > 0 && string(req.ResponseFormat) != "null" {
		var rf struct {
			Type       string `json:"type"`
			JSONSchema *struct {
				Schema any `json:"schema"`
			} `json:"json_schema"`
		}
		if json.Unmarshal(req.ResponseFormat, &rf) == nil {
			if rf.Type == "json_object" {
				cfg.ResponseMimeType = "application/json"
				hasCfg = true
			} else if rf.Type == "json_schema" && rf.JSONSchema != nil {
				cfg.ResponseMimeType = "application/json"
				cfg.ResponseSchema = rf.JSONSchema.Schema
				hasCfg = true
			}
		}
	}
	if strings.TrimSpace(req.ReasoningEffort) != "" {
		cfg.ThinkingConfig = &apiThinkingConfig{
			IncludeThoughts: true,
			ThinkingLevel:   strings.ToUpper(strings.TrimSpace(req.ReasoningEffort)),
		}
		hasCfg = true
	}
	if hasCfg {
		out.GenerationConfig = cfg
	}
	return out, nil
}

func buildUserParts(msg provider.Message) []apiPart {
	if msg.Parts == nil {
		if msg.Content == "" {
			return nil
		}
		return []apiPart{{Text: msg.Content}}
	}
	var parts []apiPart
	for _, p := range msg.Parts {
		switch p.Type {
		case "text":
			if p.Text != "" {
				parts = append(parts, apiPart{Text: p.Text})
			}
		case "image_url":
			if p.ImageURL != nil {
				if mime, data, ok := parseDataURI(p.ImageURL.URL); ok {
					parts = append(parts, apiPart{InlineData: &apiInlineData{MimeType: mime, Data: data}})
				}
			}
		}
	}
	return parts
}

func parseDataURI(uri string) (mimeType, b64 string, ok bool) {
	if !strings.HasPrefix(uri, "data:") {
		return "", "", false
	}
	rest := strings.TrimPrefix(uri, "data:")
	comma := strings.IndexByte(rest, ',')
	if comma <= 0 {
		return "", "", false
	}
	meta := rest[:comma]
	data := rest[comma+1:]
	if !strings.HasSuffix(meta, ";base64") {
		return "", "", false
	}
	mimeType = strings.TrimSuffix(meta, ";base64")
	if _, err := base64.StdEncoding.DecodeString(data); err != nil {
		return "", "", false
	}
	return mimeType, data, true
}

type apiStreamResponse struct {
	Candidates []struct {
		Content struct {
			Parts []apiPart `json:"parts"`
		} `json:"content"`
		FinishReason string `json:"finishReason"`
	} `json:"candidates"`
	UsageMetadata *struct {
		PromptTokenCount        int `json:"promptTokenCount"`
		CandidatesTokenCount    int `json:"candidatesTokenCount"`
		CachedContentTokenCount int `json:"cachedContentTokenCount"`
	} `json:"usageMetadata"`
}

func parseGeminiSSEStream(r io.Reader, emit provider.Emit) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64<<10), 8<<20)
	toolIndex := 0
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		var frame apiStreamResponse
		if err := json.Unmarshal([]byte(data), &frame); err != nil {
			continue
		}
		var chunk provider.Chunk
		hasData := false
		if frame.UsageMetadata != nil {
			chunk.Usage = &provider.Usage{
				InputTokens:       frame.UsageMetadata.PromptTokenCount,
				OutputTokens:      frame.UsageMetadata.CandidatesTokenCount,
				CachedInputTokens: frame.UsageMetadata.CachedContentTokenCount,
			}
			hasData = true
		}
		if len(frame.Candidates) > 0 {
			cand := frame.Candidates[0]
			for _, part := range cand.Content.Parts {
				if part.Text != "" {
					if part.Thought {
						chunk.ReasoningDelta += part.Text
					} else {
						chunk.Delta += part.Text
					}
					hasData = true
				}
				if part.FunctionCall != nil {
					argsBytes, _ := json.Marshal(part.FunctionCall.Args)
					if len(argsBytes) == 0 || string(argsBytes) == "null" {
						argsBytes = []byte("{}")
					}
					callID := part.FunctionCall.ID
					if callID == "" {
						callID = fmt.Sprintf("call_gemini_%d", toolIndex)
					}
					chunk.ToolCalls = append(chunk.ToolCalls, provider.ToolCallDelta{
						Index: toolIndex,
						ID:    callID,
						Type:  "function",
						Function: provider.CallFunction{
							Name:      part.FunctionCall.Name,
							Arguments: string(argsBytes),
						},
					})
					toolIndex++
					hasData = true
				}
			}
			if cand.FinishReason != "" {
				chunk.FinishReason = mapGeminiFinishReason(cand.FinishReason, len(chunk.ToolCalls) > 0)
				hasData = true
			}
		}
		if hasData {
			if err := emit(chunk); err != nil {
				return err
			}
		}
	}
	return scanner.Err()
}

func mapGeminiFinishReason(reason string, hasToolCalls bool) string {
	if hasToolCalls {
		return "tool_calls"
	}
	switch strings.ToUpper(strings.TrimSpace(reason)) {
	case "STOP":
		return "stop"
	case "MAX_TOKENS":
		return "length"
	case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT":
		return "content_filter"
	default:
		return "stop"
	}
}
