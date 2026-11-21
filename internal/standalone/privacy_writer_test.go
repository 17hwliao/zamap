package standalone

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"agentmesh/internal/privacy"
)

func TestPrivacyResponseWriterRestoresMarkerSplitAcrossSSEEvents(t *testing.T) {
	placeholders, err := privacy.NewPlaceholders()
	if err != nil {
		t.Fatal(err)
	}
	defer placeholders.Clear()
	original := "hello alice@example.com from the model"
	start := strings.Index(original, "alice@example.com")
	masked, err := placeholders.Mask(original, []privacy.Span{{Start: start, End: start + len("alice@example.com")}})
	if err != nil {
		t.Fatal(err)
	}
	markerStart := strings.Index(masked, "{{AGM_PRIV_")
	split := markerStart + 20
	recorder := httptest.NewRecorder()
	writer := &privacyResponseWriter{ResponseWriter: recorder, placeholders: placeholders}
	writer.Header().Set("Content-Type", "text/event-stream")
	writer.WriteHeader(200)

	for _, part := range []string{masked[:split], masked[split:]} {
		frame := mustSSEFrame(t, map[string]any{
			"choices": []any{map[string]any{
				"index": 0,
				"delta": map[string]any{"content": part},
			}},
		})
		if _, err := writer.Write([]byte(frame)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := writer.Write([]byte("data: [DONE]\n\n")); err != nil {
		t.Fatal(err)
	}
	if err := writer.finish(); err != nil {
		t.Fatal(err)
	}

	raw := recorder.Body.String()
	if strings.Contains(raw, "AGM_PRIV_") {
		t.Fatalf("placeholder leaked into client stream: %s", raw)
	}
	var restored strings.Builder
	for _, frame := range strings.Split(raw, "\n\n") {
		data := strings.TrimSpace(strings.TrimPrefix(frame, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		var payload struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(data), &payload); err != nil {
			t.Fatalf("invalid frame %q: %v", frame, err)
		}
		restored.WriteString(payload.Choices[0].Delta.Content)
	}
	if restored.String() != original {
		t.Fatalf("restored = %q, want %q", restored.String(), original)
	}
}

func TestPrivacyResponseWriterBuffersNonStreamJSON(t *testing.T) {
	placeholders, err := privacy.NewPlaceholders()
	if err != nil {
		t.Fatal(err)
	}
	defer placeholders.Clear()
	original := "alice@example.com"
	masked, err := placeholders.Mask(original, []privacy.Span{{Start: 0, End: len(original)}})
	if err != nil {
		t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	writer := &privacyResponseWriter{ResponseWriter: recorder, placeholders: placeholders}
	writer.Header().Set("Content-Type", "application/json")
	payload, _ := json.Marshal(map[string]any{"content": masked})
	if _, err := writer.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := writer.finish(); err != nil {
		t.Fatal(err)
	}
	var decoded map[string]string
	if err := json.Unmarshal(recorder.Body.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["content"] != original {
		t.Fatalf("content = %q, want %q", decoded["content"], original)
	}
}

func mustSSEFrame(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("data: %s\n\n", encoded)
}
