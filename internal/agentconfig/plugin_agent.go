package agentconfig

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

var pluginAgentIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,48}$`)

// PluginAgentManifest declares a user-supplied or community AI-Agent adapter
// without requiring recompilation. Loaded from <dataDir>/agent-plugins/*.json.
type PluginAgentManifest struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Protocol   string   `json:"protocol"`              // openai-chat, openai-responses, anthropic-messages, gemini
	Format     string   `json:"format"`                // json, toml, yaml, env
	ConfigPath string   `json:"config_path"`           // relative to Home (e.g. ".myagent/config.json")
	ModelKey   string   `json:"model_key,omitempty"`   // defaults per format
	BaseURLKey string   `json:"base_url_key,omitempty"`
	APIKeyKey  string   `json:"api_key_key,omitempty"`
	Section    string   `json:"section,omitempty"`
	URLSuffix  string   `json:"url_suffix,omitempty"`
	Notes      []string `json:"notes,omitempty"`
}

var (
	pluginMu       sync.RWMutex
	pluginAdapters []*adapter
)

// LoadPluginAgents loads all *.json declarative agent manifests from dir.
// Plugin agents add rows without overriding built-in adapters.
func LoadPluginAgents(dir string) ([]PluginAgentManifest, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	builtin := map[string]bool{}
	for _, ad := range adapters {
		builtin[ad.id] = true
	}

	var loaded []PluginAgentManifest
	var built []*adapter
	seen := map[string]bool{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
			continue
		}
		fullPath := filepath.Join(dir, e.Name())
		if err := rejectUnsafePath(fullPath); err != nil {
			continue
		}
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			continue
		}
		var m PluginAgentManifest
		if err := json.Unmarshal(raw, &m); err != nil {
			continue
		}
		if err := validatePluginManifest(m); err != nil {
			continue
		}
		if builtin[m.ID] || seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		loaded = append(loaded, m)
		built = append(built, adapterFromManifest(m))
	}

	pluginMu.Lock()
	pluginAdapters = built
	pluginMu.Unlock()
	return loaded, nil
}

// ClearPluginAgents removes any loaded plugin agents (primarily for tests).
func ClearPluginAgents() {
	pluginMu.Lock()
	pluginAdapters = nil
	pluginMu.Unlock()
}

func allAdapters() []*adapter {
	pluginMu.RLock()
	defer pluginMu.RUnlock()
	if len(pluginAdapters) == 0 {
		return adapters
	}
	out := make([]*adapter, 0, len(adapters)+len(pluginAdapters))
	out = append(out, adapters...)
	out = append(out, pluginAdapters...)
	return out
}

func validatePluginManifest(m PluginAgentManifest) error {
	if !pluginAgentIDPattern.MatchString(m.ID) {
		return errors.New("plugin_agent_id_invalid")
	}
	if strings.TrimSpace(m.Name) == "" {
		return errors.New("plugin_agent_name_required")
	}
	switch m.Protocol {
	case "openai-chat", "openai-responses", "anthropic-messages", "gemini":
	default:
		return errors.New("plugin_agent_protocol_invalid")
	}
	switch m.Format {
	case "json", "toml", "yaml", "env":
	default:
		return errors.New("plugin_agent_format_invalid")
	}
	clean := filepath.Clean(strings.TrimSpace(m.ConfigPath))
	if clean == "" || clean == "." || filepath.IsAbs(clean) || strings.HasPrefix(clean, "..") {
		return errors.New("plugin_agent_config_path_unsafe")
	}
	return nil
}

func adapterFromManifest(m PluginAgentManifest) *adapter {
	clean := filepath.Clean(strings.TrimSpace(m.ConfigPath))
	dir, file := filepath.Split(clean)
	var dirParts []string
	if dir != "" && dir != "." {
		for _, part := range strings.Split(filepath.ToSlash(strings.TrimSuffix(dir, "/")), "/") {
			if part != "" && part != "." {
				dirParts = append(dirParts, part)
			}
		}
	}
	note := "由声明式插件 Agent 加载"
	if len(m.Notes) > 0 {
		note = m.Notes[0]
	}
	return buildDeclarativeAdapter(declarativeAgentSpec{
		id:         m.ID,
		name:       m.Name,
		protocol:   m.Protocol,
		format:     m.Format,
		dirParts:   dirParts,
		file:       file,
		modelKey:   m.ModelKey,
		baseURLKey: m.BaseURLKey,
		apiKeyKey:  m.APIKeyKey,
		section:    m.Section,
		urlSuffix:  m.URLSuffix,
		note:       note,
	})
}
