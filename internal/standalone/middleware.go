package standalone

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"agentmesh/internal/catalog"
	"agentmesh/internal/provider"
	"agentmesh/internal/router"
)

const (
	middlewareBodyLimit    = provider.MaxAgentBodyBytes
	middlewarePromptLimit  = 8 << 10
	middlewareMappingLimit = 100
	middlewareOverrideLimit = 100
	middlewareWordLimit     = 500
)

const (
	middlewareWordGuardBlock = "block"
	middlewareWordGuardMask  = "mask"
	middlewareThinkExtract   = "extract"
	middlewareThinkInject    = "inject"
)

func defaultMiddlewareSettings() catalog.MiddlewareSettings {
	return catalog.MiddlewareSettings{ModelMappings: map[string]string{}}
}

func (m *Manager) loadMiddleware(ctx context.Context) {
	settings, err := catalog.GetMiddlewareSettings(ctx, m.store.DB)
	if err != nil {
		settings = defaultMiddlewareSettings()
	}
	m.storeMiddleware(settings)
}

func (m *Manager) SaveMiddlewareSettings(ctx context.Context, input catalog.MiddlewareSettings) (catalog.MiddlewareSettings, error) {
	settings, err := normalizeMiddlewareSettings(input, m.Snapshot())
	if err != nil {
		return catalog.MiddlewareSettings{}, err
	}
	settings.UpdatedAt = time.Now().UTC()
	if err := catalog.SaveMiddlewareSettings(ctx, m.store.DB, settings); err != nil {
		return catalog.MiddlewareSettings{}, err
	}
	m.storeMiddleware(settings)
	return settings, nil
}

func normalizeMiddlewareSettings(settings catalog.MiddlewareSettings, snapshot *Snapshot) (catalog.MiddlewareSettings, error) {
	if settings.ModelMappings == nil {
		settings.ModelMappings = map[string]string{}
	}
	if len(settings.ModelMappings) > middlewareMappingLimit {
		return catalog.MiddlewareSettings{}, errors.New("middleware_mappings_limit")
	}
	normalized := make(map[string]string, len(settings.ModelMappings))
	for source, target := range settings.ModelMappings {
		source, target = strings.TrimSpace(source), strings.TrimSpace(target)
		if source == "" || target == "" {
			return catalog.MiddlewareSettings{}, errors.New("middleware_mapping_empty")
		}
		if source == target {
			return catalog.MiddlewareSettings{}, errors.New("middleware_mapping_cycle")
		}
		normalized[source] = target
	}
	settings.ModelMappings = normalized
	if len(settings.SystemPrompt) > middlewarePromptLimit {
		return catalog.MiddlewareSettings{}, errors.New("middleware_prompt_too_large")
	}
	overrides, err := normalizeParamOverrides(settings.ParamOverrides, snapshot)
	if err != nil {
		return catalog.MiddlewareSettings{}, err
	}
	settings.ParamOverrides = overrides
	wordGuard, err := normalizeWordGuard(settings.WordGuard)
	if err != nil {
		return catalog.MiddlewareSettings{}, err
	}
	settings.WordGuard = wordGuard
	if settings.ThinkTags.Mode == "" {
		settings.ThinkTags.Mode = middlewareThinkExtract
	}
	if settings.ThinkTags.Enabled && settings.ThinkTags.Mode != middlewareThinkExtract && settings.ThinkTags.Mode != middlewareThinkInject {
		return catalog.MiddlewareSettings{}, errors.New("middleware_think_tags_mode_invalid")
	}
	if snapshot != nil {
		for _, target := range normalized {
			if _, ok := snapshot.Models[target]; ok {
				continue
			}
			if _, ok := snapshot.Groups[target]; !ok {
				return catalog.MiddlewareSettings{}, fmt.Errorf("middleware_mapping_target_invalid: %s", target)
			}
		}
	}
	return settings, nil
}

func normalizeParamOverrides(rules []catalog.ParamOverrideRule, snapshot *Snapshot) ([]catalog.ParamOverrideRule, error) {
	if len(rules) > middlewareOverrideLimit {
		return nil, errors.New("middleware_param_overrides_limit")
	}
	out := make([]catalog.ParamOverrideRule, 0, len(rules))
	for _, rule := range rules {
		rule.MatchModel = strings.TrimSpace(rule.MatchModel)
		rule.MatchAgent = strings.TrimSpace(rule.MatchAgent)
		rule.Action = strings.ToLower(strings.TrimSpace(rule.Action))
		rule.Path = strings.TrimSpace(rule.Path)
		if rule.Action != "set" && rule.Action != "delete" {
			return nil, errors.New("middleware_param_override_action_invalid")
		}
		if rule.Path == "" || len(rule.Path) > 128 || strings.ContainsAny(rule.Path, " \t\r\n") {
			return nil, errors.New("middleware_param_override_path_invalid")
		}
		if rule.Action == "set" && len(rule.Value) == 0 {
			return nil, errors.New("middleware_param_override_value_required")
		}
		if rule.Action == "delete" {
			rule.Value = nil
		}
		if snapshot != nil && rule.MatchModel != "" {
			if _, ok := snapshot.Models[rule.MatchModel]; !ok {
				if _, ok := snapshot.Groups[rule.MatchModel]; !ok {
					return nil, errors.New("middleware_param_override_target_invalid")
				}
			}
		}
		out = append(out, rule)
	}
	return out, nil
}

func normalizeWordGuard(settings catalog.WordGuardSettings) (catalog.WordGuardSettings, error) {
	settings.Action = strings.ToLower(strings.TrimSpace(settings.Action))
	if settings.Action == "" {
		settings.Action = middlewareWordGuardBlock
	}
	if settings.Action != middlewareWordGuardBlock && settings.Action != middlewareWordGuardMask {
		return catalog.WordGuardSettings{}, errors.New("middleware_word_guard_action_invalid")
	}
	if len(settings.Words) > middlewareWordLimit {
		return catalog.WordGuardSettings{}, errors.New("middleware_word_guard_limit")
	}
	if len(settings.Replacement) > 64 {
		return catalog.WordGuardSettings{}, errors.New("middleware_word_guard_replacement_invalid")
	}
	seen := map[string]bool{}
	words := make([]string, 0, len(settings.Words))
	for _, word := range settings.Words {
		word = strings.TrimSpace(word)
		if word == "" || len(word) > 128 || seen[word] {
			continue
		}
		seen[word] = true
		words = append(words, word)
	}
	settings.Words = words
	if settings.Enabled && len(settings.Words) == 0 {
		return catalog.WordGuardSettings{}, errors.New("middleware_word_guard_words_required")
	}
	return settings, nil
}

func copyMiddlewareMappings(value map[string]string) map[string]string {
	out := make(map[string]string, len(value))
	for key, item := range value {
		out[key] = item
	}
	return out
}

func (m *Manager) storeMiddleware(settings catalog.MiddlewareSettings) {
	copy := settings
	copy.ModelMappings = copyMiddlewareMappings(settings.ModelMappings)
	copy.ParamOverrides = append([]catalog.ParamOverrideRule(nil), settings.ParamOverrides...)
	copy.WordGuard.Words = append([]string(nil), settings.WordGuard.Words...)
	m.middlewareSettings.Store(&copy)
}

func (m *Manager) MiddlewareSettings() catalog.MiddlewareSettings {
	settings := m.middlewareSettings.Load()
	if settings == nil {
		return defaultMiddlewareSettings()
	}
	copy := *settings
	copy.ModelMappings = copyMiddlewareMappings(settings.ModelMappings)
	copy.ParamOverrides = append([]catalog.ParamOverrideRule(nil), settings.ParamOverrides...)
	copy.WordGuard.Words = append([]string(nil), settings.WordGuard.Words...)
	return copy
}

// middlewareGuard rewrites requests before privacy masking and before quota,
// routing or provider decoding. It intentionally operates on protocol JSON so
// Chat Completions, Anthropic Messages and the Responses subset share policy.
func (a *App) middlewareGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = a.withSessionAffinity(r)
		r = a.withRouteContext(r)
		settings := a.manager.MiddlewareSettings()
		if !settings.Enabled || r.Method != http.MethodPost || r.Body == nil {
			next.ServeHTTP(w, r)
			return
		}
		if r.Header.Get("Content-Encoding") != "" {
			writeError(w, http.StatusUnsupportedMediaType, "middleware_content_encoding_unsupported")
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, middlewareBodyLimit+1))
		_ = r.Body.Close()
		if err != nil {
			writeError(w, http.StatusBadRequest, "request_body_unreadable")
			return
		}
		if len(raw) > middlewareBodyLimit {
			writeError(w, http.StatusRequestEntityTooLarge, "request_too_large")
			return
		}
		if len(bytes.TrimSpace(raw)) == 0 {
			r.Body = io.NopCloser(bytes.NewReader(raw))
			r.ContentLength = int64(len(raw))
			next.ServeHTTP(w, r)
			return
		}
		var document map[string]json.RawMessage
		if err := json.Unmarshal(raw, &document); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_json")
			return
		}
		changed := false
		if strings.HasPrefix(r.URL.Path, "/v1beta/models/") {
			rawPath := r.URL.EscapedPath()
			if rawPath == "" {
				rawPath = r.URL.Path
			}
			if modelName, action, ok := parseGeminiModelAction(rawPath); ok {
				if target, mapped := settings.ModelMappings[modelName]; mapped && target != modelName {
					r.URL.Path = "/v1beta/models/" + target + ":" + action
					r.URL.RawPath = ""
				}
			}
		}
		if model, ok := document["model"]; ok {
			var modelName string
			if json.Unmarshal(model, &modelName) == nil && modelName != "" {
				if target, mapped := settings.ModelMappings[modelName]; mapped && target != modelName {
					encoded, err := json.Marshal(target)
					if err != nil {
						writeError(w, http.StatusUnprocessableEntity, "middleware_mapping_failed")
						return
					}
					document["model"] = encoded
					changed = true
				}
			}
		}
		if settings.SystemPrompt != "" {
			if changed, err = injectMiddlewarePrompt(r.URL.Path, document, settings.SystemPrompt, changed); err != nil {
				writeError(w, http.StatusUnprocessableEntity, "middleware_prompt_failed")
				return
			}
		}
		requestModel := rawString(document["model"])
		agentID := strings.TrimSpace(r.Header.Get("User-Agent"))
		changed = applyParamOverrides(document, settings.ParamOverrides, requestModel, agentID) || changed
		if settings.WordGuard.Enabled && len(settings.WordGuard.Words) > 0 {
			encodedDocument, err := json.Marshal(document)
			if err != nil {
				writeError(w, http.StatusUnprocessableEntity, "middleware_rewrite_failed")
				return
			}
			var tree any
			decoder := json.NewDecoder(bytes.NewReader(encodedDocument))
			decoder.UseNumber()
			if err := decoder.Decode(&tree); err != nil {
				writeError(w, http.StatusUnprocessableEntity, "middleware_rewrite_failed")
				return
			}
			if settings.WordGuard.Action == middlewareWordGuardBlock {
				if wordGuardContainsJSON(tree, settings.WordGuard.Words) {
					writeError(w, http.StatusUnprocessableEntity, "middleware_word_guard_blocked")
					return
				}
			} else if wordGuardMaskJSON(tree, settings.WordGuard.Words, settings.WordGuard.Replacement) {
				encodedDocument, err = json.Marshal(tree)
				if err != nil {
					writeError(w, http.StatusUnprocessableEntity, "middleware_rewrite_failed")
					return
				}
				if err := json.Unmarshal(encodedDocument, &document); err != nil {
					writeError(w, http.StatusUnprocessableEntity, "middleware_rewrite_failed")
					return
				}
				changed = true
			}
		}
		if !changed {
			r.Body = io.NopCloser(bytes.NewReader(raw))
			r.ContentLength = int64(len(raw))
                        responseWriter := a.middlewareResponseWriter(w, settings)
                        next.ServeHTTP(responseWriter, r)
                        if finisher, ok := responseWriter.(interface{ Finish() }); ok {
                                finisher.Finish()
                        }
                        return
		}
		encoded, err := json.Marshal(document)
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, "middleware_rewrite_failed")
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(encoded))
		r.ContentLength = int64(len(encoded))
		responseWriter := a.middlewareResponseWriter(w, settings)
		next.ServeHTTP(responseWriter, r)
		if finisher, ok := responseWriter.(interface{ Finish() }); ok {
			finisher.Finish()
		}
	})
}

func applyParamOverrides(document map[string]json.RawMessage, rules []catalog.ParamOverrideRule, model, agent string) bool {
	changed := false
	for _, rule := range rules {
		if rule.MatchModel != "" && rule.MatchModel != model {
			continue
		}
		if rule.MatchAgent != "" && !strings.Contains(strings.ToLower(agent), strings.ToLower(rule.MatchAgent)) {
			continue
		}
		switch rule.Action {
		case "delete":
			if _, ok := document[rule.Path]; ok {
				delete(document, rule.Path)
				changed = true
			}
		case "set":
			document[rule.Path] = append(json.RawMessage(nil), rule.Value...)
			changed = true
		}
	}
	return changed
}

func wordGuardContainsJSON(value any, words []string) bool {
	switch current := value.(type) {
	case string:
		lowered := strings.ToLower(current)
		for _, word := range words {
			if strings.Contains(lowered, strings.ToLower(word)) {
				return true
			}
		}
		return false
	case []any:
		for _, item := range current {
			if wordGuardContainsJSON(item, words) {
				return true
			}
		}
	case map[string]any:
		for _, item := range current {
			if wordGuardContainsJSON(item, words) {
				return true
			}
		}
	}
	return false
}

func wordGuardMaskJSON(value any, words []string, replacement string) bool {
	changed := false
	switch current := value.(type) {
	case string:
		return false
	case []any:
		for index, item := range current {
			if text, ok := item.(string); ok {
				masked, hit := wordGuardMaskText(text, words, replacement)
				if hit {
					current[index] = masked
					changed = true
				}
				continue
			}
			if wordGuardMaskJSON(item, words, replacement) {
				changed = true
			}
		}
	case map[string]any:
		for key, item := range current {
			if text, ok := item.(string); ok {
				masked, hit := wordGuardMaskText(text, words, replacement)
				if hit {
					current[key] = masked
					changed = true
				}
				continue
			}
			if wordGuardMaskJSON(item, words, replacement) {
				changed = true
			}
		}
	}
	return changed
}

func wordGuardMaskText(text string, words []string, replacement string) (string, bool) {
	if replacement == "" {
		replacement = "[REDACTED]"
	}
	changed := false
	for _, word := range words {
		if word == "" {
			continue
		}
		if strings.Contains(strings.ToLower(text), strings.ToLower(word)) {
			text = replaceFold(text, word, replacement)
			changed = true
		}
	}
	return text, changed
}

func replaceFold(text, old, replacement string) string {
	lowered := strings.ToLower(text)
	target := strings.ToLower(old)
	var builder strings.Builder
	for {
		index := strings.Index(lowered, target)
		if index < 0 {
			builder.WriteString(text)
			return builder.String()
		}
		builder.WriteString(text[:index])
		builder.WriteString(replacement)
		text = text[index+len(old):]
		lowered = lowered[index+len(old):]
	}
}

func (a *App) withSessionAffinity(r *http.Request) *http.Request {
	sessionID := strings.TrimSpace(r.Header.Get("X-Zamap-Session-ID"))
	if sessionID == "" && a.manager.AffinityEnabled() && r.Method == http.MethodPost && r.Body != nil &&
		r.ContentLength >= 0 && r.ContentLength <= middlewareBodyLimit &&
		r.Header.Get("Content-Encoding") == "" &&
		(strings.HasSuffix(r.URL.Path, "/chat/completions") || r.URL.Path == "/v1/messages" ||
			r.URL.Path == "/v1/responses") {
		raw, err := io.ReadAll(io.LimitReader(r.Body, middlewareBodyLimit+1))
		if err == nil {
			r.Body = io.NopCloser(bytes.NewReader(raw))
			r.ContentLength = int64(len(raw))
			sessionID = sessionIDFromJSON(raw)
		}
	}
	if sessionID == "" {
		return r
	}
	return r.WithContext(router.WithSessionID(r.Context(), sessionID))
}

func sessionIDFromJSON(raw []byte) string {
	var document map[string]json.RawMessage
	if json.Unmarshal(raw, &document) != nil {
		return ""
	}
	for _, name := range []string{"prompt_cache_key", "session_id", "conversation_id"} {
		if value := rawString(document[name]); value != "" {
			return value
		}
	}
	if metadata, ok := document["metadata"]; ok {
		var fields map[string]json.RawMessage
		if json.Unmarshal(metadata, &fields) == nil {
			if value := rawString(fields["session_id"]); value != "" {
				return value
			}
			if value := rawString(fields["conversation_id"]); value != "" {
				return value
			}
		}
	}
	return ""
}

func rawString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var value string
	if json.Unmarshal(raw, &value) == nil {
		return strings.TrimSpace(value)
	}
	return ""
}

func injectMiddlewarePrompt(path string, document map[string]json.RawMessage, prompt string, changed bool) (bool, error) {
	if path == "/v1/messages" {
		return injectAnthropicMiddlewarePrompt(document, prompt, changed)
	}
	if strings.HasPrefix(path, "/v1beta/models/") {
		return injectGeminiMiddlewarePrompt(document, prompt, changed)
	}
	if raw, ok := document["messages"]; ok {
		var messages []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &messages); err != nil {
			return changed, err
		}
		row := map[string]json.RawMessage{"role": []byte(`"system"`), "content": []byte(``)}
		encodedContent, err := json.Marshal(prompt)
		if err != nil {
			return changed, err
		}
		row["content"] = encodedContent
		messages = append([]map[string]json.RawMessage{row}, messages...)
		encodedMessages, err := json.Marshal(messages)
		if err != nil {
			return changed, err
		}
		document["messages"] = encodedMessages
		return true, nil
	}
	if raw, ok := document["input"]; ok {
		var rows []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &rows); err == nil {
			row := map[string]json.RawMessage{"role": []byte(`"system"`), "content": []byte(``)}
			encodedContent, err := json.Marshal(prompt)
			if err != nil {
				return changed, err
			}
			row["content"] = encodedContent
			rows = append([]map[string]json.RawMessage{row}, rows...)
			encodedInput, err := json.Marshal(rows)
			if err != nil {
				return changed, err
			}
			document["input"] = encodedInput
			return true, nil
		}
		var text string
		if err := json.Unmarshal(raw, &text); err == nil {
			encodedInput, err := json.Marshal([]provider.Message{{Role: "system", Content: prompt}, {Role: "user", Content: text}})
			if err != nil {
				return changed, err
			}
			document["input"] = encodedInput
			return true, nil
		}
		return changed, errors.New("middleware_prompt_input_invalid")
	}
	if _, ok := document["system"]; ok {
		return changed, nil
	}
	encodedPrompt, err := json.Marshal(prompt)
	if err != nil {
		return changed, err
	}
	document["system"] = encodedPrompt
	return true, nil
}

func injectAnthropicMiddlewarePrompt(document map[string]json.RawMessage, prompt string, changed bool) (bool, error) {
	if raw, exists := document["system"]; exists && len(bytes.TrimSpace(raw)) > 0 {
		var text string
		if json.Unmarshal(raw, &text) == nil {
			encoded, err := json.Marshal(prompt + "\n\n" + text)
			if err != nil {
				return changed, err
			}
			document["system"] = encoded
			return true, nil
		}
		var blocks []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &blocks); err != nil {
			return changed, err
		}
		block := map[string]json.RawMessage{
			"type": []byte(`"text"`),
			"text": []byte(``), // replaced below
		}
		encodedText, err := json.Marshal(prompt)
		if err != nil {
			return changed, err
		}
		block["text"] = encodedText
		blocks = append([]map[string]json.RawMessage{block}, blocks...)
		encoded, err := json.Marshal(blocks)
		if err != nil {
			return changed, err
		}
		document["system"] = encoded
		return true, nil
	}
	encoded, err := json.Marshal(prompt)
	if err != nil {
		return changed, err
	}
	document["system"] = encoded
	return true, nil
}

func injectGeminiMiddlewarePrompt(document map[string]json.RawMessage, prompt string, changed bool) (bool, error) {
	partBytes, err := json.Marshal(map[string]string{"text": prompt})
	if err != nil {
		return changed, err
	}
	if raw, exists := document["systemInstruction"]; exists && len(bytes.TrimSpace(raw)) > 0 {
		var sys map[string]json.RawMessage
		if err := json.Unmarshal(raw, &sys); err != nil {
			return changed, err
		}
		var parts []json.RawMessage
		if rawParts, ok := sys["parts"]; ok && len(bytes.TrimSpace(rawParts)) > 0 {
			if err := json.Unmarshal(rawParts, &parts); err != nil {
				return changed, err
			}
		}
		parts = append([]json.RawMessage{partBytes}, parts...)
		encodedParts, err := json.Marshal(parts)
		if err != nil {
			return changed, err
		}
		sys["parts"] = encodedParts
		encodedSys, err := json.Marshal(sys)
		if err != nil {
			return changed, err
		}
		document["systemInstruction"] = encodedSys
		return true, nil
	}
	encodedSys, err := json.Marshal(map[string]any{
		"parts": []map[string]string{{"text": prompt}},
	})
	if err != nil {
		return changed, err
	}
	document["systemInstruction"] = encodedSys
	return true, nil
}

func middlewareMappingPairs(settings catalog.MiddlewareSettings) []string {
	keys := make([]string, 0, len(settings.ModelMappings))
	for key := range settings.ModelMappings {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		out = append(out, key+"→"+settings.ModelMappings[key])
	}
	return out
}
