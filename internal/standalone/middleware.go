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
)

const (
	middlewareBodyLimit    = provider.MaxAgentBodyBytes
	middlewarePromptLimit  = 8 << 10
	middlewareMappingLimit = 100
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

func (m *Manager) storeMiddleware(settings catalog.MiddlewareSettings) {
	copy := settings
	copy.ModelMappings = copyMiddlewareMappings(settings.ModelMappings)
	m.middlewareSettings.Store(&copy)
}

func (m *Manager) MiddlewareSettings() catalog.MiddlewareSettings {
	settings := m.middlewareSettings.Load()
	if settings == nil {
		return defaultMiddlewareSettings()
	}
	copy := *settings
	copy.ModelMappings = copyMiddlewareMappings(settings.ModelMappings)
	return copy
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

func copyMiddlewareMappings(value map[string]string) map[string]string {
	out := make(map[string]string, len(value))
	for key, item := range value {
		out[key] = item
	}
	return out
}

// middlewareGuard rewrites requests before privacy masking and before quota,
// routing or provider decoding. It intentionally operates on protocol JSON so
// Chat Completions, Anthropic Messages and the Responses subset share policy.
func (a *App) middlewareGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
		if !changed {
			r.Body = io.NopCloser(bytes.NewReader(raw))
			r.ContentLength = int64(len(raw))
			next.ServeHTTP(w, r)
			return
		}
		encoded, err := json.Marshal(document)
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, "middleware_rewrite_failed")
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(encoded))
		r.ContentLength = int64(len(encoded))
		next.ServeHTTP(w, r)
	})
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
