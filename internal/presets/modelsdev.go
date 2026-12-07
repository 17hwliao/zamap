package presets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	DefaultModelsDevURL      = "https://models.dev/api.json"
	maxModelsDevResponseSize = 16 << 20 // 16 MiB
)

// ModelsDevEntry captures normalized metadata for one model from models.dev.
type ModelsDevEntry struct {
	ProviderID     string  `json:"provider_id"`
	ModelID        string  `json:"model_id"`
	Name           string  `json:"name,omitempty"`
	ContextLimit   int     `json:"context_limit,omitempty"`
	MaxOutput      int     `json:"max_output,omitempty"`
	CostInput      float64 `json:"cost_input,omitempty"`
	CostOutput     float64 `json:"cost_output,omitempty"`
	CostCacheRead  float64 `json:"cost_cache_read,omitempty"`
	CostCacheWrite float64 `json:"cost_cache_write,omitempty"`
	Reasoning      bool    `json:"reasoning"`
	Vision         bool    `json:"vision"`
	ToolCall       bool    `json:"tool_call"`
}

// ModelsDevCatalog is the cached snapshot of models.dev metadata.
type ModelsDevCatalog struct {
	SyncedAt time.Time                 `json:"synced_at"`
	Source   string                    `json:"source"`
	Models   map[string]ModelsDevEntry `json:"models"`
}

type rawModelsDevProvider struct {
	ID     string                       `json:"id"`
	Name   string                       `json:"name"`
	Models map[string]rawModelsDevModel `json:"models"`
}

type rawModelsDevModel struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Attachment bool   `json:"attachment"`
	Reasoning  bool   `json:"reasoning"`
	ToolCall   bool   `json:"tool_call"`
	Modalities struct {
		Input  []string `json:"input"`
		Output []string `json:"output"`
	} `json:"modalities"`
	Cost struct {
		Input      float64 `json:"input"`
		Output     float64 `json:"output"`
		CacheRead  float64 `json:"cache_read"`
		CacheWrite float64 `json:"cache_write"`
	} `json:"cost"`
	Limit struct {
		Context int `json:"context"`
		Output  int `json:"output"`
	} `json:"limit"`
}

// FetchModelsDev downloads and parses the models.dev catalog JSON.
func FetchModelsDev(ctx context.Context, endpoint string, client *http.Client) (ModelsDevCatalog, error) {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		endpoint = DefaultModelsDevURL
	}
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return ModelsDevCatalog{}, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return ModelsDevCatalog{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ModelsDevCatalog{}, fmt.Errorf("modelsdev_http_%d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxModelsDevResponseSize+1))
	if err != nil {
		return ModelsDevCatalog{}, err
	}
	if len(body) > maxModelsDevResponseSize {
		return ModelsDevCatalog{}, errors.New("modelsdev_response_too_large")
	}
	return ParseModelsDev(body, endpoint)
}

// ParseModelsDev decodes raw models.dev JSON bytes into a ModelsDevCatalog.
func ParseModelsDev(raw []byte, source string) (ModelsDevCatalog, error) {
	var providers map[string]rawModelsDevProvider
	if err := json.Unmarshal(raw, &providers); err != nil {
		return ModelsDevCatalog{}, err
	}
	cat := ModelsDevCatalog{
		SyncedAt: time.Now().UTC(),
		Source:   source,
		Models:   make(map[string]ModelsDevEntry),
	}
	for provKey, prov := range providers {
		pid := strings.TrimSpace(prov.ID)
		if pid == "" {
			pid = strings.TrimSpace(provKey)
		}
		for modelKey, m := range prov.Models {
			mid := strings.TrimSpace(m.ID)
			if mid == "" {
				mid = strings.TrimSpace(modelKey)
			}
			if mid == "" {
				continue
			}
			vision := m.Attachment
			for _, mod := range m.Modalities.Input {
				if strings.EqualFold(strings.TrimSpace(mod), "image") {
					vision = true
					break
				}
			}
			entry := ModelsDevEntry{
				ProviderID:     pid,
				ModelID:        mid,
				Name:           strings.TrimSpace(m.Name),
				ContextLimit:   m.Limit.Context,
				MaxOutput:      m.Limit.Output,
				CostInput:      m.Cost.Input,
				CostOutput:     m.Cost.Output,
				CostCacheRead:  m.Cost.CacheRead,
				CostCacheWrite: m.Cost.CacheWrite,
				Reasoning:      m.Reasoning,
				Vision:         vision,
				ToolCall:       m.ToolCall,
			}
			cat.Models[strings.ToLower(pid+"/"+mid)] = entry
			lowerMid := strings.ToLower(mid)
			if _, exists := cat.Models[lowerMid]; !exists {
				cat.Models[lowerMid] = entry
			}
		}
	}
	return cat, nil
}

// Lookup finds model metadata by full public ID or bare upstream ID.
func (c ModelsDevCatalog) Lookup(publicID, upstreamID string) (ModelsDevEntry, bool) {
	if len(c.Models) == 0 {
		return ModelsDevEntry{}, false
	}
	if e, ok := c.Models[strings.ToLower(strings.TrimSpace(publicID))]; ok {
		return e, true
	}
	if e, ok := c.Models[strings.ToLower(strings.TrimSpace(upstreamID))]; ok {
		return e, true
	}
	if idx := strings.LastIndex(publicID, "/"); idx >= 0 {
		if e, ok := c.Models[strings.ToLower(strings.TrimSpace(publicID[idx+1:]))]; ok {
			return e, true
		}
	}
	return ModelsDevEntry{}, false
}

// SaveModelsDevCache atomically writes the catalog cache to disk.
func SaveModelsDevCache(path string, cat ModelsDevCatalog) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("cache_path_required")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(cat, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, encoded, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// LoadModelsDevCache reads a previously saved catalog cache from disk.
func LoadModelsDevCache(path string) (ModelsDevCatalog, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ModelsDevCatalog{}, err
	}
	var cat ModelsDevCatalog
	if err := json.Unmarshal(raw, &cat); err != nil {
		return ModelsDevCatalog{}, err
	}
	if cat.Models == nil {
		cat.Models = map[string]ModelsDevEntry{}
	}
	return cat, nil
}
