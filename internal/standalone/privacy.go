package standalone

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"agentmesh/internal/identity"
	"agentmesh/internal/privacy"
	"agentmesh/internal/provider"
)

const (
	privacyRequestBodyLimit = provider.MaxAgentBodyBytes
	privacyTestTextLimit    = 64 << 10
	privacyRecordCapacity   = 100
	privacyPreviewMaxBytes  = 512
)

// PrivacyRecord holds an in-memory, redacted upstream preview of a masked request.
// It is never persisted to disk and never stores original plaintext.
type PrivacyRecord struct {
	Timestamp     time.Time `json:"timestamp"`
	KeyID         string    `json:"key_id"`
	Agent         string    `json:"agent"`
	Action        string    `json:"action"`
	Categories    []string  `json:"categories"`
	Count         int       `json:"count"`
	MaskedPreview string    `json:"masked_preview"`
}

type privacyRecordRing struct {
	mu      sync.RWMutex
	entries [privacyRecordCapacity]PrivacyRecord
	next    int
	count   int
}

func (r *privacyRecordRing) Add(rec PrivacyRecord) {
	if r == nil {
		return
	}
	if rec.Timestamp.IsZero() {
		rec.Timestamp = time.Now().UTC()
	}
	r.mu.Lock()
	r.entries[r.next] = rec
	r.next = (r.next + 1) % privacyRecordCapacity
	if r.count < privacyRecordCapacity {
		r.count++
	}
	r.mu.Unlock()
}

func (r *privacyRecordRing) List(limit int) []PrivacyRecord {
	if r == nil {
		return []PrivacyRecord{}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.count == 0 {
		return []PrivacyRecord{}
	}
	if limit <= 0 || limit > r.count {
		limit = r.count
	}
	out := make([]PrivacyRecord, 0, limit)
	for i := 0; i < limit; i++ {
		idx := (r.next - 1 - i + privacyRecordCapacity) % privacyRecordCapacity
		out = append(out, r.entries[idx])
	}
	return out
}

func (m *Manager) RecordPrivacyRecord(rec PrivacyRecord) {
	if m == nil {
		return
	}
	m.privRec.Add(rec)
}

func (m *Manager) PrivacyRecords(limit int) []PrivacyRecord {
	if m == nil {
		return []PrivacyRecord{}
	}
	return m.privRec.List(limit)
}

func buildMaskedPreview(maskedDoc any) string {
	encoded, err := json.Marshal(maskedDoc)
	if err != nil {
		return ""
	}
	safe := previewMarkerText(string(encoded))
	if len(safe) > privacyPreviewMaxBytes {
		safe = safe[:privacyPreviewMaxBytes]
	}
	return safe
}

var privacyTextFields = map[string]bool{
	"content":      true,
	"system":       true,
	"text":         true,
	"prompt":       true,
	"input":        true,
	"input_text":   true,
	"instructions": true,
	"arguments":    true,
}

type privacyMatchCount struct {
	Categories map[string]int
	Total      int
}

// privacyGuard masks selected request text before it reaches a provider and
// restores the original values in the response, including SSE chunks that split
// a placeholder across writes.
func (a *App) privacyGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		settings := a.manager.PrivacySettings()
		keyID := "unknown"
		if principal, ok := identity.FromContext(r.Context()); ok && principal.ID != "" {
			keyID = principal.ID
		}
		enabled, action := privacyPolicyFor(settings, keyID)
		detector := a.manager.PrivacyDetector()
		if !enabled || detector == nil || r.Method != http.MethodPost || r.Body == nil {
			next.ServeHTTP(w, r)
			return
		}
		if r.Header.Get("Content-Encoding") != "" {
			writeError(w, http.StatusUnsupportedMediaType, "privacy_content_encoding_unsupported")
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, privacyRequestBodyLimit+1))
		_ = r.Body.Close()
		if err != nil {
			writeError(w, http.StatusBadRequest, "request_body_unreadable")
			return
		}
		if len(raw) > privacyRequestBodyLimit {
			writeError(w, http.StatusRequestEntityTooLarge, "request_too_large")
			return
		}
		restoreBody := func() {
			r.Body = io.NopCloser(bytes.NewReader(raw))
			r.ContentLength = int64(len(raw))
		}
		if len(bytes.TrimSpace(raw)) == 0 {
			restoreBody()
			next.ServeHTTP(w, r)
			return
		}

		var document any
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if err := decoder.Decode(&document); err != nil {
			// Preserve the gateway's existing invalid-request response rather
			// than turning malformed JSON into a privacy-specific error.
			restoreBody()
			next.ServeHTTP(w, r)
			return
		}

		placeholders, err := privacy.NewPlaceholders()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "privacy_initialization_failed")
			return
		}
		defer placeholders.Clear()
		count := privacyMatchCount{Categories: map[string]int{}}
		if err := maskPrivacyDocument(document, false, detector, placeholders, &count, settings.NeverMask); err != nil {
			writeError(w, http.StatusUnprocessableEntity, "privacy_mask_failed")
			return
		}
		if count.Total == 0 {
			restoreBody()
			next.ServeHTTP(w, r)
			return
		}

		categories := sortedPrivacyCategories(count.Categories)
		agent := strings.TrimSpace(r.Header.Get("X-Zamap-Agent"))
		if agent == "" {
			agent = strings.TrimSpace(r.Header.Get("User-Agent"))
		}
		maskedPreview := buildMaskedPreview(document)
		if action == PrivacyActionBlock {
			_ = a.manager.RecordPrivacyEvent(r.Context(), keyID, PrivacyActionBlock, categories, count.Total)
			a.manager.RecordPrivacyRecord(PrivacyRecord{
				KeyID: keyID, Agent: agent, Action: PrivacyActionBlock,
				Categories: categories, Count: count.Total, MaskedPreview: maskedPreview,
			})
			writePrivacyBlocked(w, categories, count.Total)
			return
		}
		if action == PrivacyActionWarn {
			_ = a.manager.RecordPrivacyEvent(r.Context(), keyID, PrivacyActionWarn, categories, count.Total)
			a.manager.RecordPrivacyRecord(PrivacyRecord{
				KeyID: keyID, Agent: agent, Action: PrivacyActionWarn,
				Categories: categories, Count: count.Total, MaskedPreview: maskedPreview,
			})
			restoreBody()
			w.Header().Set("X-Zamap-Privacy-Warn", strings.Join(categories, ","))
			next.ServeHTTP(w, r)
			return
		}
		_ = a.manager.RecordPrivacyEvent(r.Context(), keyID, PrivacyActionMask, categories, count.Total)
		a.manager.RecordPrivacyRecord(PrivacyRecord{
			KeyID: keyID, Agent: agent, Action: PrivacyActionMask,
			Categories: categories, Count: count.Total, MaskedPreview: maskedPreview,
		})

		encoded, err := json.Marshal(document)
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, "privacy_mask_failed")
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(encoded))
		r.ContentLength = int64(len(encoded))
		writer := &privacyResponseWriter{ResponseWriter: w, placeholders: placeholders}
		next.ServeHTTP(writer, r)
		_ = writer.finish()
	})
}

func maskPrivacyDocument(value any, sensitive bool, detector *privacy.Detector, placeholders *privacy.Placeholders, count *privacyMatchCount, neverMask []string) error {
	switch current := value.(type) {
	case string:
		// Strings are replaced by the map or slice that owns them.
		return nil
	case []any:
		for index, item := range current {
			if text, ok := item.(string); ok && sensitive {
				masked, matches, err := maskPrivacyText(text, detector, placeholders, neverMask)
				if err != nil {
					return err
				}
				if len(matches) > 0 {
					current[index] = masked
					for _, match := range matches {
						count.Categories[match.Category]++
						count.Total++
					}
				}
				continue
			}
			if err := maskPrivacyDocument(item, sensitive, detector, placeholders, count, neverMask); err != nil {
				return err
			}
		}
		return nil
	case map[string]any:
		for key, item := range current {
			normalized := strings.ToLower(strings.TrimSpace(key))
			fieldSensitive := privacyTextFields[normalized]
			if text, ok := item.(string); ok && fieldSensitive {
				masked, matches, err := maskPrivacyText(text, detector, placeholders, neverMask)
				if err != nil {
					return err
				}
				if len(matches) > 0 {
					current[key] = masked
					for _, match := range matches {
						count.Categories[match.Category]++
						count.Total++
					}
				}
				continue
			}
			if err := maskPrivacyDocument(item, fieldSensitive, detector, placeholders, count, neverMask); err != nil {
				return err
			}
		}
		return nil
	default:
		return nil
	}
}

func maskPrivacyText(text string, detector *privacy.Detector, placeholders *privacy.Placeholders, neverMask []string) (string, []privacy.Match, error) {
	matches := detector.Detect(text)
	if len(matches) == 0 {
		return text, nil, nil
	}
	if len(neverMask) > 0 {
		allowed := map[string]bool{}
		for _, value := range neverMask {
			allowed[value] = true
		}
		filtered := matches[:0]
		for _, match := range matches {
			if allowed[strings.TrimSpace(text[match.Start:match.End])] {
				continue
			}
			filtered = append(filtered, match)
		}
		matches = filtered
		if len(matches) == 0 {
			return text, nil, nil
		}
	}
	spans := make([]privacy.Span, 0, len(matches))
	for _, match := range matches {
		spans = append(spans, privacy.Span{Start: match.Start, End: match.End})
	}
	masked, err := placeholders.Mask(text, spans)
	if err != nil {
		return "", nil, err
	}
	return masked, matches, nil
}

func sortedPrivacyCategories(counts map[string]int) []string {
	categories := make([]string, 0, len(counts))
	for category, count := range counts {
		if count > 0 {
			categories = append(categories, category)
		}
	}
	slices.Sort(categories)
	return categories
}

func writePrivacyBlocked(w http.ResponseWriter, categories []string, matches int) {
	writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
		"error": map[string]any{
			"code":       "privacy_blocked",
			"message":    "sensitive data was blocked before reaching the provider",
			"categories": categories,
			"matches":    matches,
		},
	})
}

type privacyResponseWriter struct {
	http.ResponseWriter
	placeholders *privacy.Placeholders
	mode         privacyResponseMode
	status       int
	raw          []byte
	body         bytes.Buffer
	tails        map[string]string
	finished     bool
}

type privacyResponseMode int

const (
	privacyResponseUnknown privacyResponseMode = iota
	privacyResponseSSE
	privacyResponseBuffered
)

func (w *privacyResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *privacyResponseWriter) WriteHeader(status int) {
	if w.finished || w.status != 0 {
		return
	}
	w.status = status
	w.detectMode()
	if w.mode == privacyResponseSSE {
		w.ResponseWriter.WriteHeader(status)
	}
}

func (w *privacyResponseWriter) Write(payload []byte) (int, error) {
	if w.finished {
		return 0, errors.New("privacy response writer already finished")
	}
	if len(payload) == 0 {
		return 0, nil
	}
	w.detectMode()
	if w.mode == privacyResponseSSE {
		if w.status == 0 {
			w.status = http.StatusOK
			w.ResponseWriter.WriteHeader(w.status)
		}
		w.raw = append(w.raw, payload...)
		if err := w.flushSSE(false); err != nil {
			return 0, err
		}
		return len(payload), nil
	}
	if _, err := w.body.Write(payload); err != nil {
		return 0, err
	}
	return len(payload), nil
}

func (w *privacyResponseWriter) Flush() {
	w.detectMode()
	if w.mode == privacyResponseSSE && w.status == 0 {
		w.status = http.StatusOK
		w.ResponseWriter.WriteHeader(w.status)
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *privacyResponseWriter) finish() error {
	if w.finished {
		return nil
	}
	w.finished = true
	switch w.mode {
	case privacyResponseSSE:
		if err := w.flushSSE(true); err != nil {
			return err
		}
	case privacyResponseBuffered:
		restored, err := w.restoreBufferedBody(w.body.Bytes())
		if err != nil {
			return err
		}
		if w.status == 0 {
			w.status = http.StatusOK
		}
		w.Header().Del("Content-Length")
		w.ResponseWriter.WriteHeader(w.status)
		if len(restored) > 0 {
			_, err = w.ResponseWriter.Write(restored)
		}
		return err
	}
	return nil
}

func (w *privacyResponseWriter) detectMode() {
	if w.mode != privacyResponseUnknown {
		return
	}
	if strings.HasPrefix(strings.ToLower(w.Header().Get("Content-Type")), "text/event-stream") {
		w.mode = privacyResponseSSE
		w.tails = map[string]string{}
		return
	}
	w.mode = privacyResponseBuffered
	w.tails = map[string]string{}
}

func (w *privacyResponseWriter) flushSSE(final bool) error {
	for {
		frame, rest, ok := nextSSEFrame(w.raw)
		if !ok {
			break
		}
		w.raw = rest
		transformed, err := w.transformSSEFrame(frame)
		if err != nil {
			return err
		}
		if _, err := w.ResponseWriter.Write(transformed); err != nil {
			return err
		}
	}
	if final && len(w.raw) > 0 {
		transformed, err := w.transformSSEFrame(w.raw)
		w.raw = nil
		if err != nil {
			return err
		}
		if _, err := w.ResponseWriter.Write(transformed); err != nil {
			return err
		}
	}
	if final {
		clear(w.tails)
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
	return nil
}

func nextSSEFrame(raw []byte) (frame, rest []byte, ok bool) {
	lf := bytes.Index(raw, []byte("\n\n"))
	crlf := bytes.Index(raw, []byte("\r\n\r\n"))
	switch {
	case lf < 0 && crlf < 0:
		return nil, raw, false
	case crlf >= 0 && (lf < 0 || crlf < lf):
		return raw[:crlf+4], raw[crlf+4:], true
	default:
		return raw[:lf+2], raw[lf+2:], true
	}
}

func (w *privacyResponseWriter) transformSSEFrame(frame []byte) ([]byte, error) {
	separator := "\n"
	body := frame
	if bytes.HasSuffix(body, []byte("\r\n\r\n")) {
		separator = "\r\n"
		body = body[:len(body)-4]
	} else if bytes.HasSuffix(body, []byte("\n\n")) {
		body = body[:len(body)-2]
	}
	lines := strings.Split(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n")
	dataIndex := -1
	for index, line := range lines {
		if strings.HasPrefix(line, "data:") {
			if dataIndex >= 0 {
				dataIndex = -1
				break
			}
			dataIndex = index
		}
	}
	if dataIndex >= 0 {
		data := strings.TrimSpace(strings.TrimPrefix(lines[dataIndex], "data:"))
		if data != "" && data != "[DONE]" {
			var value any
			decoder := json.NewDecoder(strings.NewReader(data))
			decoder.UseNumber()
			if err := decoder.Decode(&value); err == nil {
				if err := w.restoreJSON(value, "$"); err != nil {
					return nil, err
				}
				encoded, err := json.Marshal(value)
				if err != nil {
					return nil, err
				}
				lines[dataIndex] = "data: " + string(encoded)
			}
		}
	}
	return []byte(strings.Join(lines, separator) + separator + separator), nil
}

func (w *privacyResponseWriter) restoreBufferedBody(body []byte) ([]byte, error) {
	if len(bytes.TrimSpace(body)) == 0 {
		return body, nil
	}
	var value any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		restored, restoreErr := w.placeholders.RestoreDisplayText(string(body), false)
		if restoreErr != nil {
			return nil, restoreErr
		}
		return []byte(restored), nil
	}
	if err := w.restoreJSON(value, "$"); err != nil {
		return nil, err
	}
	clear(w.tails)
	return json.Marshal(value)
}

func (w *privacyResponseWriter) restoreJSON(value any, path string) error {
	switch current := value.(type) {
	case []any:
		for index, item := range current {
			next := path + "[" + strconv.Itoa(index) + "]"
			if text, ok := item.(string); ok {
				restored, tail, err := w.placeholders.RestoreStream(w.tails[next] + text)
				if err != nil {
					return err
				}
				w.tails[next] = tail
				current[index] = restored
				continue
			}
			if err := w.restoreJSON(item, next); err != nil {
				return err
			}
		}
	case map[string]any:
		if index, ok := current["index"]; ok {
			path += "[" + fmt.Sprint(index) + "]"
		}
		for key, item := range current {
			next := path + "." + key
			if text, ok := item.(string); ok {
				restored, tail, err := w.placeholders.RestoreStream(w.tails[next] + text)
				if err != nil {
					return err
				}
				w.tails[next] = tail
				current[key] = restored
				continue
			}
			if err := w.restoreJSON(item, next); err != nil {
				return err
			}
		}
	}
	return nil
}
