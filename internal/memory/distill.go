package memory

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

// DistillFunc invokes an LLM with a distillation prompt and returns its raw text output.
type DistillFunc func(ctx context.Context, prompt string) (string, error)

type DistilledItem struct {
	Content string   `json:"content"`
	Tags    []string `json:"tags,omitempty"`
	Project string   `json:"project,omitempty"`
}

// Distill extracts durable memory items from a conversation transcript using callLLM,
// deduplicates them against existing stored memories, and persists newly discovered items.
func (s *Store) Distill(ctx context.Context, transcript, defaultProject, agent string, callLLM DistillFunc) ([]Memory, error) {
	if s == nil || s.DB == nil {
		return nil, errors.New("memory_store_unavailable")
	}
	if callLLM == nil {
		return nil, errors.New("memory_distill_llm_required")
	}
	transcript = strings.TrimSpace(transcript)
	if transcript == "" {
		return nil, errors.New("memory_transcript_required")
	}
	if len(transcript) > 65536 {
		transcript = transcript[:65536]
	}

	prompt := "Extract durable facts, preferences, and project decisions from the following transcript.\n" +
		"Return ONLY a JSON array of objects with fields: {\"content\": string, \"tags\": [string], \"project\": string}.\n" +
		"If there is nothing worth remembering, return [].\n\nTranscript:\n" + transcript

	raw, err := callLLM(ctx, prompt)
	if err != nil {
		return nil, err
	}
	items, err := ParseDistilledJSON(raw)
	if err != nil {
		return nil, err
	}

	existing, err := s.List(ctx, Filter{Limit: 500})
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(existing))
	for _, m := range existing {
		seen[normalizeDedupeKey(m.Project, m.Content)] = true
	}

	var saved []Memory
	for _, item := range items {
		content := strings.TrimSpace(item.Content)
		if content == "" {
			continue
		}
		proj := strings.TrimSpace(item.Project)
		if proj == "" {
			proj = strings.TrimSpace(defaultProject)
		}
		key := normalizeDedupeKey(proj, content)
		if seen[key] {
			continue
		}
		seen[key] = true
		tags := normalizeTags(item.Tags)
		mem, err := s.Save(ctx, Memory{
			Project: proj,
			Agent:   strings.TrimSpace(agent),
			Content: content,
			Tags:    tags,
		})
		if err != nil {
			return saved, err
		}
		saved = append(saved, mem)
	}
	return saved, nil
}

// ParseDistilledJSON extracts a slice of DistilledItem from raw LLM output (plain JSON,
// markdown code fence, or {"memories":[...]} wrapper).
func ParseDistilledJSON(raw string) ([]DistilledItem, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return nil, nil
	}
	// Strip markdown ```json ... ``` fences if present.
	if strings.HasPrefix(text, "```") {
		if idx := strings.IndexByte(text, '\n'); idx >= 0 {
			text = text[idx+1:]
		}
		if end := strings.LastIndex(text, "```"); end >= 0 {
			text = text[:end]
		}
		text = strings.TrimSpace(text)
	}
	var list []DistilledItem
	if err := json.Unmarshal([]byte(text), &list); err == nil {
		return list, nil
	}
	var wrapper struct {
		Memories []DistilledItem `json:"memories"`
		Items    []DistilledItem `json:"items"`
	}
	if err := json.Unmarshal([]byte(text), &wrapper); err == nil {
		if len(wrapper.Memories) > 0 {
			return wrapper.Memories, nil
		}
		if len(wrapper.Items) > 0 {
			return wrapper.Items, nil
		}
		return []DistilledItem{}, nil
	}
	// Try locating the first JSON array in the text.
	start := strings.IndexByte(text, '[')
	end := strings.LastIndexByte(text, ']')
	if start >= 0 && end > start {
		if err := json.Unmarshal([]byte(text[start:end+1]), &list); err == nil {
			return list, nil
		}
	}
	return nil, errors.New("memory_distill_json_invalid")
}

func normalizeDedupeKey(project, content string) string {
	return strings.ToLower(strings.TrimSpace(project)) + "\x00" + strings.ToLower(strings.Join(strings.Fields(content), " "))
}

func normalizeTags(tags []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		lower := strings.ToLower(t)
		if seen[lower] {
			continue
		}
		seen[lower] = true
		out = append(out, t)
	}
	return out
}
