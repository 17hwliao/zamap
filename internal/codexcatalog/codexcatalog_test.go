package codexcatalog_test

import (
	"encoding/json"
	"slices"
	"testing"

	"agentmesh/internal/codexcatalog"
)

func TestBuildCodexCatalogContractAndVisionRules(t *testing.T) {
	raw, err := codexcatalog.MarshalJSONBytes([]codexcatalog.SourceModel{
		{
			Slug:          "workbuddy/deepseek-v4.1-flash",
			DisplayName:   "DeepSeek V4.1 Flash (WorkBuddy)",
			ProviderKind:  "workbuddy",
			UpstreamID:    "deepseek-v4.1-flash",
			Vision:        true,
			Tools:         true,
			ContextWindow: 1000000,
			Efforts:       []string{"none", "low", "medium", "high"},
			DefaultEffort: "medium",
		},
		{
			Slug:          "workbuddy-ai/glm-5.3",
			DisplayName:   "GLM-5.3 (WorkBuddy AI)",
			ProviderKind:  "workbuddy-ai",
			UpstreamID:    "glm-5.3",
			Vision:        true, // even if caller erroneously passes true, workbuddy-ai glm-* must be forced to text-only!
			Tools:         true,
			ContextWindow: 200000,
			Efforts:       []string{"low", "medium", "high"},
			DefaultEffort: "medium",
		},
		{
			Slug:          "group/coding",
			DisplayName:   "coding (Routing Group)",
			Vision:        true,
			Tools:         true,
			ContextWindow: 200000,
			Efforts:       []string{"none", "low", "medium", "high", "max"},
			DefaultEffort: "high",
		},
	}, "high")
	if err != nil {
		t.Fatal(err)
	}

	var doc struct {
		Models []map[string]any `json:"models"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("invalid catalog json: %v\n%s", err, raw)
	}
	if len(doc.Models) != 3 {
		t.Fatalf("models len = %d, want 3", len(doc.Models))
	}

	requiredFields := []string{
		"slug",
		"display_name",
		"description",
		"base_instructions",
		"supported_reasoning_levels",
		"default_reasoning_level",
		"supports_reasoning_summaries",
		"input_modalities",
		"shell_type",
		"apply_patch_tool_type",
		"context_window",
		"effective_context_window_percent",
		"auto_compact_token_limit",
		"truncation_policy",
		"supports_parallel_tool_calls",
		"auto_review_model_override",
	}
	for _, entry := range doc.Models {
		for _, field := range requiredFields {
			if _, ok := entry[field]; !ok {
				t.Fatalf("entry %v missing required field %q", entry["slug"], field)
			}
		}
		if entry["base_instructions"] == "" {
			t.Fatalf("entry %v has empty base_instructions", entry["slug"])
		}
		if entry["shell_type"] != "unified_exec" {
			t.Fatalf("entry %v shell_type = %v", entry["slug"], entry["shell_type"])
		}
		if entry["apply_patch_tool_type"] != "freeform" {
			t.Fatalf("entry %v apply_patch_tool_type = %v", entry["slug"], entry["apply_patch_tool_type"])
		}
		if entry["effective_context_window_percent"] != float64(95) {
			t.Fatalf("entry %v effective_context_window_percent = %v", entry["slug"], entry["effective_context_window_percent"])
		}
		if entry["supports_parallel_tool_calls"] != true {
			t.Fatalf("entry %v supports_parallel_tool_calls = %v", entry["slug"], entry["supports_parallel_tool_calls"])
		}
		if entry["auto_review_model_override"] != entry["slug"] {
			t.Fatalf("entry %v auto_review_model_override = %v", entry["slug"], entry["auto_review_model_override"])
		}
	}

	toStrSlice := func(v any) []string {
		arr, _ := v.([]any)
		out := make([]string, 0, len(arr))
		for _, x := range arr {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}

	if mods := toStrSlice(doc.Models[0]["input_modalities"]); !slices.Equal(mods, []string{"text", "image"}) {
		t.Fatalf("deepseek input_modalities = %v", mods)
	}
	if mods := toStrSlice(doc.Models[1]["input_modalities"]); !slices.Equal(mods, []string{"text"}) {
		t.Fatalf("workbuddy-ai glm-5.3 must be text-only, got %v", mods)
	}
	if mods := toStrSlice(doc.Models[2]["input_modalities"]); !slices.Equal(mods, []string{"text", "image"}) {
		t.Fatalf("group/coding input_modalities = %v", mods)
	}
}

func TestBuildCodexCatalogDisablesToolFieldsForNoToolModels(t *testing.T) {
	raw, err := codexcatalog.MarshalJSONBytes([]codexcatalog.SourceModel{
		{Slug: "local/text-only", Tools: false},
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Models []map[string]any `json:"models"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("invalid catalog json: %v\n%s", err, raw)
	}
	if len(doc.Models) != 1 {
		t.Fatalf("models len = %d, want 1", len(doc.Models))
	}
	entry := doc.Models[0]
	if entry["shell_type"] != "disabled" {
		t.Fatalf("shell_type = %v, want disabled", entry["shell_type"])
	}
	if value, ok := entry["apply_patch_tool_type"]; ok {
		t.Fatalf("apply_patch_tool_type must be absent for tools=false, got %v", value)
	}
	if entry["supports_parallel_tool_calls"] != false {
		t.Fatalf("supports_parallel_tool_calls = %v, want false", entry["supports_parallel_tool_calls"])
	}
}
