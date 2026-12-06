package standalone

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"agentmesh/internal/auth"
	"agentmesh/internal/catalog"
	"agentmesh/internal/provider"
)

type geminiGenerateRequest struct {
	Contents          []geminiContent         `json:"contents"`
	SystemInstruction *geminiContent          `json:"systemInstruction,omitempty"`
	Tools             []geminiTool            `json:"tools,omitempty"`
	ToolConfig        *geminiToolConfig       `json:"toolConfig,omitempty"`
	GenerationConfig  *geminiGenerationConfig `json:"generationConfig,omitempty"`
}

type geminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []geminiPart `json:"parts"`
}

type geminiPart struct {
	Text             string                  `json:"text,omitempty"`
	Thought          bool                    `json:"thought,omitempty"`
	InlineData       *geminiInlineData       `json:"inlineData,omitempty"`
	FunctionCall     *geminiFunctionCall     `json:"functionCall,omitempty"`
	FunctionResponse *geminiFunctionResponse `json:"functionResponse,omitempty"`
}

type geminiInlineData struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
}

type geminiFunctionCall struct {
	ID   string         `json:"id,omitempty"`
	Name string         `json:"name"`
	Args map[string]any `json:"args,omitempty"`
}

type geminiFunctionResponse struct {
	ID       string         `json:"id,omitempty"`
	Name     string         `json:"name"`
	Response map[string]any `json:"response"`
}

type geminiTool struct {
	FunctionDeclarations []geminiFunctionDeclaration `json:"functionDeclarations,omitempty"`
}

type geminiFunctionDeclaration struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type geminiToolConfig struct {
	FunctionCallingConfig *struct {
		Mode                 string   `json:"mode,omitempty"`
		AllowedFunctionNames []string `json:"allowedFunctionNames,omitempty"`
	} `json:"functionCallingConfig,omitempty"`
}

type geminiGenerationConfig struct {
	Temperature      *float64        `json:"temperature,omitempty"`
	TopP             *float64        `json:"topP,omitempty"`
	MaxOutputTokens  int             `json:"maxOutputTokens,omitempty"`
	StopSequences    []string        `json:"stopSequences,omitempty"`
	ResponseMimeType string          `json:"responseMimeType,omitempty"`
	ResponseSchema   json.RawMessage `json:"responseSchema,omitempty"`
	ThinkingConfig   *struct {
		ThinkingBudget  int    `json:"thinkingBudget,omitempty"`
		ThinkingLevel   string `json:"thinkingLevel,omitempty"`
		IncludeThoughts bool   `json:"includeThoughts,omitempty"`
	} `json:"thinkingConfig,omitempty"`
}

type geminiGenerateResponse struct {
	Candidates    []geminiCandidate    `json:"candidates"`
	UsageMetadata *geminiUsageMetadata `json:"usageMetadata,omitempty"`
	ModelVersion  string               `json:"modelVersion,omitempty"`
}

type geminiCandidate struct {
	Content      geminiContent `json:"content"`
	FinishReason string        `json:"finishReason,omitempty"`
	Index        int           `json:"index"`
}

type geminiUsageMetadata struct {
	PromptTokenCount        int `json:"promptTokenCount"`
	CandidatesTokenCount    int `json:"candidatesTokenCount"`
	TotalTokenCount         int `json:"totalTokenCount"`
	CachedContentTokenCount int `json:"cachedContentTokenCount,omitempty"`
}

// parseGeminiModelAction parses paths like:
//   /v1beta/models/provider/model:generateContent
//   /v1beta/models/provider%2Fmodel:streamGenerateContent
//   /v1beta/models/group/daily:countTokens
func parseGeminiModelAction(rawPath string) (model, action string, ok bool) {
	const prefix = "/v1beta/models/"
	if !strings.HasPrefix(rawPath, prefix) {
		return "", "", false
	}
	rest := strings.TrimPrefix(rawPath, prefix)
	colon := strings.LastIndexByte(rest, ':')
	if colon <= 0 || colon == len(rest)-1 {
		return "", "", false
	}
	rawModel := rest[:colon]
	action = rest[colon+1:]
	if unescaped, err := url.PathUnescape(rawModel); err == nil {
		rawModel = unescaped
	}
	rawModel = strings.TrimSpace(rawModel)
	if rawModel == "" {
		return "", "", false
	}
	return rawModel, action, true
}

func (a *App) handleGeminiModels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	tenantID, ok := auth.TenantID(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "auth_failed")
		return
	}
	snap := a.manager.Snapshot()
	if snap == nil {
		writeJSON(w, http.StatusOK, map[string]any{"models": []any{}})
		return
	}
	key, hasKey := snap.KeyByID[tenantID]
	type modelEntry struct {
		Name                       string   `json:"name"`
		DisplayName                string   `json:"displayName"`
		SupportedGenerationMethods []string `json:"supportedGenerationMethods"`
	}
	seen := map[string]bool{}
	var out []modelEntry
	add := func(id string) {
		if seen[id] || (hasKey && !modelAllowed(key, id)) {
			return
		}
		seen[id] = true
		out = append(out, modelEntry{
			Name:                       "models/" + id,
			DisplayName:                id,
			SupportedGenerationMethods: []string{"generateContent", "streamGenerateContent", "countTokens"},
		})
	}
	for _, id := range snap.ModelList {
		add(id)
	}
	for _, id := range snap.GroupList {
		add(id)
	}
	if out == nil {
		out = []modelEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": out})
}

func (a *App) handleGemini(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		// Support GET /v1beta/models/{model}
		a.handleGeminiModels(w, r)
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	rawPath := r.URL.EscapedPath()
	if rawPath == "" {
		rawPath = r.URL.Path
	}
	modelName, action, ok := parseGeminiModelAction(rawPath)
	if !ok {
		writeGeminiError(w, http.StatusNotFound, "NOT_FOUND", "invalid_gemini_endpoint")
		return
	}
	if action != "generateContent" && action != "streamGenerateContent" && action != "countTokens" {
		writeGeminiError(w, http.StatusNotFound, "NOT_FOUND", "unsupported_gemini_action")
		return
	}

	raw, err := io.ReadAll(io.LimitReader(r.Body, provider.MaxAgentBodyBytes+1))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeGeminiError(w, http.StatusRequestEntityTooLarge, "INVALID_ARGUMENT", "request_too_large")
			return
		}
		writeGeminiError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid_gemini_request")
		return
	}
	if len(raw) > provider.MaxAgentBodyBytes {
		writeGeminiError(w, http.StatusRequestEntityTooLarge, "INVALID_ARGUMENT", "request_too_large")
		return
	}

	var input geminiGenerateRequest
	if err := json.Unmarshal(raw, &input); err != nil {
		writeGeminiError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid_gemini_json")
		return
	}

	messages, err := decodeGeminiContents(input.SystemInstruction, input.Contents)
	if err != nil || len(messages) == 0 {
		writeGeminiError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid_gemini_contents")
		return
	}

	if action == "countTokens" {
		bound := provider.InputBound(messages)
		tokens := bound / 4
		if tokens < 1 {
			tokens = 1
		}
		writeJSON(w, http.StatusOK, map[string]any{"totalTokens": tokens})
		return
	}

	tenantID, ok := auth.TenantID(r.Context())
	if !ok {
		writeGeminiError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "auth_failed")
		return
	}
	if !a.manager.Allow(r.Context(), tenantID, modelName) {
		if snap := a.manager.Snapshot(); snap != nil {
			if key, exists := snap.KeyByID[tenantID]; exists && !modelAllowed(key, modelName) {
				writeGeminiError(w, http.StatusForbidden, "PERMISSION_DENIED", "model_not_allowed")
				return
			}
		}
		writeGeminiError(w, http.StatusTooManyRequests, "RESOURCE_EXHAUSTED", "quota_exhausted")
		return
	}
	streamer, allowed := a.resolver.Streamer(r.Context(), tenantID, modelName)
	if !allowed {
		writeGeminiError(w, http.StatusForbidden, "PERMISSION_DENIED", "model_not_allowed")
		return
	}

	tools, toolChoice, err := decodeGeminiTools(input.Tools, input.ToolConfig)
	if err != nil {
		writeGeminiError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid_gemini_tools")
		return
	}

	chatReq := provider.ChatRequest{
		Model:      modelName,
		Messages:   messages,
		Tools:      tools,
		ToolChoice: toolChoice,
		AgentMode:  true,
	}
	modelMax := a.manager.maxOutputTokensForModel(modelName)
	if input.GenerationConfig != nil {
		gc := input.GenerationConfig
		chatReq.Temperature = gc.Temperature
		chatReq.TopP = gc.TopP
		if gc.MaxOutputTokens > 0 {
			limit := gc.MaxOutputTokens
			if limit > modelMax {
				limit = modelMax
			}
			chatReq.MaxTokens = limit
		} else {
			chatReq.MaxTokens = modelMax
		}
		if len(gc.StopSequences) > 0 {
			if len(gc.StopSequences) > 4 {
				gc.StopSequences = gc.StopSequences[:4]
			}
			chatReq.Stop, _ = json.Marshal(gc.StopSequences)
		}
		if strings.EqualFold(gc.ResponseMimeType, "application/json") {
			if len(gc.ResponseSchema) > 0 && string(gc.ResponseSchema) != "null" {
				normalized := normalizeGeminiSchemaRaw(gc.ResponseSchema)
				chatReq.ResponseFormat, _ = json.Marshal(map[string]any{
					"type": "json_schema",
					"json_schema": map[string]any{
						"name":   "response",
						"schema": json.RawMessage(normalized),
					},
				})
			} else {
				chatReq.ResponseFormat = json.RawMessage(`{"type":"json_object"}`)
			}
		}
		if gc.ThinkingConfig != nil {
			if lvl := strings.ToLower(strings.TrimSpace(gc.ThinkingConfig.ThinkingLevel)); lvl != "" {
				chatReq.ReasoningEffort = lvl
			} else if gc.ThinkingConfig.ThinkingBudget > 0 {
				chatReq.ReasoningEffort = "medium"
			}
		}
	} else {
		chatReq.MaxTokens = modelMax
	}

	if err := provider.ValidateChat(chatReq); err != nil {
		writeGeminiError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid_gemini_request")
		return
	}
	if provider.HasImages(chatReq.Messages) && !streamerSupportsInput(streamer, chatReq) {
		writeGeminiError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "model_does_not_support_images")
		return
	}
	if provider.HasTools(chatReq) && !streamerSupportsInput(streamer, chatReq) {
		writeGeminiError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "model_does_not_support_tools")
		return
	}

	if action == "streamGenerateContent" {
		a.serveGeminiStream(w, r, streamer, chatReq, modelName)
		return
	}
	a.serveGeminiUnary(w, r, streamer, chatReq, modelName)
}

func (a *App) serveGeminiUnary(w http.ResponseWriter, r *http.Request, streamer interface {
	Stream(context.Context, provider.ChatRequest, provider.Emit) error
}, req provider.ChatRequest, modelName string) {
	var textBuf strings.Builder
	var thoughtBuf strings.Builder
	toolAcc := map[int]*provider.ToolCall{}
	var toolOrder []int
	var finishReason string
	var usage *provider.Usage

	err := streamer.Stream(r.Context(), req, func(chunk provider.Chunk) error {
		if chunk.Delta != "" {
			textBuf.WriteString(chunk.Delta)
		}
		if chunk.ReasoningDelta != "" {
			thoughtBuf.WriteString(chunk.ReasoningDelta)
		}
		for _, tc := range chunk.ToolCalls {
			acc, exists := toolAcc[tc.Index]
			if !exists {
				acc = &provider.ToolCall{ID: tc.ID, Type: "function"}
				toolAcc[tc.Index] = acc
				toolOrder = append(toolOrder, tc.Index)
			}
			if tc.ID != "" {
				acc.ID = tc.ID
			}
			if tc.Function.Name != "" {
				acc.Function.Name += tc.Function.Name
			}
			if tc.Function.Arguments != "" {
				acc.Function.Arguments += tc.Function.Arguments
			}
		}
		if chunk.FinishReason != "" {
			finishReason = chunk.FinishReason
		}
		if chunk.Usage != nil {
			u := *chunk.Usage
			usage = &u
		}
		return nil
	})
	if err != nil {
		if cause := unwrapStreamerError(streamer, err); cause != nil {
			err = cause
		}
		writeGeminiUpstreamError(w, err)
		return
	}

	var parts []geminiPart
	if thoughtBuf.Len() > 0 {
		parts = append(parts, geminiPart{Text: thoughtBuf.String(), Thought: true})
	}
	if textBuf.Len() > 0 {
		parts = append(parts, geminiPart{Text: textBuf.String()})
	}
	for _, idx := range toolOrder {
		acc := toolAcc[idx]
		args := map[string]any{}
		if strings.TrimSpace(acc.Function.Arguments) != "" {
			_ = json.Unmarshal([]byte(acc.Function.Arguments), &args)
		}
		parts = append(parts, geminiPart{
			FunctionCall: &geminiFunctionCall{
				ID:   acc.ID,
				Name: acc.Function.Name,
				Args: args,
			},
		})
	}
	if len(parts) == 0 {
		parts = []geminiPart{{Text: ""}}
	}

	resp := geminiGenerateResponse{
		Candidates: []geminiCandidate{{
			Index:        0,
			Content:      geminiContent{Role: "model", Parts: parts},
			FinishReason: toGeminiFinishReason(finishReason),
		}},
		ModelVersion: modelName,
	}
	if usage != nil {
		resp.UsageMetadata = &geminiUsageMetadata{
			PromptTokenCount:        usage.InputTokens,
			CandidatesTokenCount:    usage.OutputTokens,
			TotalTokenCount:         usage.InputTokens + usage.OutputTokens,
			CachedContentTokenCount: usage.CachedInputTokens,
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (a *App) serveGeminiStream(w http.ResponseWriter, r *http.Request, streamer interface {
	Stream(context.Context, provider.ChatRequest, provider.Emit) error
}, req provider.ChatRequest, modelName string) {
	useSSE := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("alt")), "sse")
	flusher, _ := w.(http.Flusher)
	committed := false
	toolAcc := map[int]*provider.ToolCall{}
	var toolOrder []int
	var finishReason string
	var usage *provider.Usage

	writeFrame := func(frame geminiGenerateResponse) error {
		encoded, err := json.Marshal(frame)
		if err != nil {
			return err
		}
		if !committed {
			if useSSE {
				w.Header().Set("Content-Type", "text/event-stream")
			} else {
				w.Header().Set("Content-Type", "application/json")
			}
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusOK)
			if !useSSE {
				_, _ = io.WriteString(w, "[")
			}
			committed = true
		} else if !useSSE {
			_, _ = io.WriteString(w, ",")
		}
		if useSSE {
			if _, err := fmt.Fprintf(w, "data: %s\n\n", encoded); err != nil {
				return err
			}
		} else {
			if _, err := w.Write(encoded); err != nil {
				return err
			}
		}
		if flusher != nil {
			flusher.Flush()
		}
		return nil
	}

	err := streamer.Stream(r.Context(), req, func(chunk provider.Chunk) error {
		var parts []geminiPart
		if chunk.ReasoningDelta != "" {
			parts = append(parts, geminiPart{Text: chunk.ReasoningDelta, Thought: true})
		}
		if chunk.Delta != "" {
			parts = append(parts, geminiPart{Text: chunk.Delta})
		}
		for _, tc := range chunk.ToolCalls {
			acc, exists := toolAcc[tc.Index]
			if !exists {
				acc = &provider.ToolCall{ID: tc.ID, Type: "function"}
				toolAcc[tc.Index] = acc
				toolOrder = append(toolOrder, tc.Index)
			}
			if tc.ID != "" {
				acc.ID = tc.ID
			}
			if tc.Function.Name != "" {
				acc.Function.Name += tc.Function.Name
			}
			if tc.Function.Arguments != "" {
				acc.Function.Arguments += tc.Function.Arguments
			}
		}
		if chunk.FinishReason != "" {
			finishReason = chunk.FinishReason
		}
		if chunk.Usage != nil {
			u := *chunk.Usage
			usage = &u
		}
		if len(parts) > 0 {
			return writeFrame(geminiGenerateResponse{
				Candidates: []geminiCandidate{{
					Index:   0,
					Content: geminiContent{Role: "model", Parts: parts},
				}},
				ModelVersion: modelName,
			})
		}
		return nil
	})
	if err != nil {
		if cause := unwrapStreamerError(streamer, err); cause != nil {
			err = cause
		}
		if !committed {
			writeGeminiUpstreamError(w, err)
			return
		}
		if !useSSE {
			_, _ = io.WriteString(w, "]")
		}
		return
	}

	var finalParts []geminiPart
	for _, idx := range toolOrder {
		acc := toolAcc[idx]
		args := map[string]any{}
		if strings.TrimSpace(acc.Function.Arguments) != "" {
			_ = json.Unmarshal([]byte(acc.Function.Arguments), &args)
		}
		finalParts = append(finalParts, geminiPart{
			FunctionCall: &geminiFunctionCall{
				ID:   acc.ID,
				Name: acc.Function.Name,
				Args: args,
			},
		})
	}
	finalFrame := geminiGenerateResponse{
		Candidates: []geminiCandidate{{
			Index:        0,
			Content:      geminiContent{Role: "model", Parts: finalParts},
			FinishReason: toGeminiFinishReason(finishReason),
		}},
		ModelVersion: modelName,
	}
	if usage != nil {
		finalFrame.UsageMetadata = &geminiUsageMetadata{
			PromptTokenCount:        usage.InputTokens,
			CandidatesTokenCount:    usage.OutputTokens,
			TotalTokenCount:         usage.InputTokens + usage.OutputTokens,
			CachedContentTokenCount: usage.CachedInputTokens,
		}
	}
	_ = writeFrame(finalFrame)
	if !useSSE && committed {
		_, _ = io.WriteString(w, "]")
		if flusher != nil {
			flusher.Flush()
		}
	}
}

func decodeGeminiContents(system *geminiContent, contents []geminiContent) ([]provider.Message, error) {
	var messages []provider.Message
	if system != nil {
		var sb strings.Builder
		for _, p := range system.Parts {
			if p.Text != "" {
				if sb.Len() > 0 {
					sb.WriteByte('\n')
				}
				sb.WriteString(p.Text)
			}
		}
		if sb.Len() > 0 {
			messages = append(messages, provider.Message{Role: "system", Content: sb.String()})
		}
	}

	callSeq := 0
	for _, c := range contents {
		role := strings.ToLower(strings.TrimSpace(c.Role))
		if role == "" {
			role = "user"
		}
		if role == "model" {
			role = "assistant"
		}
		if role == "assistant" {
			var textBuf strings.Builder
			var toolCalls []provider.ToolCall
			for _, p := range c.Parts {
				if p.Thought {
					continue
				}
				if p.Text != "" {
					textBuf.WriteString(p.Text)
				}
				if p.FunctionCall != nil {
					callSeq++
					id := strings.TrimSpace(p.FunctionCall.ID)
					if id == "" {
						id = fmt.Sprintf("call_gemini_%d", callSeq)
					}
					argsBytes, _ := json.Marshal(p.FunctionCall.Args)
					if len(argsBytes) == 0 || string(argsBytes) == "null" {
						argsBytes = []byte("{}")
					}
					toolCalls = append(toolCalls, provider.ToolCall{
						ID:   id,
						Type: "function",
						Function: provider.CallFunction{
							Name:      p.FunctionCall.Name,
							Arguments: string(argsBytes),
						},
					})
				}
			}
			if textBuf.Len() > 0 || len(toolCalls) > 0 {
				messages = append(messages, provider.Message{
					Role:      "assistant",
					Content:   textBuf.String(),
					ToolCalls: toolCalls,
				})
			}
			continue
		}

		// User or tool response turn.
		var parts []provider.ContentPart
		hasImage := false
		var textOnly strings.Builder
		var toolMsgs []provider.Message
		for _, p := range c.Parts {
			if p.Text != "" {
				textOnly.WriteString(p.Text)
				parts = append(parts, provider.ContentPart{Type: "text", Text: p.Text})
			}
			if p.InlineData != nil && strings.TrimSpace(p.InlineData.Data) != "" {
				hasImage = true
				mime := strings.TrimSpace(p.InlineData.MimeType)
				if mime == "" {
					mime = "image/png"
				}
				parts = append(parts, provider.ContentPart{
					Type:     "image_url",
					ImageURL: &provider.ImageURL{URL: "data:" + mime + ";base64," + p.InlineData.Data},
				})
			}
			if p.FunctionResponse != nil {
				callID := strings.TrimSpace(p.FunctionResponse.ID)
				if callID == "" {
					callSeq++
					callID = fmt.Sprintf("call_gemini_%d", callSeq)
				}
				encodedResp, _ := json.Marshal(p.FunctionResponse.Response)
				if len(encodedResp) == 0 || string(encodedResp) == "null" {
					encodedResp = []byte("{}")
				}
				toolMsgs = append(toolMsgs, provider.Message{
					Role:       "tool",
					Name:       p.FunctionResponse.Name,
					ToolCallID: callID,
					Content:    string(encodedResp),
				})
			}
		}
		if len(toolMsgs) > 0 {
			messages = append(messages, toolMsgs...)
		}
		if hasImage {
			messages = append(messages, provider.Message{Role: "user", Parts: parts})
		} else if textOnly.Len() > 0 {
			messages = append(messages, provider.Message{Role: "user", Content: textOnly.String()})
		}
	}
	return messages, nil
}

func decodeGeminiTools(tools []geminiTool, cfg *geminiToolConfig) ([]provider.ToolDefinition, json.RawMessage, error) {
	var out []provider.ToolDefinition
	for _, t := range tools {
		for _, decl := range t.FunctionDeclarations {
			params := normalizeGeminiSchemaRaw(decl.Parameters)
			if len(params) == 0 || string(params) == "null" {
				params = json.RawMessage(`{"type":"object","properties":{}}`)
			}
			out = append(out, provider.ToolDefinition{
				Type: "function",
				Function: provider.ToolFunction{
					Name:        decl.Name,
					Description: decl.Description,
					Parameters:  params,
				},
			})
		}
	}
	var toolChoice json.RawMessage
	if cfg != nil && cfg.FunctionCallingConfig != nil && len(out) > 0 {
		fc := cfg.FunctionCallingConfig
		switch strings.ToUpper(strings.TrimSpace(fc.Mode)) {
		case "AUTO":
			toolChoice = json.RawMessage(`"auto"`)
		case "NONE":
			toolChoice = json.RawMessage(`"none"`)
		case "ANY":
			if len(fc.AllowedFunctionNames) == 1 {
				toolChoice, _ = json.Marshal(map[string]any{
					"type":     "function",
					"function": map[string]string{"name": fc.AllowedFunctionNames[0]},
				})
			} else {
				toolChoice = json.RawMessage(`"required"`)
			}
		}
	}
	return out, toolChoice, nil
}

func normalizeGeminiSchemaRaw(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return raw
	}
	normalized := normalizeGeminiSchemaValue(v)
	if obj, ok := normalized.(map[string]any); ok {
		if _, hasType := obj["type"]; !hasType {
			obj["type"] = "object"
		}
	}
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return raw
	}
	return encoded
}

func normalizeGeminiSchemaValue(v any) any {
	switch cur := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(cur))
		for k, val := range cur {
			if k == "type" {
				if s, ok := val.(string); ok {
					out[k] = strings.ToLower(strings.TrimSpace(s))
					continue
				}
			}
			out[k] = normalizeGeminiSchemaValue(val)
		}
		return out
	case []any:
		out := make([]any, len(cur))
		for i, item := range cur {
			out[i] = normalizeGeminiSchemaValue(item)
		}
		return out
	default:
		return v
	}
}

func toGeminiFinishReason(reason string) string {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "length", "max_tokens":
		return "MAX_TOKENS"
	case "content_filter", "safety":
		return "SAFETY"
	default:
		return "STOP"
	}
}

func writeGeminiError(w http.ResponseWriter, status int, grpcStatus, message string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]any{
			"code":    status,
			"message": message,
			"status":  grpcStatus,
		},
	})
}

func writeGeminiUpstreamError(w http.ResponseWriter, err error) {
	if status, ok := provider.UpstreamStatus(err); ok {
		switch {
		case status == http.StatusUnauthorized || status == http.StatusForbidden:
			writeGeminiError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "upstream_auth_failed")
			return
		case status == http.StatusTooManyRequests:
			writeGeminiError(w, http.StatusTooManyRequests, "RESOURCE_EXHAUSTED", "upstream_rate_limited")
			return
		case status >= 400 && status < 500:
			writeGeminiError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "upstream_protocol_error")
			return
		}
	}
	if errors.Is(err, provider.ErrProtocol) {
		writeGeminiError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "upstream_protocol_error")
		return
	}
	writeGeminiError(w, http.StatusBadGateway, "UNAVAILABLE", "upstream_unavailable")
}

func listGeminiUpstreamModels(ctx context.Context, p catalog.Provider, apiKey string) ([]string, error) {
	base := strings.TrimRight(p.BaseURL, "/")
	endpoint := base + "/v1beta/models"
	if strings.HasSuffix(base, "/v1beta") || strings.HasSuffix(base, "/v1") {
		endpoint = base + "/models"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	if p.AuthType == catalog.AuthBearer && strings.TrimSpace(apiKey) != "" {
		req.Header.Set("x-goog-api-key", apiKey)
	}
	client := providerHTTPClient(p, 5*time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("provider_models_unreachable")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("provider_models_status_%d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, errors.New("provider_models_unreadable")
	}
	var payload struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, errors.New("provider_models_invalid")
	}
	out := make([]string, 0, len(payload.Models))
	seen := map[string]bool{}
	for _, m := range payload.Models {
		id := strings.TrimPrefix(strings.TrimSpace(m.Name), "models/")
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("provider_models_empty")
	}
	return out, nil
}
