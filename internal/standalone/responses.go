package standalone

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"agentmesh/internal/auth"
	"agentmesh/internal/provider"
	"agentmesh/internal/provider/workbuddy"
)

const metaCodexDefaultModel = "codex_default_model"

type responsesRequest struct {
	Model             string               `json:"model"`
	Input             json.RawMessage      `json:"input"`
	Stream            bool                 `json:"stream,omitempty"`
	Instructions      string               `json:"instructions,omitempty"`
	MaxOutputTokens   int                  `json:"max_output_tokens,omitempty"`
	MaxTokens         int                  `json:"max_tokens,omitempty"`
	Temperature       *float64             `json:"temperature,omitempty"`
	TopP              *float64             `json:"top_p,omitempty"`
	Tools             []responsesRawTool   `json:"tools,omitempty"`
	ToolChoice        json.RawMessage      `json:"tool_choice,omitempty"`
	ParallelToolCalls *bool                `json:"parallel_tool_calls,omitempty"`
	Reasoning         *responsesReasoning  `json:"reasoning,omitempty"`
	Text              *responsesTextConfig `json:"text,omitempty"`
	PromptCacheKey    string               `json:"prompt_cache_key,omitempty"`
	User              string               `json:"user,omitempty"`
	Store             *bool                `json:"store,omitempty"`
	Include           []string             `json:"include,omitempty"`
	Truncation        json.RawMessage      `json:"truncation,omitempty"`
	ServiceTier       string               `json:"service_tier,omitempty"`
	Metadata          map[string]any       `json:"metadata,omitempty"`
	ClientMetadata    map[string]any       `json:"client_metadata,omitempty"`
}

type responsesReasoning struct {
	Effort  string `json:"effort,omitempty"`
	Summary string `json:"summary,omitempty"`
}

type responsesTextConfig struct {
	Format    json.RawMessage `json:"format,omitempty"`
	Verbosity string          `json:"verbosity,omitempty"`
}

type responsesRawTool struct {
	Type        string          `json:"type"`
	Name        string          `json:"name,omitempty"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
	Strict      *bool           `json:"strict,omitempty"`
	Format      json.RawMessage `json:"format,omitempty"`
	Function    *struct {
		Name        string          `json:"name"`
		Description string          `json:"description,omitempty"`
		Parameters  json.RawMessage `json:"parameters,omitempty"`
		Strict      *bool           `json:"strict,omitempty"`
	} `json:"function,omitempty"`
}

var nonSafeCallIDChars = regexp.MustCompile(`[^A-Za-z0-9_.:-]`)

func (a *App) handleResponses(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, provider.MaxAgentBodyBytes+1))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "request_too_large")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_response_request")
		return
	}
	if len(raw) > provider.MaxAgentBodyBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "request_too_large")
		return
	}

	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_response_request")
		return
	}
	for _, field := range []string{"previous_response_id", "background"} {
		if val, exists := object[field]; exists && len(bytes.TrimSpace(val)) > 0 && string(bytes.TrimSpace(val)) != "null" && string(bytes.TrimSpace(val)) != "false" {
			writeError(w, http.StatusUnprocessableEntity, "unsupported_response_field:"+field)
			return
		}
	}

	var input responsesRequest
	if err := json.Unmarshal(raw, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_response_request")
		return
	}
	requestedModel := strings.TrimSpace(input.Model)
	if requestedModel == "" {
		writeError(w, http.StatusBadRequest, "model_required")
		return
	}
	if input.Temperature != nil && (*input.Temperature < 0 || *input.Temperature > 2) {
		writeError(w, http.StatusBadRequest, "invalid_temperature")
		return
	}
	if input.TopP != nil && (*input.TopP < 0 || *input.TopP > 1) {
		writeError(w, http.StatusBadRequest, "invalid_top_p")
		return
	}

	tenantID, ok := auth.TenantID(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "auth_failed")
		return
	}

	targetModel := a.resolveResponsesModel(r.Context(), tenantID, requestedModel)
	if !a.manager.Allow(r.Context(), tenantID, targetModel) {
		// Distinguish disallowed model vs quota exhaustion cleanly.
		if snap := a.manager.Snapshot(); snap != nil {
			if key, ok := snap.KeyByID[tenantID]; ok && !modelAllowed(key, targetModel) {
				writeError(w, http.StatusForbidden, "model_not_allowed")
				return
			}
		}
		writeError(w, http.StatusTooManyRequests, "quota_exhausted")
		return
	}
	streamer, allowed := a.resolver.Streamer(r.Context(), tenantID, targetModel)
	if !allowed {
		writeError(w, http.StatusForbidden, "model_not_allowed")
		return
	}

	messages, err := decodeResponsesInput(input.Input)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_response_input")
		return
	}
	if strings.TrimSpace(input.Instructions) != "" {
		messages = append([]provider.Message{{Role: "system", Content: input.Instructions}}, messages...)
	}
	if len(messages) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_response_input")
		return
	}

	chatTools, customTools, err := convertResponsesTools(input.Tools)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_response_tools")
		return
	}
	var toolChoice json.RawMessage
	if len(chatTools) > 0 && len(bytes.TrimSpace(input.ToolChoice)) > 0 && string(bytes.TrimSpace(input.ToolChoice)) != "null" {
		toolChoice, err = convertResponsesToolChoice(input.ToolChoice)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_tool_choice")
			return
		}
	}
	var responseFormat json.RawMessage
	if input.Text != nil && len(bytes.TrimSpace(input.Text.Format)) > 0 && string(bytes.TrimSpace(input.Text.Format)) != "null" {
		responseFormat, err = convertResponsesTextFormat(input.Text.Format)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_text_format")
			return
		}
	}

	modelMax := a.manager.maxOutputTokensForModel(targetModel)
	limit := input.MaxOutputTokens
	if limit <= 0 {
		limit = input.MaxTokens
	}
	if limit <= 0 {
		limit = modelMax
	} else if limit > modelMax {
		limit = modelMax
	}

	effort := ""
	if input.Reasoning != nil {
		effort = strings.ToLower(strings.TrimSpace(input.Reasoning.Effort))
	}
	sessionID := strings.TrimSpace(input.PromptCacheKey)
	if sessionID == "" {
		sessionID = strings.TrimSpace(r.Header.Get("session_id"))
	}

	request := provider.ChatRequest{
		Model:             targetModel,
		Messages:          messages,
		MaxTokens:         limit,
		Temperature:       input.Temperature,
		TopP:              input.TopP,
		Tools:             chatTools,
		ToolChoice:        toolChoice,
		ParallelToolCalls: input.ParallelToolCalls,
		ResponseFormat:    responseFormat,
		ReasoningEffort:   effort,
		SessionID:         sessionID,
		AgentMode:         true,
	}
	if err := provider.ValidateChat(request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_response_input")
		return
	}
	if provider.HasImages(request.Messages) && !streamerSupportsInput(streamer, request) {
		writeError(w, http.StatusBadRequest, "model_does_not_support_images")
		return
	}
	if provider.HasTools(request) && !streamerSupportsInput(streamer, request) {
		writeError(w, http.StatusBadRequest, "model_does_not_support_tools")
		return
	}

	respID := fmt.Sprintf("resp_%d", time.Now().UnixNano())
	created := time.Now().Unix()
	state := newResponsesStreamState(w, respID, created, requestedModel, input.Stream, customTools)

	err = streamer.Stream(r.Context(), request, state.onChunk)
	if err != nil {
		if cause := unwrapStreamerError(streamer, err); cause != nil {
			err = cause
		}
		if state.sseCommitted {
			state.emitFailed(err)
			return
		}
		writeResponsesUpstreamError(w, err)
		return
	}

	completed := state.finish()
	if !input.Stream {
		writeJSON(w, http.StatusOK, completed)
	}
}

func (a *App) resolveResponsesModel(ctx context.Context, tenantID, requested string) string {
	snapshot := a.manager.Snapshot()
	if snapshot == nil {
		return requested
	}
	key, hasKey := snapshot.KeyByID[tenantID]
	if requested != "codex-auto-review" {
		return requested
	}
	if len(snapshot.routeModels(requested)) > 0 && (!hasKey || modelAllowed(key, requested)) {
		return requested
	}
	if saved, err := a.store.GetMeta(ctx, metaCodexDefaultModel); err == nil {
		saved = strings.TrimSpace(saved)
		if saved != "" && len(snapshot.routeModels(saved)) > 0 && (!hasKey || modelAllowed(key, saved)) {
			return saved
		}
	}
	for _, m := range snapshot.ModelList {
		if (!hasKey || modelAllowed(key, m)) && len(snapshot.routeModels(m)) > 0 {
			return m
		}
	}
	for _, g := range snapshot.GroupList {
		if (!hasKey || modelAllowed(key, g)) && len(snapshot.routeModels(g)) > 0 {
			return g
		}
	}
	return requested
}

func (m *Manager) maxOutputTokensForModel(model string) int {
	const fallbackMax = 16384
	snapshot := m.Snapshot()
	if snapshot == nil {
		return fallbackMax
	}
	views := snapshot.routeModels(model)
	best := 0
	for _, v := range views {
		cand := v.Catalog.MaxOutputTokens
		if workbuddy.IsWorkBuddyKind(v.Provider.Catalog.Kind) {
			if spec, ok := workbuddy.LookupModelSpec(v.Provider.Catalog.Kind, v.Catalog.UpstreamID); ok && spec.MaxOutputTokens > cand {
				cand = spec.MaxOutputTokens
			}
		}
		if cand > best {
			best = cand
		}
	}
	if best <= 0 {
		return fallbackMax
	}
	return best
}

func streamerSupportsInput(streamer any, req provider.ChatRequest) bool {
	if capCheck, ok := streamer.(interface {
		SupportsInput(provider.ChatRequest) bool
	}); ok {
		return capCheck.SupportsInput(req)
	}
	return true
}

func unwrapStreamerError(streamer any, err error) error {
	if holder, ok := streamer.(interface{ LastUpstreamError() error }); ok {
		if cause := holder.LastUpstreamError(); cause != nil {
			return cause
		}
	}
	return err
}

func writeResponsesUpstreamError(w http.ResponseWriter, err error) {
	code := provider.UpstreamCode(err)
	status, hasStatus := provider.UpstreamStatus(err)
	switch {
	case code == "insufficient_quota":
		writeError(w, http.StatusTooManyRequests, "insufficient_quota")
	case code == "account_restricted":
		writeError(w, http.StatusForbidden, "account_restricted")
	case code == "illegal_client_header":
		writeError(w, http.StatusBadGateway, "illegal_client_header")
	case hasStatus && status == http.StatusTooManyRequests:
		writeError(w, http.StatusTooManyRequests, "rate_limited")
	default:
		writeError(w, http.StatusBadGateway, "provider_unavailable")
	}
}

func decodeResponsesInput(raw json.RawMessage) ([]provider.Message, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, nil
	}
	var singleText string
	if err := json.Unmarshal(trimmed, &singleText); err == nil {
		if singleText == "" {
			return nil, errors.New("empty_input")
		}
		return []provider.Message{{Role: "user", Content: singleText}}, nil
	}

	var items []map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return nil, err
	}

	var out []provider.Message
	var pendingIDs []string
	pendingSet := map[string]bool{}
	seenCallIDs := map[string]string{} // original -> normalized unique
	usedNormIDs := map[string]bool{}
	var deferredUserImages []provider.ContentPart

	var curAssistant *provider.Message

	flushAssistant := func() {
		if curAssistant == nil {
			return
		}
		out = append(out, *curAssistant)
		for _, tc := range curAssistant.ToolCalls {
			pendingIDs = append(pendingIDs, tc.ID)
			pendingSet[tc.ID] = true
		}
		curAssistant = nil
	}

	flushDeferredImages := func() {
		if len(deferredUserImages) == 0 || len(pendingSet) > 0 {
			return
		}
		parts := append([]provider.ContentPart{{Type: "text", Text: "[Tool image output]"}}, deferredUserImages...)
		deferredUserImages = nil
		out = append(out, provider.Message{Role: "user", Parts: parts})
	}

	flushPendingAborted := func() {
		flushAssistant()
		if len(pendingIDs) > 0 {
			for _, id := range pendingIDs {
				if pendingSet[id] {
					out = append(out, provider.Message{Role: "tool", ToolCallID: id, Content: "[aborted]"})
					delete(pendingSet, id)
				}
			}
			pendingIDs = nil
		}
		flushDeferredImages()
	}

	allocCallID := func(orig string, seq int) string {
		orig = strings.TrimSpace(orig)
		if orig == "" {
			orig = fmt.Sprintf("call_%d", seq)
		}
		norm := sanitizeCallID(orig)
		if usedNormIDs[norm] {
			norm = sanitizeCallID(fmt.Sprintf("%s_%d", norm, seq))
		}
		usedNormIDs[norm] = true
		seenCallIDs[orig] = norm
		return norm
	}

	resolveOutputCallID := func(orig string) string {
		orig = strings.TrimSpace(orig)
		if mapped, ok := seenCallIDs[orig]; ok {
			return mapped
		}
		return sanitizeCallID(orig)
	}

	for idx, item := range items {
		itemType := unquoteJSONString(item["type"])
		role := unquoteJSONString(item["role"])
		if itemType == "" && role != "" {
			itemType = "message"
		}

		switch itemType {
		case "reasoning":
			rText := extractReasoningItemText(item)
			if rText != "" {
				if curAssistant == nil {
					if len(pendingSet) > 0 {
						flushPendingAborted()
					}
					curAssistant = &provider.Message{Role: "assistant"}
				}
				if curAssistant.Reasoning != "" {
					curAssistant.Reasoning += "\n"
				}
				curAssistant.Reasoning += rText
			}

		case "function_call":
			if len(pendingSet) > 0 {
				flushPendingAborted()
			}
			name := strings.TrimSpace(unquoteJSONString(item["name"]))
			if name == "" {
				return nil, errors.New("function_call_missing_name")
			}
			callID := allocCallID(firstNonEmpty(unquoteJSONString(item["call_id"]), unquoteJSONString(item["id"])), idx)
			args := normalizeArgumentsObject(unquoteJSONString(item["arguments"]))
			if curAssistant == nil {
				curAssistant = &provider.Message{Role: "assistant"}
			}
			curAssistant.ToolCalls = append(curAssistant.ToolCalls, provider.ToolCall{
				ID:   callID,
				Type: "function",
				Function: provider.CallFunction{
					Name:      name,
					Arguments: args,
				},
			})

		case "custom_tool_call":
			if len(pendingSet) > 0 {
				flushPendingAborted()
			}
			name := strings.TrimSpace(unquoteJSONString(item["name"]))
			if name == "" {
				return nil, errors.New("custom_tool_call_missing_name")
			}
			callID := allocCallID(firstNonEmpty(unquoteJSONString(item["call_id"]), unquoteJSONString(item["id"])), idx)
			rawInput := unquoteJSONString(item["input"])
			wrapped, _ := json.Marshal(map[string]string{"input": rawInput})
			if curAssistant == nil {
				curAssistant = &provider.Message{Role: "assistant"}
			}
			curAssistant.ToolCalls = append(curAssistant.ToolCalls, provider.ToolCall{
				ID:   callID,
				Type: "function",
				Function: provider.CallFunction{
					Name:      name,
					Arguments: string(wrapped),
				},
			})

		case "function_call_output", "custom_tool_call_output":
			flushAssistant()
			callID := resolveOutputCallID(unquoteJSONString(item["call_id"]))
			outText, imgParts, err := decodeToolOutput(item["output"])
			if err != nil {
				return nil, err
			}
			if len(imgParts) > 0 {
				deferredUserImages = append(deferredUserImages, imgParts...)
				if outText == "" {
					outText = "[image attached]"
				}
			}
			if pendingSet[callID] {
				delete(pendingSet, callID)
				out = append(out, provider.Message{Role: "tool", ToolCallID: callID, Content: outText})
				if len(pendingSet) == 0 {
					pendingIDs = nil
					flushDeferredImages()
				}
			} else {
				// Orphan tool output (e.g. truncated history): preserve as user context.
				flushPendingAborted()
				if outText != "" {
					out = append(out, provider.Message{Role: "user", Content: fmt.Sprintf("[tool_output %s]: %s", callID, outText)})
				}
				flushDeferredImages()
			}

		case "message":
			if role == "" {
				role = "user"
			}
			if role != "user" && role != "assistant" && role != "system" && role != "developer" {
				return nil, errors.New("invalid_role")
			}
			textContent, parts, hasImages, err := decodeMessageContent(role, item["content"])
			if err != nil {
				return nil, err
			}
			if role == "assistant" && !hasImages && len(pendingSet) == 0 {
				if curAssistant == nil {
					curAssistant = &provider.Message{Role: "assistant", Content: textContent}
				} else if len(curAssistant.ToolCalls) == 0 {
					if curAssistant.Content != "" && textContent != "" {
						curAssistant.Content += "\n"
					}
					curAssistant.Content += textContent
				} else {
					flushPendingAborted()
					curAssistant = &provider.Message{Role: "assistant", Content: textContent}
				}
				continue
			}
			flushPendingAborted()
			if hasImages {
				if role != "user" {
					return nil, errors.New("images_require_user_role")
				}
				out = append(out, provider.Message{Role: "user", Parts: parts})
			} else {
				if textContent == "" && role != "assistant" {
					// Preserve non-empty messages; skip blank status placeholders unless single item.
					if len(items) == 1 {
						return nil, errors.New("empty_content")
					}
					continue
				}
				out = append(out, provider.Message{Role: role, Content: textContent})
			}

		case "item_reference":
			// Stateless gateway ignores item_reference markers.
			continue

		default:
			// Ignore benign unknown Codex UI metadata items if they carry no role.
			continue
		}
	}

	flushPendingAborted()
	return out, nil
}

func decodeMessageContent(role string, raw json.RawMessage) (string, []provider.ContentPart, bool, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return "", nil, false, nil
	}
	var plain string
	if err := json.Unmarshal(trimmed, &plain); err == nil {
		return plain, nil, false, nil
	}
	var blocks []map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &blocks); err != nil {
		return "", nil, false, err
	}
	var textBuilder strings.Builder
	var parts []provider.ContentPart
	hasImages := false
	for _, b := range blocks {
		bType := unquoteJSONString(b["type"])
		switch bType {
		case "input_text", "text", "output_text", "summary_text":
			txt := unquoteJSONString(b["text"])
			textBuilder.WriteString(txt)
			parts = append(parts, provider.ContentPart{Type: "text", Text: txt})
		case "refusal":
			txt := unquoteJSONString(b["refusal"])
			if txt == "" {
				txt = unquoteJSONString(b["text"])
			}
			textBuilder.WriteString(txt)
			parts = append(parts, provider.ContentPart{Type: "text", Text: txt})
		case "input_image", "image_url":
			imgURL, detail, err := extractImageURL(b)
			if err != nil || imgURL == "" {
				return "", nil, false, errors.New("invalid_input_image")
			}
			hasImages = true
			parts = append(parts, provider.ContentPart{
				Type:     "image_url",
				ImageURL: &provider.ImageURL{URL: imgURL, Detail: detail},
			})
		default:
			if txt := unquoteJSONString(b["text"]); txt != "" {
				textBuilder.WriteString(txt)
				parts = append(parts, provider.ContentPart{Type: "text", Text: txt})
			}
		}
	}
	if !hasImages {
		return textBuilder.String(), nil, false, nil
	}
	// Filter empty text parts alongside images for clean upstream serialization.
	filtered := make([]provider.ContentPart, 0, len(parts))
	for _, p := range parts {
		if p.Type == "text" && p.Text == "" {
			continue
		}
		filtered = append(filtered, p)
	}
	return "", filtered, true, nil
}

func extractImageURL(block map[string]json.RawMessage) (string, string, error) {
	detail := strings.ToLower(strings.TrimSpace(unquoteJSONString(block["detail"])))
	rawImg := bytes.TrimSpace(block["image_url"])
	if len(rawImg) == 0 {
		rawImg = bytes.TrimSpace(block["url"])
	}
	if len(rawImg) == 0 {
		return "", "", errors.New("missing_image_url")
	}
	var direct string
	if json.Unmarshal(rawImg, &direct) == nil {
		return strings.TrimSpace(direct), detail, nil
	}
	var obj struct {
		URL    string `json:"url"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(rawImg, &obj); err != nil {
		return "", "", err
	}
	if detail == "" {
		detail = strings.ToLower(strings.TrimSpace(obj.Detail))
	}
	return strings.TrimSpace(obj.URL), detail, nil
}

func decodeToolOutput(raw json.RawMessage) (string, []provider.ContentPart, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return "", nil, nil
	}
	var plain string
	if err := json.Unmarshal(trimmed, &plain); err == nil {
		return plain, nil, nil
	}
	var blocks []map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &blocks); err == nil {
		var texts []string
		var imgs []provider.ContentPart
		for _, b := range blocks {
			bType := unquoteJSONString(b["type"])
			switch bType {
			case "input_image", "image_url":
				u, detail, err := extractImageURL(b)
				if err != nil || u == "" {
					return "", nil, errors.New("invalid_tool_output_image")
				}
				imgs = append(imgs, provider.ContentPart{Type: "image_url", ImageURL: &provider.ImageURL{URL: u, Detail: detail}})
			default:
				if t := unquoteJSONString(b["text"]); t != "" {
					texts = append(texts, t)
				}
			}
		}
		return strings.Join(texts, "\n"), imgs, nil
	}
	return string(trimmed), nil, nil
}

func extractReasoningItemText(item map[string]json.RawMessage) string {
	var texts []string
	for _, field := range []string{"summary", "content"} {
		raw := bytes.TrimSpace(item[field])
		if len(raw) == 0 {
			continue
		}
		var parts []struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(raw, &parts) == nil {
			for _, p := range parts {
				if p.Text != "" {
					texts = append(texts, p.Text)
				}
			}
		}
	}
	return strings.Join(texts, "\n")
}

func convertResponsesTools(rawTools []responsesRawTool) ([]provider.ToolDefinition, map[string]bool, error) {
	if len(rawTools) == 0 {
		return nil, nil, nil
	}
	out := make([]provider.ToolDefinition, 0, len(rawTools))
	custom := map[string]bool{}
	seen := map[string]bool{}

	for _, rt := range rawTools {
		switch rt.Type {
		case "function", "":
			name := strings.TrimSpace(rt.Name)
			desc := rt.Description
			params := rt.Parameters
			strict := rt.Strict
			if rt.Function != nil {
				if name == "" {
					name = strings.TrimSpace(rt.Function.Name)
				}
				if desc == "" {
					desc = rt.Function.Description
				}
				if len(params) == 0 {
					params = rt.Function.Parameters
				}
				if strict == nil {
					strict = rt.Function.Strict
				}
			}
			if name == "" {
				return nil, nil, errors.New("tool_name_required")
			}
			if seen[name] {
				continue
			}
			seen[name] = true
			normParams, err := normalizeFunctionParameters(params)
			if err != nil {
				return nil, nil, err
			}
			if len(desc) > 60<<10 {
				desc = desc[:60<<10]
			}
			out = append(out, provider.ToolDefinition{
				Type: "function",
				Function: provider.ToolFunction{
					Name:        name,
					Description: desc,
					Parameters:  normParams,
					Strict:      strict,
				},
			})

		case "custom":
			name := strings.TrimSpace(rt.Name)
			if name == "" {
				return nil, nil, errors.New("custom_tool_name_required")
			}
			if seen[name] {
				continue
			}
			seen[name] = true
			custom[name] = true
			desc := buildCustomToolDescription(name, rt.Description, rt.Format)
			params := json.RawMessage(`{"type":"object","properties":{"input":{"type":"string","description":"Raw freeform input text for the custom tool."}},"required":["input"],"additionalProperties":false}`)
			out = append(out, provider.ToolDefinition{
				Type: "function",
				Function: provider.ToolFunction{
					Name:        name,
					Description: desc,
					Parameters:  params,
				},
			})

		default:
			// Skip non-function built-in hints gracefully if any, or return error if malformed.
			continue
		}
	}
	return out, custom, nil
}

func buildCustomToolDescription(name, desc string, format json.RawMessage) string {
	var b strings.Builder
	if strings.TrimSpace(desc) != "" {
		b.WriteString(strings.TrimSpace(desc))
	} else if name == "apply_patch" {
		b.WriteString("Apply a unified V4A freeform patch (*** Begin Patch ... *** End Patch).")
	} else {
		b.WriteString("Invoke custom freeform tool " + name + ".")
	}
	if len(bytes.TrimSpace(format)) > 0 {
		var fmtObj struct {
			Type       string `json:"type"`
			Syntax     string `json:"syntax"`
			Definition string `json:"definition"`
		}
		if json.Unmarshal(format, &fmtObj) == nil && strings.TrimSpace(fmtObj.Definition) != "" {
			b.WriteString("\n\nFormat grammar (")
			if fmtObj.Syntax != "" {
				b.WriteString(fmtObj.Syntax)
			} else {
				b.WriteString("freeform")
			}
			b.WriteString("):\n")
			b.WriteString(strings.TrimSpace(fmtObj.Definition))
		}
	}
	b.WriteString("\n\nPass the complete raw freeform text inside the JSON `input` string property.")
	res := b.String()
	if len(res) > 60<<10 {
		res = res[:60<<10]
	}
	return res
}

func normalizeFunctionParameters(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return json.RawMessage(`{"type":"object","properties":{}}`), nil
	}
	var obj map[string]any
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&obj); err != nil {
		return nil, err
	}
	stripUnsupportedSchemaKeys(obj)
	if _, ok := obj["type"]; !ok {
		obj["type"] = "object"
	}
	if obj["type"] == "object" {
		if _, ok := obj["properties"]; !ok {
			obj["properties"] = map[string]any{}
		}
	}
	return json.Marshal(obj)
}

func stripUnsupportedSchemaKeys(v any) {
	switch x := v.(type) {
	case map[string]any:
		delete(x, "encrypted")
		for _, child := range x {
			stripUnsupportedSchemaKeys(child)
		}
	case []any:
		for _, item := range x {
			stripUnsupportedSchemaKeys(item)
		}
	}
}

func convertResponsesToolChoice(raw json.RawMessage) (json.RawMessage, error) {
	var str string
	if json.Unmarshal(raw, &str) == nil {
		switch str {
		case "auto", "none", "required":
			return json.Marshal(str)
		default:
			return nil, errors.New("unsupported_tool_choice")
		}
	}
	var obj struct {
		Type     string `json:"type"`
		Name     string `json:"name"`
		Function *struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(obj.Name)
	if name == "" && obj.Function != nil {
		name = strings.TrimSpace(obj.Function.Name)
	}
	if (obj.Type == "function" || obj.Type == "custom") && name != "" {
		return json.Marshal(map[string]any{
			"type":     "function",
			"function": map[string]string{"name": name},
		})
	}
	return nil, errors.New("unsupported_tool_choice")
}

func convertResponsesTextFormat(raw json.RawMessage) (json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, err
	}
	fType := unquoteJSONString(obj["type"])
	switch fType {
	case "text", "json_object":
		return json.Marshal(map[string]string{"type": fType})
	case "json_schema":
		if _, alreadyNested := obj["json_schema"]; alreadyNested {
			return raw, nil
		}
		nested := map[string]json.RawMessage{}
		for k, v := range obj {
			if k != "type" {
				nested[k] = v
			}
		}
		return json.Marshal(map[string]any{
			"type":        "json_schema",
			"json_schema": nested,
		})
	default:
		return nil, errors.New("unsupported_text_format")
	}
}

func sanitizeCallID(id string) string {
	cleaned := nonSafeCallIDChars.ReplaceAllString(strings.TrimSpace(id), "_")
	if cleaned == "" {
		cleaned = "call_0"
	}
	if len(cleaned) > 120 {
		cleaned = cleaned[:120]
	}
	return cleaned
}

func normalizeArgumentsObject(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "{}"
	}
	var m map[string]json.RawMessage
	if json.Unmarshal([]byte(trimmed), &m) == nil && m != nil {
		return trimmed
	}
	wrapped, _ := json.Marshal(map[string]string{"input": raw})
	return string(wrapped)
}

func unquoteJSONString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// --- Streaming & Output State Machine ---

type toolOutputState struct {
	index        int
	itemID       string
	callID       string
	name         string
	isCustom     bool
	added        bool
	outputIndex  int
	argsBuf      strings.Builder
	customUnwrap customInputUnwrapper
}

type responsesStreamState struct {
	w           http.ResponseWriter
	respID      string
	created     int64
	model       string
	stream      bool
	customTools map[string]bool

	sseCommitted bool
	seq          int
	nextOutIdx   int
	finalItems   []any
	finishReason string

	reasoningOpen bool
	reasoningID   string
	reasoningIdx  int
	reasoningBuf  strings.Builder

	msgOpen bool
	msgID   string
	msgIdx  int
	msgBuf  strings.Builder

	toolStates map[int]*toolOutputState
	toolOrder  []int

	usage    provider.Usage
	sawUsage bool
}

func newResponsesStreamState(w http.ResponseWriter, respID string, created int64, model string, stream bool, customTools map[string]bool) *responsesStreamState {
	return &responsesStreamState{
		w:           w,
		respID:      respID,
		created:     created,
		model:       model,
		stream:      stream,
		customTools: customTools,
		toolStates:  map[int]*toolOutputState{},
	}
}

func (s *responsesStreamState) ensureStarted() error {
	if !s.stream || s.sseCommitted {
		return nil
	}
	s.sseCommitted = true
	s.w.Header().Set("Content-Type", "text/event-stream")
	s.w.Header().Set("Cache-Control", "no-cache")
	s.w.Header().Set("Connection", "keep-alive")
	s.w.WriteHeader(http.StatusOK)
	inProg := s.buildResponseObject("in_progress", []any{}, nil, nil)
	if err := s.emit("response.created", map[string]any{"response": inProg}); err != nil {
		return err
	}
	return s.emit("response.in_progress", map[string]any{"response": inProg})
}

func (s *responsesStreamState) onChunk(chunk provider.Chunk) error {
	if chunk.FinishReason != "" {
		s.finishReason = chunk.FinishReason
	}
	if chunk.Usage != nil {
		s.usage = *chunk.Usage
		s.sawUsage = true
	}

	if chunk.ReasoningDelta != "" {
		if err := s.ensureStarted(); err != nil {
			return err
		}
		if !s.reasoningOpen && !s.msgOpen && len(s.toolOrder) == 0 {
			s.reasoningOpen = true
			s.reasoningID = fmt.Sprintf("rs_%d_%d", s.created, s.nextOutIdx)
			s.reasoningIdx = s.nextOutIdx
			s.nextOutIdx++
			if s.stream {
				if err := s.emit("response.output_item.added", map[string]any{
					"output_index": s.reasoningIdx,
					"item": map[string]any{
						"id":      s.reasoningID,
						"type":    "reasoning",
						"summary": []any{},
					},
				}); err != nil {
					return err
				}
				if err := s.emit("response.reasoning_summary_part.added", map[string]any{
					"item_id":       s.reasoningID,
					"output_index":  s.reasoningIdx,
					"summary_index": 0,
					"part":          map[string]any{"type": "summary_text", "text": ""},
				}); err != nil {
					return err
				}
			}
		}
		if s.reasoningOpen {
			s.reasoningBuf.WriteString(chunk.ReasoningDelta)
			if s.stream {
				if err := s.emit("response.reasoning_summary_text.delta", map[string]any{
					"item_id":       s.reasoningID,
					"output_index":  s.reasoningIdx,
					"summary_index": 0,
					"delta":         chunk.ReasoningDelta,
				}); err != nil {
					return err
				}
			}
		}
	}

	if chunk.Delta != "" {
		if err := s.ensureStarted(); err != nil {
			return err
		}
		if err := s.closeReasoningIfOpen(); err != nil {
			return err
		}
		if !s.msgOpen {
			s.msgOpen = true
			s.msgID = fmt.Sprintf("msg_%d_%d", s.created, s.nextOutIdx)
			s.msgIdx = s.nextOutIdx
			s.nextOutIdx++
			if s.stream {
				if err := s.emit("response.output_item.added", map[string]any{
					"output_index": s.msgIdx,
					"item": map[string]any{
						"id":      s.msgID,
						"type":    "message",
						"status":  "in_progress",
						"role":    "assistant",
						"content": []any{},
					},
				}); err != nil {
					return err
				}
				if err := s.emit("response.content_part.added", map[string]any{
					"item_id":       s.msgID,
					"output_index":  s.msgIdx,
					"content_index": 0,
					"part":          map[string]any{"type": "output_text", "text": "", "annotations": []any{}},
				}); err != nil {
					return err
				}
			}
		}
		s.msgBuf.WriteString(chunk.Delta)
		if s.stream {
			if err := s.emit("response.output_text.delta", map[string]any{
				"response_id":   s.respID,
				"item_id":       s.msgID,
				"output_index":  s.msgIdx,
				"content_index": 0,
				"delta":         chunk.Delta,
			}); err != nil {
				return err
			}
		}
	}

	if len(chunk.ToolCalls) > 0 {
		if err := s.ensureStarted(); err != nil {
			return err
		}
		if err := s.closeReasoningIfOpen(); err != nil {
			return err
		}
		if err := s.closeMessageIfOpen(); err != nil {
			return err
		}
		for _, tc := range chunk.ToolCalls {
			ts, exists := s.toolStates[tc.Index]
			if !exists {
				ts = &toolOutputState{index: tc.Index}
				s.toolStates[tc.Index] = ts
				s.toolOrder = append(s.toolOrder, tc.Index)
			}
			if tc.ID != "" && ts.callID == "" {
				ts.callID = sanitizeCallID(tc.ID)
			}
			if tc.Function.Name != "" && ts.name == "" {
				ts.name = tc.Function.Name
				ts.isCustom = s.customTools[ts.name]
			}
			if !ts.added && ts.name != "" {
				if ts.callID == "" {
					ts.callID = fmt.Sprintf("call_%d_%d", s.created, tc.Index)
				}
				ts.outputIndex = s.nextOutIdx
				s.nextOutIdx++
				if ts.isCustom {
					ts.itemID = fmt.Sprintf("ctc_%d_%d", s.created, ts.outputIndex)
				} else {
					ts.itemID = fmt.Sprintf("fc_%d_%d", s.created, ts.outputIndex)
				}
				ts.added = true
				if s.stream {
					if ts.isCustom {
						if err := s.emit("response.output_item.added", map[string]any{
							"output_index": ts.outputIndex,
							"item": map[string]any{
								"id":      ts.itemID,
								"type":    "custom_tool_call",
								"status":  "in_progress",
								"call_id": ts.callID,
								"name":    ts.name,
								"input":   "",
							},
						}); err != nil {
							return err
						}
					} else {
						if err := s.emit("response.output_item.added", map[string]any{
							"output_index": ts.outputIndex,
							"item": map[string]any{
								"id":        ts.itemID,
								"type":      "function_call",
								"status":    "in_progress",
								"call_id":   ts.callID,
								"name":      ts.name,
								"arguments": "",
							},
						}); err != nil {
							return err
						}
					}
				}
			}
			if tc.Function.Arguments != "" {
				ts.argsBuf.WriteString(tc.Function.Arguments)
				if ts.added && s.stream {
					if ts.isCustom {
						if delta := ts.customUnwrap.Feed(tc.Function.Arguments); delta != "" {
							if err := s.emit("response.custom_tool_call_input.delta", map[string]any{
								"item_id":      ts.itemID,
								"output_index": ts.outputIndex,
								"delta":        delta,
							}); err != nil {
								return err
							}
						}
					} else {
						if err := s.emit("response.function_call_arguments.delta", map[string]any{
							"item_id":      ts.itemID,
							"output_index": ts.outputIndex,
							"call_id":      ts.callID,
							"delta":        tc.Function.Arguments,
						}); err != nil {
							return err
						}
					}
				}
			}
		}
	}

	return nil
}

func (s *responsesStreamState) closeReasoningIfOpen() error {
	if !s.reasoningOpen {
		return nil
	}
	s.reasoningOpen = false
	full := s.reasoningBuf.String()
	item := map[string]any{
		"id":   s.reasoningID,
		"type": "reasoning",
		"summary": []any{
			map[string]any{"type": "summary_text", "text": full},
		},
	}
	s.finalItems = append(s.finalItems, item)
	if !s.stream {
		return nil
	}
	if err := s.emit("response.reasoning_summary_text.done", map[string]any{
		"item_id":       s.reasoningID,
		"output_index":  s.reasoningIdx,
		"summary_index": 0,
		"text":          full,
	}); err != nil {
		return err
	}
	if err := s.emit("response.reasoning_summary_part.done", map[string]any{
		"item_id":       s.reasoningID,
		"output_index":  s.reasoningIdx,
		"summary_index": 0,
		"part":          map[string]any{"type": "summary_text", "text": full},
	}); err != nil {
		return err
	}
	return s.emit("response.output_item.done", map[string]any{
		"output_index": s.reasoningIdx,
		"item":         item,
	})
}

func (s *responsesStreamState) closeMessageIfOpen() error {
	if !s.msgOpen {
		return nil
	}
	s.msgOpen = false
	full := s.msgBuf.String()
	part := map[string]any{
		"type":        "output_text",
		"text":        full,
		"annotations": []any{},
	}
	msgStatus := "completed"
	if mapIncompleteReason(s.finishReason) != "" {
		msgStatus = "incomplete"
	}
	item := map[string]any{
		"id":      s.msgID,
		"type":    "message",
		"status":  msgStatus,
		"role":    "assistant",
		"content": []any{part},
	}
	s.finalItems = append(s.finalItems, item)
	if !s.stream {
		return nil
	}
	if err := s.emit("response.output_text.done", map[string]any{
		"response_id":   s.respID,
		"item_id":       s.msgID,
		"output_index":  s.msgIdx,
		"content_index": 0,
		"text":          full,
	}); err != nil {
		return err
	}
	if err := s.emit("response.content_part.done", map[string]any{
		"item_id":       s.msgID,
		"output_index":  s.msgIdx,
		"content_index": 0,
		"part":          part,
	}); err != nil {
		return err
	}
	return s.emit("response.output_item.done", map[string]any{
		"output_index": s.msgIdx,
		"item":         item,
	})
}

func (s *responsesStreamState) finish() map[string]any {
	_ = s.ensureStarted()
	_ = s.closeReasoningIfOpen()
	_ = s.closeMessageIfOpen()

	sort.Ints(s.toolOrder)
	for _, idx := range s.toolOrder {
		ts := s.toolStates[idx]
		if ts == nil || ts.name == "" {
			continue
		}
		rawArgs := ts.argsBuf.String()
		if rawArgs == "" {
			rawArgs = "{}"
		}
		if ts.isCustom {
			fullInput, streamedSoFar := extractCustomToolInput(rawArgs, &ts.customUnwrap)
			if s.stream {
				if rem := strings.TrimPrefix(fullInput, streamedSoFar); rem != "" && streamedSoFar == "" {
					_ = s.emit("response.custom_tool_call_input.delta", map[string]any{
						"item_id":      ts.itemID,
						"output_index": ts.outputIndex,
						"delta":        rem,
					})
				}
				_ = s.emit("response.custom_tool_call_input.done", map[string]any{
					"item_id":      ts.itemID,
					"output_index": ts.outputIndex,
					"input":        fullInput,
				})
			}
			item := map[string]any{
				"id":      ts.itemID,
				"type":    "custom_tool_call",
				"status":  "completed",
				"call_id": ts.callID,
				"name":    ts.name,
				"input":   fullInput,
			}
			s.finalItems = append(s.finalItems, item)
			if s.stream {
				_ = s.emit("response.output_item.done", map[string]any{
					"output_index": ts.outputIndex,
					"item":         item,
				})
			}
		} else {
			if s.stream {
				_ = s.emit("response.function_call_arguments.done", map[string]any{
					"item_id":      ts.itemID,
					"output_index": ts.outputIndex,
					"call_id":      ts.callID,
					"name":         ts.name,
					"arguments":    rawArgs,
				})
			}
			item := map[string]any{
				"id":        ts.itemID,
				"type":      "function_call",
				"status":    "completed",
				"call_id":   ts.callID,
				"name":      ts.name,
				"arguments": rawArgs,
			}
			s.finalItems = append(s.finalItems, item)
			if s.stream {
				_ = s.emit("response.output_item.done", map[string]any{
					"output_index": ts.outputIndex,
					"item":         item,
				})
			}
		}
	}

	usageMap := map[string]any{
		"input_tokens":  0,
		"output_tokens": 0,
		"total_tokens":  0,
		"input_tokens_details": map[string]any{
			"cached_tokens": 0,
		},
		"output_tokens_details": map[string]any{
			"reasoning_tokens": 0,
		},
	}
	if s.sawUsage {
		usageMap["input_tokens"] = s.usage.InputTokens
		usageMap["output_tokens"] = s.usage.OutputTokens
		usageMap["total_tokens"] = s.usage.InputTokens + s.usage.OutputTokens
		usageMap["input_tokens_details"] = map[string]any{
			"cached_tokens": s.usage.CachedInputTokens,
		}
	}
	incompleteReason := mapIncompleteReason(s.finishReason)
	if incompleteReason != "" {
		details := map[string]any{"reason": incompleteReason}
		incomplete := s.buildResponseObject("incomplete", s.finalItems, usageMap, details)
		if s.stream {
			_ = s.emit("response.incomplete", map[string]any{"response": incomplete})
		}
		return incomplete
	}

	completed := s.buildResponseObject("completed", s.finalItems, usageMap, nil)
	if s.stream {
		_ = s.emit("response.completed", map[string]any{"response": completed})
	}
	return completed
}

func mapIncompleteReason(finishReason string) string {
	switch strings.ToLower(strings.TrimSpace(finishReason)) {
	case "length", "max_tokens", "max_output_tokens":
		return "max_output_tokens"
	case "content_filter", "refusal":
		return "content_filter"
	default:
		return ""
	}
}

func (s *responsesStreamState) emitFailed(err error) {
	code := provider.UpstreamCode(err)
	if code == "" {
		code = "provider_unavailable"
	}
	failed := s.buildResponseObject("failed", s.finalItems, nil, nil)
	failed["error"] = map[string]any{
		"code":    code,
		"message": code,
	}
	_ = s.emit("response.failed", map[string]any{"response": failed})
}

func (s *responsesStreamState) buildResponseObject(status string, output []any, usage map[string]any, incompleteDetails map[string]any) map[string]any {
	if output == nil {
		output = []any{}
	}
	obj := map[string]any{
		"id":                 s.respID,
		"object":             "response",
		"created_at":         s.created,
		"status":             status,
		"model":              s.model,
		"output":             output,
		"usage":              usage,
		"incomplete_details": nil,
	}
	if incompleteDetails != nil {
		obj["incomplete_details"] = incompleteDetails
	}
	return obj
}

func (s *responsesStreamState) emit(event string, fields map[string]any) error {
	payload := make(map[string]any, len(fields)+2)
	for k, v := range fields {
		payload[k] = v
	}
	payload["type"] = event
	payload["sequence_number"] = s.seq
	s.seq++
	return writeResponseEvent(s.w, event, payload)
}

func writeResponseEvent(w http.ResponseWriter, event string, payload any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data); err != nil {
		return err
	}
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	return nil
}

// customInputUnwrapper incrementally extracts the string value of `{"input":"..."}`
// from streamed JSON function arguments so Codex receives live
// `response.custom_tool_call_input.delta` events.
type customInputUnwrapper struct {
	state       int // 0=seeking "input":", 1=in string, 2=done, 3=fallback
	prefixBuf   strings.Builder
	escapeBuf   string
	highSurr    rune
	emittedText strings.Builder
}

var inputFieldStartRe = regexp.MustCompile(`^\s*\{\s*"input"\s*:\s*"`)

func (u *customInputUnwrapper) Feed(chunk string) string {
	if u.state == 2 || u.state == 3 || chunk == "" {
		return ""
	}
	if u.state == 0 {
		u.prefixBuf.WriteString(chunk)
		cur := u.prefixBuf.String()
		loc := inputFieldStartRe.FindStringIndex(cur)
		if loc != nil {
			u.state = 1
			rest := cur[loc[1]:]
			u.prefixBuf.Reset()
			return u.consumeStringChars(rest)
		}
		if len(cur) > 64 {
			// Model used a key order/name other than `{"input":"...`; defer to final unmarshal.
			u.state = 3
		}
		return ""
	}
	return u.consumeStringChars(chunk)
}

func (u *customInputUnwrapper) consumeStringChars(s string) string {
	var out strings.Builder
	data := u.escapeBuf + s
	u.escapeBuf = ""

	for i := 0; i < len(data); {
		ch := data[i]
		if ch == '"' {
			u.state = 2
			break
		}
		if ch != '\\' {
			if u.highSurr != 0 {
				out.WriteRune(utf8.RuneError)
				u.highSurr = 0
			}
			r, width := utf8.DecodeRuneInString(data[i:])
			if r == utf8.RuneError && width == 1 && i+4 > len(data) && !utf8.FullRuneInString(data[i:]) {
				u.escapeBuf = data[i:]
				break
			}
			out.WriteString(data[i : i+width])
			i += width
			continue
		}
		if i+1 >= len(data) {
			u.escapeBuf = data[i:]
			break
		}
		esc := data[i+1]
		switch esc {
		case '"', '\\', '/':
			if u.highSurr != 0 {
				out.WriteRune(utf8.RuneError)
				u.highSurr = 0
			}
			out.WriteByte(esc)
			i += 2
		case 'b':
			out.WriteByte('\b')
			i += 2
		case 'f':
			out.WriteByte('\f')
			i += 2
		case 'n':
			out.WriteByte('\n')
			i += 2
		case 'r':
			out.WriteByte('\r')
			i += 2
		case 't':
			out.WriteByte('\t')
			i += 2
		case 'u':
			if i+6 > len(data) {
				u.escapeBuf = data[i:]
				i = len(data)
				continue
			}
			code, err := strconv.ParseUint(data[i+2:i+6], 16, 16)
			if err != nil {
				out.WriteRune(utf8.RuneError)
				i += 6
				continue
			}
			r := rune(code)
			if utf16.IsSurrogate(r) {
				if u.highSurr == 0 {
					u.highSurr = r
				} else {
					out.WriteRune(utf16.DecodeRune(u.highSurr, r))
					u.highSurr = 0
				}
			} else {
				if u.highSurr != 0 {
					out.WriteRune(utf8.RuneError)
					u.highSurr = 0
				}
				out.WriteRune(r)
			}
			i += 6
		default:
			out.WriteByte(esc)
			i += 2
		}
	}
	res := out.String()
	u.emittedText.WriteString(res)
	return res
}

func extractCustomToolInput(rawArgs string, unwrap *customInputUnwrapper) (string, string) {
	streamed := ""
	if unwrap != nil {
		streamed = unwrap.emittedText.String()
	}
	var obj map[string]any
	if json.Unmarshal([]byte(rawArgs), &obj) == nil && obj != nil {
		for _, key := range []string{"input", "patch", "content", "command", "code"} {
			if s, ok := obj[key].(string); ok {
				return s, streamed
			}
		}
		if len(obj) == 1 {
			for _, v := range obj {
				if s, ok := v.(string); ok {
					return s, streamed
				}
			}
		}
	}
	if streamed != "" {
		return streamed, streamed
	}
	var direct string
	if json.Unmarshal([]byte(rawArgs), &direct) == nil {
		return direct, streamed
	}
	return rawArgs, streamed
}
