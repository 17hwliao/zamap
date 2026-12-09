package presets

import (
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"

	"agentmesh/internal/catalog"
)

// ImportedProvider represents a provider extracted from an existing local tool
// configuration (Claude Code, Codex, OpenCode, CC Switch, or zamap://import).
type ImportedProvider struct {
	Source   string   `json:"source"`
	Slug     string   `json:"slug"`
	Name     string   `json:"name"`
	BaseURL  string   `json:"base_url"`
	Kind     string   `json:"kind"`
	AuthType string   `json:"auth_type"`
	APIKey   string   `json:"api_key,omitempty"`
	Models   []string `json:"models,omitempty"`
}

var nonSlugChars = regexp.MustCompile(`[^a-z0-9-]+`)

func sanitizeSlug(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = nonSlugChars.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if len(s) > 48 {
		s = strings.TrimRight(s[:48], "-")
	}
	if s == "" {
		return "imported"
	}
	return s
}

// ImportFromClaudeCode extracts a provider from Claude Code's settings.json.
func ImportFromClaudeCode(raw []byte) ([]ImportedProvider, error) {
	var doc struct {
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	base := strings.TrimSpace(doc.Env["ANTHROPIC_BASE_URL"])
	key := strings.TrimSpace(doc.Env["ANTHROPIC_AUTH_TOKEN"])
	if key == "" {
		key = strings.TrimSpace(doc.Env["ANTHROPIC_API_KEY"])
	}
	if base == "" && key == "" {
		return nil, nil
	}
	if base == "" {
		base = "https://api.anthropic.com/v1"
	}
	var models []string
	if m := strings.TrimSpace(doc.Env["ANTHROPIC_MODEL"]); m != "" {
		models = append(models, m)
	}
	authType := catalog.AuthBearer
	if key == "" {
		authType = catalog.AuthNone
	}
	return []ImportedProvider{{
		Source:   "claude-code",
		Slug:     "claude-import",
		Name:     "Imported from Claude Code",
		BaseURL:  base,
		Kind:     catalog.ProviderOpenAICompatible,
		AuthType: authType,
		APIKey:   key,
		Models:   models,
	}}, nil
}

// ImportFromOpenCode extracts custom providers from opencode.json.
func ImportFromOpenCode(raw []byte) ([]ImportedProvider, error) {
	var doc struct {
		Provider map[string]struct {
			Name    string `json:"name"`
			Options struct {
				BaseURL string `json:"baseURL"`
				APIKey  string `json:"apiKey"`
			} `json:"options"`
			Models map[string]any `json:"models"`
		} `json:"provider"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	var out []ImportedProvider
	for slug, p := range doc.Provider {
		if slug == "agentmesh" || slug == "zamap" || strings.TrimSpace(p.Options.BaseURL) == "" {
			continue
		}
		key := strings.TrimSpace(p.Options.APIKey)
		if strings.HasPrefix(key, "{env:") {
			key = ""
		}
		var models []string
		for m := range p.Models {
			models = append(models, m)
		}
		name := strings.TrimSpace(p.Name)
		if name == "" {
			name = slug
		}
		authType := catalog.AuthBearer
		if key == "" {
			authType = catalog.AuthNone
		}
		out = append(out, ImportedProvider{
			Source:   "opencode",
			Slug:     sanitizeSlug(slug),
			Name:     name,
			BaseURL:  strings.TrimSpace(p.Options.BaseURL),
			Kind:     catalog.ProviderOpenAICompatible,
			AuthType: authType,
			APIKey:   key,
			Models:   models,
		})
	}
	return out, nil
}

// ImportFromImportLink parses a one-click import link:
//
//	zamap://import?slug=deepseek&name=DeepSeek&base_url=https://api.deepseek.com/v1&api_key=sk-...
func ImportFromImportLink(rawLink string) (ImportedProvider, error) {
	u, err := url.Parse(strings.TrimSpace(rawLink))
	if err != nil {
		return ImportedProvider{}, err
	}
	if !strings.EqualFold(u.Scheme, "zamap") && !strings.EqualFold(u.Scheme, "magpie") {
		return ImportedProvider{}, errors.New("import_link_scheme_unsupported")
	}
	q := u.Query()
	slug := sanitizeSlug(q.Get("slug"))
	base := strings.TrimSpace(q.Get("base_url"))
	name := strings.TrimSpace(q.Get("name"))
	kind := strings.TrimSpace(q.Get("kind"))
	if p, ok := Find(slug); ok {
		if base == "" {
			base = p.BaseURL
		}
		if name == "" {
			name = p.Name
		}
		if kind == "" {
			kind = p.Kind
		}
	}
	if base == "" {
		return ImportedProvider{}, errors.New("import_link_base_url_required")
	}
	if name == "" {
		name = slug
	}
	if kind == "" {
		kind = catalog.ProviderOpenAICompatible
	}
	key := strings.TrimSpace(q.Get("api_key"))
	authType := catalog.AuthBearer
	if key == "" {
		authType = catalog.AuthNone
	}
	return ImportedProvider{
		Source:   "import-link",
		Slug:     slug,
		Name:     name,
		BaseURL:  base,
		Kind:     kind,
		AuthType: authType,
		APIKey:   key,
	}, nil
}

// ImportFromCodexTOML extracts model providers from Codex's config.toml.
func ImportFromCodexTOML(raw []byte) ([]ImportedProvider, error) {
	lines := strings.Split(string(raw), "\n")
	var currentSection string
	var topModel, topProvider string
	sections := map[string]map[string]string{}
	order := []string{}

	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if idx := strings.Index(line, " #"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			currentSection = strings.TrimSpace(line[1 : len(line)-1])
			if strings.HasPrefix(currentSection, "model_providers.") {
				if _, exists := sections[currentSection]; !exists {
					sections[currentSection] = map[string]string{}
					order = append(order, currentSection)
				}
			}
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		k := strings.TrimSpace(line[:eq])
		v := strings.TrimSpace(line[eq+1:])
		v = strings.Trim(v, "\"'")
		if currentSection == "" {
			switch k {
			case "model":
				topModel = v
			case "model_provider":
				topProvider = v
			}
		} else if sec, ok := sections[currentSection]; ok {
			sec[k] = v
		}
	}

	var out []ImportedProvider
	for _, secName := range order {
		slugRaw := strings.TrimPrefix(secName, "model_providers.")
		slugRaw = strings.Trim(slugRaw, "\"'")
		fields := sections[secName]
		base := strings.TrimSpace(fields["base_url"])
		if base == "" {
			continue
		}
		name := strings.TrimSpace(fields["name"])
		if name == "" {
			name = slugRaw
		}
		key := strings.TrimSpace(fields["api_key"])
		authType := catalog.AuthBearer
		if key == "" {
			authType = catalog.AuthNone
		}
		var models []string
		if topModel != "" && (topProvider == "" || strings.EqualFold(topProvider, slugRaw)) {
			models = append(models, topModel)
		}
		out = append(out, ImportedProvider{
			Source:   "codex",
			Slug:     sanitizeSlug(slugRaw),
			Name:     name,
			BaseURL:  base,
			Kind:     catalog.ProviderOpenAICompatible,
			AuthType: authType,
			APIKey:   key,
			Models:   models,
		})
	}
	return out, nil
}

// ImportFromCCSwitch extracts providers from a CC Switch JSON export.
func ImportFromCCSwitch(raw []byte) ([]ImportedProvider, error) {
	type ccItem struct {
		ID             string `json:"id"`
		Name           string `json:"name"`
		BaseURL        string `json:"baseUrl"`
		BaseURLSnake   string `json:"base_url"`
		APIKey         string `json:"apiKey"`
		APIKeySnake    string `json:"api_key"`
		Model          string `json:"model"`
		SettingsConfig struct {
			Env map[string]string `json:"env"`
		} `json:"settingsConfig"`
	}
	var items []ccItem
	if err := json.Unmarshal(raw, &items); err != nil {
		var wrapper struct {
			Providers []ccItem `json:"providers"`
			Claude    []ccItem `json:"claude"`
			Codex     []ccItem `json:"codex"`
			Gemini    []ccItem `json:"gemini"`
		}
		if err2 := json.Unmarshal(raw, &wrapper); err2 != nil {
			return nil, err
		}
		items = append(items, wrapper.Providers...)
		items = append(items, wrapper.Claude...)
		items = append(items, wrapper.Codex...)
		items = append(items, wrapper.Gemini...)
	}

	var out []ImportedProvider
	for _, it := range items {
		base := firstNonEmpty(
			it.BaseURL,
			it.BaseURLSnake,
			it.SettingsConfig.Env["ANTHROPIC_BASE_URL"],
			it.SettingsConfig.Env["OPENAI_BASE_URL"],
			it.SettingsConfig.Env["GOOGLE_GEMINI_BASE_URL"],
		)
		key := firstNonEmpty(
			it.APIKey,
			it.APIKeySnake,
			it.SettingsConfig.Env["ANTHROPIC_AUTH_TOKEN"],
			it.SettingsConfig.Env["ANTHROPIC_API_KEY"],
			it.SettingsConfig.Env["OPENAI_API_KEY"],
			it.SettingsConfig.Env["GEMINI_API_KEY"],
		)
		if base == "" {
			continue
		}
		name := firstNonEmpty(it.Name, it.ID, "cc-switch")
		slug := sanitizeSlug(firstNonEmpty(it.ID, it.Name, "cc-switch"))
		authType := catalog.AuthBearer
		if key == "" {
			authType = catalog.AuthNone
		}
		var models []string
		if m := firstNonEmpty(it.Model, it.SettingsConfig.Env["ANTHROPIC_MODEL"], it.SettingsConfig.Env["OPENAI_MODEL"]); m != "" {
			models = append(models, m)
		}
		out = append(out, ImportedProvider{
			Source:   "cc-switch",
			Slug:     slug,
			Name:     name,
			BaseURL:  base,
			Kind:     catalog.ProviderOpenAICompatible,
			AuthType: authType,
			APIKey:   key,
			Models:   models,
		})
	}
	return out, nil
}

// ImportFromAlma extracts providers from an Alma JSON configuration.
func ImportFromAlma(raw []byte) ([]ImportedProvider, error) {
	type almaProvider struct {
		ID           string   `json:"id"`
		Name         string   `json:"name"`
		BaseURL      string   `json:"baseURL"`
		BaseURLCamel string   `json:"baseUrl"`
		BaseURLSnake string   `json:"base_url"`
		APIKey       string   `json:"apiKey"`
		APIKeySnake  string   `json:"api_key"`
		Type         string   `json:"type"`
		Models       []string `json:"models"`
	}
	var wrapper struct {
		Providers []almaProvider `json:"providers"`
	}
	var list []almaProvider
	if err := json.Unmarshal(raw, &wrapper); err == nil && len(wrapper.Providers) > 0 {
		list = wrapper.Providers
	} else if err := json.Unmarshal(raw, &list); err != nil {
		var byMap map[string]almaProvider
		if err2 := json.Unmarshal(raw, &byMap); err2 != nil {
			return nil, err
		}
		for k, v := range byMap {
			if v.ID == "" {
				v.ID = k
			}
			list = append(list, v)
		}
	}

	var out []ImportedProvider
	for _, p := range list {
		base := firstNonEmpty(p.BaseURL, p.BaseURLCamel, p.BaseURLSnake)
		if base == "" {
			continue
		}
		key := firstNonEmpty(p.APIKey, p.APIKeySnake)
		name := firstNonEmpty(p.Name, p.ID, "alma")
		slug := sanitizeSlug(firstNonEmpty(p.ID, p.Name, "alma"))
		kind := catalog.ProviderOpenAICompatible
		if strings.EqualFold(strings.TrimSpace(p.Type), "gemini") {
			kind = catalog.ProviderGemini
		}
		authType := catalog.AuthBearer
		if key == "" {
			authType = catalog.AuthNone
		}
		out = append(out, ImportedProvider{
			Source:   "alma",
			Slug:     slug,
			Name:     name,
			BaseURL:  base,
			Kind:     kind,
			AuthType: authType,
			APIKey:   key,
			Models:   p.Models,
		})
	}
	return out, nil
}

// ImportBySource dispatches provider import across all supported source formats.
func ImportBySource(source string, raw []byte) ([]ImportedProvider, error) {
	switch strings.ToLower(strings.TrimSpace(source)) {
	case "claude-code", "claude":
		return ImportFromClaudeCode(raw)
	case "opencode":
		return ImportFromOpenCode(raw)
	case "codex":
		return ImportFromCodexTOML(raw)
	case "cc-switch", "ccswitch":
		return ImportFromCCSwitch(raw)
	case "alma":
		return ImportFromAlma(raw)
	case "link", "import-link":
		imp, err := ImportFromImportLink(string(raw))
		if err != nil {
			return nil, err
		}
		return []ImportedProvider{imp}, nil
	default:
		return nil, errors.New("import_source_unsupported")
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
