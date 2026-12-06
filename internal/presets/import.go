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
//   zamap://import?slug=deepseek&name=DeepSeek&base_url=https://api.deepseek.com/v1&api_key=sk-...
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
