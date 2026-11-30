// Package codexcatalog renders Codex custom model catalog documents
// (`agentmesh-models.json` and `GET /v1/codex/models`) aligned with Codex's
// `wire_api = "responses"` model catalog schema.
package codexcatalog

import (
	"encoding/json"
	"slices"
	"strings"
)

const (
	DefaultContextWindow        = 128000
	EffectiveContextWindowPct   = 95
	DefaultAutoCompactMaxTokens = 272000
	DefaultTruncationTokenLimit = 10000
	DefaultBaseInstructions     = `You are Codex, an autonomous software engineering coding agent running in a local workspace.

Follow these operating principles:
1. Understand the codebase before editing: inspect relevant files, types, and tests with your terminal and search tools rather than guessing.
2. Make minimal, surgical, well-tested changes that match the repository's existing architecture and style.
3. Use the freeform apply_patch tool to create, modify, or delete files cleanly when available, and run verification commands (tests, linters, builds) to confirm your work.
4. Never fabricate command outputs, file contents, or test results. Report blockers or ambiguity clearly and concisely.
5. Respect workspace boundaries, credentials, and user instructions at all times.`
)

// SourceModel describes one gateway-exposed model or routing group to render
// into a Codex catalog entry.
type SourceModel struct {
	Slug          string
	DisplayName   string
	Description   string
	ProviderKind  string
	UpstreamID    string
	Vision        bool
	Tools         bool
	ContextWindow int
	AutoCompact   int
	Efforts       []string
	DefaultEffort string
}

type ReasoningLevel struct {
	Effort      string `json:"effort"`
	Description string `json:"description"`
}

type TruncationPolicy struct {
	Mode  string `json:"mode"`
	Limit int    `json:"limit"`
}

type Entry struct {
	Slug                       string           `json:"slug"`
	DisplayName                string           `json:"display_name"`
	Description                string           `json:"description"`
	BaseInstructions           string           `json:"base_instructions"`
	DefaultReasoningLevel      *string          `json:"default_reasoning_level"`
	SupportedReasoningLevels   []ReasoningLevel `json:"supported_reasoning_levels"`
	SupportsReasoningSummaries bool             `json:"supports_reasoning_summaries"`
	InputModalities            []string         `json:"input_modalities"`
	ShellType                  string           `json:"shell_type"`
	ApplyPatchToolType         *string          `json:"apply_patch_tool_type,omitempty"`
	ContextWindow              int              `json:"context_window"`
	EffectiveContextWindowPct  int              `json:"effective_context_window_percent"`
	AutoCompactTokenLimit      int              `json:"auto_compact_token_limit"`
	TruncationPolicy           TruncationPolicy `json:"truncation_policy"`
	SupportsParallelToolCalls  bool             `json:"supports_parallel_tool_calls"`
	AutoReviewModelOverride    string           `json:"auto_review_model_override"`
	Visibility                 string           `json:"visibility"`
	SupportedInAPI             bool             `json:"supported_in_api"`
	Priority                   int              `json:"priority"`
	ExperimentalSupportedTools []string         `json:"experimental_supported_tools"`
	SupportsSearchTool         bool             `json:"supports_search_tool"`
}

type Catalog struct {
	Models []Entry `json:"models"`
}

var effortRank = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"}

var effortDescriptions = map[string]string{
	"none":    "Disable extended thinking for fastest latency",
	"minimal": "Minimal thinking budget for quick tasks",
	"low":     "Light reasoning for straightforward edits",
	"medium":  "Balanced reasoning depth and speed",
	"high":    "Deep reasoning for complex engineering tasks",
	"xhigh":   "Extra-high reasoning depth",
	"max":     "Maximum reasoning depth for the hardest problems",
	"ultra":   "Ultra proactive multi-step reasoning",
}

// Build constructs a Codex Catalog for the given source models and optional
// preferred session reasoning effort.
func Build(sources []SourceModel, preferredEffort string) Catalog {
	preferredEffort = strings.ToLower(strings.TrimSpace(preferredEffort))
	entries := make([]Entry, 0, len(sources))
	for i, src := range sources {
		slug := strings.TrimSpace(src.Slug)
		if slug == "" {
			continue
		}
		entries = append(entries, buildEntry(src, i+1, preferredEffort))
	}
	return Catalog{Models: entries}
}

// MarshalJSONBytes renders a formatted JSON catalog ending in a newline.
func MarshalJSONBytes(sources []SourceModel, preferredEffort string) ([]byte, error) {
	cat := Build(sources, preferredEffort)
	raw, err := json.MarshalIndent(cat, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

func buildEntry(src SourceModel, priority int, preferredEffort string) Entry {
	slug := strings.TrimSpace(src.Slug)
	displayName := strings.TrimSpace(src.DisplayName)
	if displayName == "" {
		displayName = slug
	}

	vision := src.Vision
	// Defense-in-depth: WorkBuddy international (`workbuddy-ai`) glm-* models do
	// not accept image inputs and must always be advertised as text-only.
	if strings.EqualFold(strings.TrimSpace(src.ProviderKind), "workbuddy-ai") {
		up := strings.ToLower(strings.TrimSpace(src.UpstreamID))
		if up == "" && strings.Contains(slug, "/") {
			up = strings.ToLower(slug[strings.Index(slug, "/")+1:])
		}
		if strings.HasPrefix(up, "glm-") {
			vision = false
		}
	}

	modalities := []string{"text"}
	if vision {
		modalities = []string{"text", "image"}
	}

	desc := strings.TrimSpace(src.Description)
	if desc == "" {
		if vision {
			desc = displayName + " via AgentMesh"
		} else {
			desc = displayName + " (text only) via AgentMesh"
		}
	}

	ctxWin := src.ContextWindow
	if ctxWin <= 0 {
		ctxWin = DefaultContextWindow
	}
	autoCompact := src.AutoCompact
	if autoCompact <= 0 {
		autoCompact = int(float64(ctxWin) * 0.85)
		if autoCompact > DefaultAutoCompactMaxTokens {
			autoCompact = DefaultAutoCompactMaxTokens
		}
		if autoCompact <= 0 || autoCompact >= ctxWin {
			autoCompact = int(float64(ctxWin) * 0.90)
		}
	}

	efforts := normalizeEfforts(src.Efforts)
	if len(efforts) == 0 {
		efforts = []string{"low", "medium", "high"}
	}
	levels := make([]ReasoningLevel, 0, len(efforts))
	for _, ef := range efforts {
		d := effortDescriptions[ef]
		if d == "" {
			d = strings.ToUpper(ef[:1]) + ef[1:] + " reasoning effort"
		}
		levels = append(levels, ReasoningLevel{Effort: ef, Description: d})
	}

	var defPtr *string
	if len(efforts) > 0 {
		chosen := pickDefaultEffort(efforts, src.DefaultEffort, preferredEffort)
		defPtr = &chosen
	}

	shellType := "disabled"
	var applyPatchToolType *string
	if src.Tools {
		shellType = "unified_exec"
		freeform := "freeform"
		applyPatchToolType = &freeform
	}

	return Entry{
		Slug:                       slug,
		DisplayName:                displayName,
		Description:                desc,
		BaseInstructions:           DefaultBaseInstructions,
		DefaultReasoningLevel:      defPtr,
		SupportedReasoningLevels:   levels,
		SupportsReasoningSummaries: len(levels) > 0,
		InputModalities:            modalities,
		ShellType:                  shellType,
		ApplyPatchToolType:         applyPatchToolType,
		ContextWindow:              ctxWin,
		EffectiveContextWindowPct:  EffectiveContextWindowPct,
		AutoCompactTokenLimit:      autoCompact,
		TruncationPolicy: TruncationPolicy{
			Mode:  "tokens",
			Limit: DefaultTruncationTokenLimit,
		},
		SupportsParallelToolCalls:  src.Tools,
		AutoReviewModelOverride:    slug,
		Visibility:                 "list",
		SupportedInAPI:             true,
		Priority:                   priority,
		ExperimentalSupportedTools: []string{},
		SupportsSearchTool:         false,
	}
}

func normalizeEfforts(in []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, raw := range in {
		ef := strings.ToLower(strings.TrimSpace(raw))
		if ef == "" || seen[ef] {
			continue
		}
		seen[ef] = true
		out = append(out, ef)
	}
	return out
}

func pickDefaultEffort(efforts []string, modelDefault, preferred string) string {
	if preferred != "" {
		if near := nearestEffort(preferred, efforts); near != "" {
			return near
		}
	}
	modelDefault = strings.ToLower(strings.TrimSpace(modelDefault))
	if modelDefault != "" && slices.Contains(efforts, modelDefault) {
		return modelDefault
	}
	for _, cand := range []string{"medium", "high"} {
		if slices.Contains(efforts, cand) {
			return cand
		}
	}
	return efforts[0]
}

func nearestEffort(target string, available []string) string {
	if len(available) == 0 {
		return ""
	}
	if slices.Contains(available, target) {
		return target
	}
	targetIdx := slices.Index(effortRank, target)
	if targetIdx < 0 {
		return ""
	}
	best := ""
	bestDist := 999
	for _, cand := range available {
		idx := slices.Index(effortRank, cand)
		if idx < 0 {
			continue
		}
		dist := idx - targetIdx
		if dist < 0 {
			dist = -dist
		}
		// Tie goes up to stronger effort.
		if dist < bestDist || (dist == bestDist && idx > targetIdx) {
			bestDist = dist
			best = cand
		}
	}
	return best
}
