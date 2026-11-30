// Package workbuddy implements clean-room outbound adapters, credential
// management, model capability matrices, and quota queries for Tencent
// WorkBuddy (domestic `workbuddy` and international `workbuddy-ai`).
package workbuddy

import (
	"slices"
	"strings"
)

const (
	SiteCN = "workbuddy"
	SiteAI = "workbuddy-ai"

	DefaultEndpointCN = "https://copilot.tencent.com"
	DefaultEndpointAI = "https://www.workbuddy.ai"

	AppVersion = "5.9.3"
	CLIVersion = "2.165.0"
)

type ModelSpec struct {
	ID              string
	DisplayName     string
	ContextWindow   int
	MaxOutputTokens int
	Efforts         []string
	DefaultEffort   string
	Vision          bool
	Tools           bool
}

var cnBuiltInModels = []ModelSpec{
	{ID: "auto", DisplayName: "Auto", ContextWindow: 168000, MaxOutputTokens: 32768, Vision: true, Tools: true},
	{ID: "deepseek-v4.1-flash", DisplayName: "Deepseek-V4.1-Flash", ContextWindow: 1000000, MaxOutputTokens: 128000, Efforts: []string{"none", "low", "high", "max"}, DefaultEffort: "high", Vision: true, Tools: true},
	{ID: "deepseek-v4-pro", DisplayName: "Deepseek-V4-Pro", ContextWindow: 1000000, MaxOutputTokens: 128000, Efforts: []string{"none", "high", "xhigh"}, DefaultEffort: "high", Vision: true, Tools: true},
	{ID: "glm-5.3", DisplayName: "GLM-5.3", ContextWindow: 1000000, MaxOutputTokens: 64000, Efforts: []string{"low", "high", "max"}, DefaultEffort: "high", Vision: true, Tools: true},
	{ID: "glm-5.3-flash", DisplayName: "GLM-5.3-Flash", ContextWindow: 1000000, MaxOutputTokens: 131072, Efforts: []string{"low", "high", "max"}, DefaultEffort: "high", Vision: true, Tools: true},
	{ID: "glm-5.2", DisplayName: "GLM-5.2", ContextWindow: 1000000, MaxOutputTokens: 64000, Efforts: []string{"high", "xhigh"}, DefaultEffort: "high", Vision: true, Tools: true},
	{ID: "glm-5.1", DisplayName: "GLM-5.1", ContextWindow: 200000, MaxOutputTokens: 32768, Vision: true, Tools: true},
	{ID: "glm-5v-turbo", DisplayName: "GLM-5v-Turbo", ContextWindow: 200000, MaxOutputTokens: 32768, Vision: true, Tools: true},
	{ID: "kimi-k3-1", DisplayName: "Kimi-K3", ContextWindow: 1000000, MaxOutputTokens: 64000, Efforts: []string{"low", "high", "xhigh"}, DefaultEffort: "high", Vision: true, Tools: true},
	{ID: "kimi-k2.7", DisplayName: "Kimi-K2.7-Code", ContextWindow: 256000, MaxOutputTokens: 32768, Vision: true, Tools: true},
	{ID: "kimi-k2.6", DisplayName: "Kimi-K2.6", ContextWindow: 256000, MaxOutputTokens: 32768, Vision: true, Tools: true},
	{ID: "minimax-m3", DisplayName: "MiniMax-M3", ContextWindow: 512000, MaxOutputTokens: 64000, Vision: true, Tools: true},
	{ID: "hy3", DisplayName: "Hy3", ContextWindow: 192000, MaxOutputTokens: 64000, Efforts: []string{"low", "high"}, DefaultEffort: "high", Vision: true, Tools: true},
	{ID: "hy3-x", DisplayName: "Hy3-X", ContextWindow: 192000, MaxOutputTokens: 64000, Efforts: []string{"low", "high"}, DefaultEffort: "high", Vision: true, Tools: true},
	{ID: "hy4-preview-f", DisplayName: "Hy4 preview", ContextWindow: 1000000, MaxOutputTokens: 64000, Efforts: []string{"high"}, DefaultEffort: "high", Vision: true, Tools: true},
}

var aiBuiltInModels = []ModelSpec{
	{ID: "default-model", DisplayName: "Default", ContextWindow: 176000, MaxOutputTokens: 24000, Vision: true, Tools: true},
	{ID: "fast-model", DisplayName: "Fast", ContextWindow: 200000, MaxOutputTokens: 32000, Vision: true, Tools: true},
	{ID: "balanced-model", DisplayName: "Balanced", ContextWindow: 256000, MaxOutputTokens: 32768, Vision: true, Tools: true},
	{ID: "primary-model", DisplayName: "Primary", ContextWindow: 272000, MaxOutputTokens: 72000, Vision: true, Tools: true},
	{ID: "deep-model", DisplayName: "Deep", ContextWindow: 176000, MaxOutputTokens: 32768, Vision: true, Tools: true},
	{ID: "deepseek-v4.1-flash", DisplayName: "Deepseek-V4.1-Flash", ContextWindow: 1000000, MaxOutputTokens: 128000, Efforts: []string{"none", "low", "high", "max"}, DefaultEffort: "high", Vision: true, Tools: true},
	{ID: "deepseek-v4-pro", DisplayName: "Deepseek-V4-Pro", ContextWindow: 1000000, MaxOutputTokens: 128000, Efforts: []string{"none", "high", "xhigh"}, DefaultEffort: "high", Vision: true, Tools: true},
	{ID: "gpt-5.5", DisplayName: "GPT-5.5", ContextWindow: 1000000, MaxOutputTokens: 64000, Vision: true, Tools: true},
	{ID: "gpt-5.4", DisplayName: "GPT-5.4", ContextWindow: 272000, MaxOutputTokens: 64000, Vision: true, Tools: true},
	{ID: "gpt-5.3-codex", DisplayName: "GPT-5.3-Codex", ContextWindow: 272000, MaxOutputTokens: 64000, Vision: true, Tools: true},
	{ID: "gemini-3.1-pro", DisplayName: "Gemini-3.1-Pro", ContextWindow: 400000, MaxOutputTokens: 65536, Vision: true, Tools: true},
	{ID: "gemini-3.5-flash", DisplayName: "Gemini-3.5-Flash", ContextWindow: 1000000, MaxOutputTokens: 65536, Vision: true, Tools: true},
	{ID: "glm-5.3", DisplayName: "GLM-5.3", ContextWindow: 1000000, MaxOutputTokens: 64000, Efforts: []string{"low", "high", "max"}, DefaultEffort: "high", Vision: false, Tools: true},
	{ID: "glm-5.3-flash", DisplayName: "GLM-5.3-Flash", ContextWindow: 1000000, MaxOutputTokens: 131072, Efforts: []string{"low", "high", "max"}, DefaultEffort: "high", Vision: false, Tools: true},
	{ID: "glm-5.2", DisplayName: "GLM-5.2", ContextWindow: 1000000, MaxOutputTokens: 48000, Efforts: []string{"high", "xhigh"}, DefaultEffort: "high", Vision: false, Tools: true},
	{ID: "glm-5v-turbo", DisplayName: "GLM-5v-Turbo", ContextWindow: 200000, MaxOutputTokens: 32768, Vision: false, Tools: true},
	{ID: "hy3", DisplayName: "Hy3", ContextWindow: 192000, MaxOutputTokens: 64000, Efforts: []string{"low", "high"}, DefaultEffort: "high", Vision: true, Tools: true},
	{ID: "kimi-k3", DisplayName: "Kimi-K3", ContextWindow: 1000000, MaxOutputTokens: 32000, Vision: true, Tools: true},
	{ID: "kimi-k3-1", DisplayName: "Kimi-K3", ContextWindow: 1000000, MaxOutputTokens: 64000, Efforts: []string{"low", "high", "xhigh"}, DefaultEffort: "high", Vision: true, Tools: true},
	{ID: "kimi-k2.6", DisplayName: "Kimi-K2.6", ContextWindow: 256000, MaxOutputTokens: 32768, Vision: true, Tools: true},
	{ID: "minimax-m3", DisplayName: "MiniMax-M3", ContextWindow: 512000, MaxOutputTokens: 64000, Vision: true, Tools: true},
}

func IsWorkBuddyKind(kind string) bool {
	return kind == SiteCN || kind == SiteAI
}

func DefaultEndpoint(site string) string {
	if site == SiteAI {
		return DefaultEndpointAI
	}
	return DefaultEndpointCN
}

func DisplaySiteName(site string) string {
	if site == SiteAI {
		return "WorkBuddy AI"
	}
	return "WorkBuddy"
}

// ForceTextOnly enforces WorkBuddy AI's server-side image drop rule on GLM
// models: www.workbuddy.ai strips images sent to glm-* even if /v3/config
// advertises supportsImages=true, whereas domestic workbuddy preserves them.
func ForceTextOnly(site, modelID string) bool {
	if site != SiteAI {
		return false
	}
	trimmed := strings.ToLower(strings.TrimSpace(modelID))
	if idx := strings.LastIndex(trimmed, "/"); idx >= 0 {
		trimmed = trimmed[idx+1:]
	}
	return strings.HasPrefix(trimmed, "glm-")
}

// SupportsNoneEffort reports whether the model supports zero-thinking
// acceleration via reasoning_effort="none".
func SupportsNoneEffort(modelID string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(modelID))
	if idx := strings.LastIndex(trimmed, "/"); idx >= 0 {
		trimmed = trimmed[idx+1:]
	}
	return trimmed == "deepseek-v4.1-flash" || trimmed == "deepseek-v4.1-flash-sg" || trimmed == "deepseek-v4-pro"
}

// UsesMessagesEndpoint reports whether the model should be served through
// WorkBuddy's Anthropic-compatible /v1/messages endpoint to carry adaptive
// thinking effort. Only domestic WorkBuddy exposes /v1/messages for Claude.
func UsesMessagesEndpoint(site, modelID string) bool {
	if site != SiteCN {
		return false
	}
	trimmed := strings.ToLower(strings.TrimSpace(modelID))
	if idx := strings.LastIndex(trimmed, "/"); idx >= 0 {
		trimmed = trimmed[idx+1:]
	}
	return strings.HasPrefix(trimmed, "claude-")
}

func BuiltInModels(site string) []ModelSpec {
	src := cnBuiltInModels
	if site == SiteAI {
		src = aiBuiltInModels
	}
	out := make([]ModelSpec, len(src))
	for i, item := range src {
		spec := item
		spec.Efforts = slices.Clone(item.Efforts)
		if ForceTextOnly(site, spec.ID) {
			spec.Vision = false
		}
		out[i] = spec
	}
	return out
}

func LookupModelSpec(site, modelID string) (ModelSpec, bool) {
	trimmed := strings.TrimSpace(modelID)
	if idx := strings.LastIndex(trimmed, "/"); idx >= 0 {
		trimmed = trimmed[idx+1:]
	}
	lower := strings.ToLower(trimmed)
	for _, spec := range BuiltInModels(site) {
		if strings.ToLower(spec.ID) == lower {
			return spec, true
		}
	}
	// Handle -sg suffix or Claude models discovered from /v3/config.
	if strings.HasSuffix(lower, "-sg") {
		base := strings.TrimSuffix(lower, "-sg")
		for _, spec := range BuiltInModels(site) {
			if strings.ToLower(spec.ID) == base {
				spec.ID = trimmed
				if ForceTextOnly(site, trimmed) {
					spec.Vision = false
				}
				return spec, true
			}
		}
	}
	if strings.HasPrefix(lower, "claude-") {
		efforts := []string{"low", "medium", "high", "xhigh"}
		if site == SiteCN {
			efforts = append(efforts, "max")
		}
		return ModelSpec{
			ID:              trimmed,
			DisplayName:     trimmed,
			ContextWindow:   200000,
			MaxOutputTokens: 64000,
			Efforts:         efforts,
			DefaultEffort:   "high",
			Vision:          !ForceTextOnly(site, trimmed),
			Tools:           true,
		}, true
	}
	return ModelSpec{
		ID:              trimmed,
		DisplayName:     trimmed,
		ContextWindow:   128000,
		MaxOutputTokens: 32768,
		Vision:          !ForceTextOnly(site, trimmed),
		Tools:           true,
	}, false
}
