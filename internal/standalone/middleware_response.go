package standalone

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"

	"agentmesh/internal/catalog"
)

// middlewareResponseWriter applies the response-stage middleware (word-guard
// masking and think-tag conversion) to buffered JSON bodies and SSE frames.
// Any transformation failure fails open: the original bytes are forwarded.
type middlewareResponseWriter struct {
	http.ResponseWriter
	settings catalog.MiddlewareSettings
	mode     privacyResponseMode
	status   int
	raw      []byte
	body     bytes.Buffer
}

func (a *App) middlewareResponseWriter(w http.ResponseWriter, settings catalog.MiddlewareSettings) http.ResponseWriter {
	if !(settings.WordGuard.Enabled && settings.WordGuard.Action == middlewareWordGuardMask) && !settings.ThinkTags.Enabled {
		return w
	}
	return &middlewareResponseWriter{ResponseWriter: w, settings: settings}
}

func (w *middlewareResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *middlewareResponseWriter) detectMode() {
	if w.mode != privacyResponseUnknown {
		return
	}
	if strings.HasPrefix(strings.ToLower(w.Header().Get("Content-Type")), "text/event-stream") {
		w.mode = privacyResponseSSE
		return
	}
	w.mode = privacyResponseBuffered
}

func (w *middlewareResponseWriter) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	w.status = status
	w.detectMode()
	if w.mode == privacyResponseSSE {
		w.ResponseWriter.WriteHeader(status)
	}
}

func (w *middlewareResponseWriter) Write(payload []byte) (int, error) {
	if len(payload) == 0 {
		return 0, nil
	}
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	w.detectMode()
	if w.mode == privacyResponseSSE {
		w.raw = append(w.raw, payload...)
		w.flushSSE(false)
		return len(payload), nil
	}
	w.body.Write(payload)
	return len(payload), nil
}

func (w *middlewareResponseWriter) Flush() {
	w.detectMode()
	if w.mode == privacyResponseSSE {
		w.flushSSE(false)
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// Finish flushes any pending tail. It is invoked by the wrapping guard after
// the downstream handler returns.
func (w *middlewareResponseWriter) Finish() {
	if w == nil {
		return
	}
	w.detectMode()
	if w.mode == privacyResponseSSE {
		w.flushSSE(true)
		return
	}
	body := w.body.Bytes()
	if w.settings.WordGuard.Enabled && w.settings.WordGuard.Action == middlewareWordGuardMask {
		body = w.applyWordGuard(body)
	}
	if w.settings.ThinkTags.Enabled {
		body = w.applyThinkTags(body)
	}
	if w.status == 0 {
		w.status = http.StatusOK
	}
	w.Header().Del("Content-Length")
	w.ResponseWriter.WriteHeader(w.status)
	if len(body) > 0 {
		_, _ = w.ResponseWriter.Write(body)
	}
}

func (w *middlewareResponseWriter) flushSSE(final bool) {
	for {
		frame, rest, ok := nextSSEFrame(w.raw)
		if !ok {
			break
		}
		w.raw = rest
		w.writeFrame(frame)
	}
	if final && len(w.raw) > 0 {
		w.writeFrame(w.raw)
		w.raw = nil
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *middlewareResponseWriter) writeFrame(frame []byte) {
	transformed := frame
	if w.settings.WordGuard.Enabled && w.settings.WordGuard.Action == middlewareWordGuardMask {
		transformed = w.applyWordGuard(transformed)
	}
	if w.settings.ThinkTags.Enabled {
		transformed = w.applyThinkTags(transformed)
	}
	_, _ = w.ResponseWriter.Write(transformed)
}

func (w *middlewareResponseWriter) applyWordGuard(body []byte) []byte {
	data, ok := extractSSEData(body)
	if !ok {
		if !json.Valid(body) {
			return body
		}
	} else {
		body = data
	}
	var tree any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if decoder.Decode(&tree) != nil {
		return body
	}
	if !wordGuardMaskJSON(tree, w.settings.WordGuard.Words, w.settings.WordGuard.Replacement) {
		return body
	}
	encoded, err := json.Marshal(tree)
	if err != nil {
		return body
	}
	return encoded
}

// applyThinkTags converts between <think> blocks in content and the
// reasoning_content field, on either buffered JSON or SSE frames.
func (w *middlewareResponseWriter) applyThinkTags(body []byte) []byte {
	isSSE, data, prefix, suffix := splitSSEFrame(body)
	if isSSE && (strings.TrimSpace(string(data)) == "[DONE]" || strings.TrimSpace(string(data)) == "") {
		return body
	}
	var tree any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if decoder.Decode(&tree) != nil {
		return body
	}
	changed := convertThinkTags(tree, w.settings.ThinkTags.Mode)
	if !changed {
		return body
	}
	encoded, err := json.Marshal(tree)
	if err != nil {
		return body
	}
	if !isSSE {
		return encoded
	}
	return append(append(append([]byte{}, prefix...), encoded...), suffix...)
}

func splitSSEFrame(frame []byte) (bool, []byte, []byte, []byte) {
	separator := "\n"
	body := frame
	if bytes.HasSuffix(body, []byte("\r\n\r\n")) {
		separator = "\r\n"
		body = body[:len(body)-4]
	} else if bytes.HasSuffix(body, []byte("\n\n")) {
		body = body[:len(body)-2]
	}
	lines := strings.Split(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n")
	for index, line := range lines {
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		prefix := strings.Join(lines[:index+1], "\n")
		prefix = strings.TrimSuffix(prefix, data)
		var suffix []byte
		if index+1 < len(lines) {
			suffix = []byte("\n" + strings.Join(lines[index+1:], "\n"))
		}
		return true, []byte(data), []byte(prefix), append(suffix, []byte(separator+separator)...)
	}
	return false, body, nil, nil
}

func extractSSEData(body []byte) ([]byte, bool) {
	isSSE, data, _, _ := splitSSEFrame(body)
	if !isSSE || strings.TrimSpace(string(data)) == "[DONE]" {
		return nil, false
	}
	return data, true
}

// convertThinkTags walks every delta/message object and moves reasoning
// between inline <think> tags and the reasoning_content field.
func convertThinkTags(value any, mode string) bool {
	changed := false
	switch current := value.(type) {
	case []any:
		for _, item := range current {
			if convertThinkTags(item, mode) {
				changed = true
			}
		}
	case map[string]any:
		content, hasContent := current["content"].(string)
		reasoning, hasReasoning := current["reasoning_content"].(string)
		if mode == middlewareThinkInject {
			if hasReasoning && strings.TrimSpace(reasoning) != "" {
				tag := "<think>" + reasoning + "</think>"
				if hasContent {
					current["content"] = tag + content
				} else {
					current["content"] = tag
				}
				delete(current, "reasoning_content")
				changed = true
			}
		} else if hasContent && strings.Contains(content, "<think>") {
			extracted, rest := extractThinkContent(content)
			if extracted != "" {
				current["reasoning_content"] = extracted
				if strings.TrimSpace(rest) == "" {
					delete(current, "content")
				} else {
					current["content"] = rest
				}
				changed = true
			}
		}
		for _, item := range current {
			if convertThinkTags(item, mode) {
				changed = true
			}
		}
	}
	return changed
}

func extractThinkContent(content string) (string, string) {
	start := strings.Index(content, "<think>")
	if start < 0 {
		return "", content
	}
	end := strings.Index(content[start:], "</think>")
	if end < 0 {
		return "", content
	}
	end += start
	extracted := strings.TrimSpace(content[start+len("<think>") : end])
	rest := strings.TrimSpace(content[:start] + content[end+len("</think>"):])
	return extracted, rest
}
