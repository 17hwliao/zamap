package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// IntentClassifyFunc invokes a small/fast classifier model and returns its raw text output.
type IntentClassifyFunc func(ctx context.Context, prompt string) (string, error)

// IntentClassifier classifies a user prompt into one of the configured intent labels
// using a lightweight model call with timeout protection and fail-open behavior.
type IntentClassifier struct {
	Intents  []string
	Timeout  time.Duration
	Classify IntentClassifyFunc
}

const defaultIntentTimeout = 3 * time.Second

// ClassifyIntent classifies userMessage into one of c.Intents.
// If the classifier is unconfigured, times out, fails, or returns an unknown label,
// it returns ("", err) so callers can degrade gracefully to non-intent rules or default routing.
func (c *IntentClassifier) ClassifyIntent(ctx context.Context, userMessage string) (string, error) {
	if c == nil || c.Classify == nil {
		return "", errors.New("intent_classifier_unconfigured")
	}
	intents := normalizeIntentList(c.Intents)
	if len(intents) == 0 {
		return "", errors.New("intent_list_empty")
	}
	msg := strings.TrimSpace(userMessage)
	if msg == "" {
		return "", errors.New("intent_message_empty")
	}
	if len(msg) > 1500 {
		msg = msg[:1500]
	}

	timeout := c.Timeout
	if timeout <= 0 {
		timeout = defaultIntentTimeout
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	prompt := fmt.Sprintf(
		"Classify the following user request into exactly one of these intents: [%s].\nRespond with ONLY the intent name in plain text.\n\nUser request:\n%s",
		strings.Join(intents, ", "),
		msg,
	)

	raw, err := c.Classify(callCtx, prompt)
	if err != nil {
		return "", err
	}
	matched, ok := matchIntentResponse(raw, intents)
	if !ok {
		return "", errors.New("intent_unmatched")
	}
	return matched, nil
}

func normalizeIntentList(intents []string) []string {
	seen := make(map[string]bool, len(intents))
	out := make([]string, 0, len(intents))
	for _, item := range intents {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		lower := strings.ToLower(trimmed)
		if seen[lower] {
			continue
		}
		seen[lower] = true
		out = append(out, trimmed)
	}
	return out
}

func matchIntentResponse(raw string, intents []string) (string, bool) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return "", false
	}
	// Try JSON object like {"intent":"coding"}
	if strings.HasPrefix(text, "{") {
		var payload struct {
			Intent string `json:"intent"`
		}
		if json.Unmarshal([]byte(text), &payload) == nil && strings.TrimSpace(payload.Intent) != "" {
			text = strings.TrimSpace(payload.Intent)
		}
	}
	text = strings.Trim(text, "\"'` \t\r\n.")
	for _, intent := range intents {
		if strings.EqualFold(text, intent) {
			return intent, true
		}
	}
	// Fallback: check if any intent appears as a standalone token in the response.
	lower := strings.ToLower(text)
	for _, intent := range intents {
		li := strings.ToLower(intent)
		if containsWordToken(lower, li) {
			return intent, true
		}
	}
	return "", false
}

func containsWordToken(haystack, needle string) bool {
	if needle == "" {
		return false
	}
	idx := 0
	for {
		pos := strings.Index(haystack[idx:], needle)
		if pos < 0 {
			return false
		}
		start := idx + pos
		end := start + len(needle)
		leftOK := start == 0 || !isWordChar(haystack[start-1])
		rightOK := end == len(haystack) || !isWordChar(haystack[end])
		if leftOK && rightOK {
			return true
		}
		idx = start + 1
	}
}

func isWordChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

// CollectRuleIntents returns the unique non-empty intent labels referenced by rules.
func CollectRuleIntents(rules []RouteRule) []string {
	var raw []string
	for _, r := range rules {
		if strings.TrimSpace(r.Intent) != "" {
			raw = append(raw, r.Intent)
		}
	}
	return normalizeIntentList(raw)
}
