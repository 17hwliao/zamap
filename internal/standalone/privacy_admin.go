package standalone

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"agentmesh/internal/catalog"
	"agentmesh/internal/privacy"
)

func (s *adminService) handlePrivacy(w http.ResponseWriter, r *http.Request) {
	s.requireSessionOrWrite(w, r, func(w http.ResponseWriter, r *http.Request, session adminSession) {
		switch {
		case r.URL.Path == "/admin/privacy" && r.Method == http.MethodGet:
			events, err := s.app.manager.PrivacyEvents(r.Context(), 50)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "privacy_events_read_failed")
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"settings":             s.app.manager.PrivacySettings(),
				"events":               events,
				"available_categories": privacy.DefaultCategories(),
			})
		case r.URL.Path == "/admin/privacy" && r.Method == http.MethodPut:
			var input catalog.PrivacySettings
			if err := decodeJSON(r, &input); err != nil {
				writeError(w, http.StatusBadRequest, "invalid_json")
				return
			}
			settings, err := s.app.manager.SavePrivacySettings(r.Context(), input)
			if err != nil {
				if strings.HasPrefix(err.Error(), "privacy_") {
					writeError(w, http.StatusUnprocessableEntity, stableCode(err))
					return
				}
				writeError(w, http.StatusInternalServerError, "privacy_save_failed")
				return
			}
			s.app.manager.Audit(
				r.Context(), sessionActor(session), "privacy.update", "settings", "ok",
				fmt.Sprintf("enabled=%t action=%s categories=%s", settings.Enabled, settings.Action, strings.Join(settings.Categories, ",")),
			)
			writeJSON(w, http.StatusOK, map[string]any{"settings": settings})
		case r.URL.Path == "/admin/privacy/records" && r.Method == http.MethodGet:
			limit := 50
			if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
				if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
					limit = parsed
				}
			}
			if limit > privacyRecordCapacity {
				limit = privacyRecordCapacity
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"records": s.app.manager.PrivacyRecords(limit),
			})
		case r.URL.Path == "/admin/privacy/test" && r.Method == http.MethodPost:
			var input struct {
				Text string `json:"text"`
			}
			if err := decodeJSON(r, &input); err != nil {
				writeError(w, http.StatusBadRequest, "invalid_json")
				return
			}
			if len(input.Text) > privacyTestTextLimit {
				writeError(w, http.StatusUnprocessableEntity, "privacy_test_text_too_large")
				return
			}
			result, err := previewPrivacy(input.Text, s.app.manager.PrivacySettings(), s.app.manager.PrivacyDetector())
			if err != nil {
				writeError(w, http.StatusUnprocessableEntity, "privacy_mask_failed")
				return
			}
			writeJSON(w, http.StatusOK, result)
		default:
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		}
	}, true)
}

func previewPrivacy(text string, settings catalog.PrivacySettings, detector *privacy.Detector) (map[string]any, error) {
	if detector == nil {
		return nil, errors.New("privacy_detector_unavailable")
	}
	matches := detector.Detect(text)
	if len(settings.NeverMask) > 0 && len(matches) > 0 {
		allowed := map[string]bool{}
		for _, value := range settings.NeverMask {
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
	}
	categories := map[string]int{}
	for _, match := range matches {
		categories[match.Category]++
	}
	masked := text
	if len(matches) > 0 {
		placeholders, err := privacy.NewPlaceholders()
		if err != nil {
			return nil, err
		}
		defer placeholders.Clear()
		spans := make([]privacy.Span, 0, len(matches))
		for _, match := range matches {
			spans = append(spans, privacy.Span{Start: match.Start, End: match.End})
		}
		masked, err = placeholders.Mask(text, spans)
		if err != nil {
			return nil, err
		}
		// A preview shows what the provider would receive, not the marker
		// values that are only meaningful inside one live request.
		masked = previewMarkerText(masked)
	}
	categoryList := make([]string, 0, len(categories))
	for category := range categories {
		categoryList = append(categoryList, category)
	}
	slices.Sort(categoryList)
	return map[string]any{
		"masked":      masked,
		"matches":     len(matches),
		"categories":  categoryList,
		"action":      settings.Action,
		"enabled":     settings.Enabled,
		"would_block": settings.Enabled && settings.Action == PrivacyActionBlock && len(matches) > 0,
	}, nil
}

var previewMarkerPattern = regexp.MustCompile(`\{\{AGM_PRIV_[0-9a-f]{32}_[0-9]{1,3}\}\}`)

func previewMarkerText(masked string) string {
	return previewMarkerPattern.ReplaceAllString(masked, "[REDACTED]")
}
