package presets

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestBuiltinPresetsCatalog(t *testing.T) {
	all := List()
	if len(all) < 40 {
		t.Fatalf("expected >= 40 built-in presets, got %d", len(all))
	}
	seen := map[string]bool{}
	for _, p := range all {
		if seen[p.Slug] {
			t.Fatalf("duplicate preset slug: %s", p.Slug)
		}
		seen[p.Slug] = true
		if p.BaseURL == "" || p.Name == "" || p.Kind == "" {
			t.Fatalf("incomplete preset %+v", p)
		}
	}
	if p, ok := Find("deepseek"); !ok || p.BaseURL != "https://api.deepseek.com/v1" {
		t.Fatalf("Find(deepseek) unexpected: %+v ok=%v", p, ok)
	}
	if p, ok := Find("gemini"); !ok || p.Kind != "gemini" {
		t.Fatalf("Find(gemini) unexpected: %+v ok=%v", p, ok)
	}
}

func TestImporters(t *testing.T) {
	ccRaw := []byte(`{"env":{"ANTHROPIC_BASE_URL":"https://relay.example.com","ANTHROPIC_AUTH_TOKEN":"sk-cc","ANTHROPIC_MODEL":"claude-sonnet-4-5"}}`)
	imported, err := ImportFromClaudeCode(ccRaw)
	if err != nil || len(imported) != 1 || imported[0].APIKey != "sk-cc" {
		t.Fatalf("ImportFromClaudeCode unexpected: %+v err=%v", imported, err)
	}

	ocRaw := []byte(`{"provider":{"myrelay":{"name":"My Relay","options":{"baseURL":"https://r.example.com/v1","apiKey":"sk-oc"},"models":{"m1":{}}}}}`)
	imported, err = ImportFromOpenCode(ocRaw)
	if err != nil || len(imported) != 1 || imported[0].Slug != "myrelay" {
		t.Fatalf("ImportFromOpenCode unexpected: %+v err=%v", imported, err)
	}

	link, err := ImportFromImportLink("zamap://import?slug=deepseek&api_key=sk-ds-123")
	if err != nil || link.BaseURL != "https://api.deepseek.com/v1" || link.APIKey != "sk-ds-123" {
		t.Fatalf("ImportFromImportLink unexpected: %+v err=%v", link, err)
	}

	codexTOML := []byte(`
model = "gpt-5"
model_provider = "mycodex"

[model_providers.mycodex]
name = "My Codex Relay"
base_url = "https://codex-relay.example.com/v1"
api_key = "sk-codex-1"
`)
	imported, err = ImportBySource("codex", codexTOML)
	if err != nil || len(imported) != 1 || imported[0].Slug != "mycodex" || imported[0].APIKey != "sk-codex-1" || len(imported[0].Models) != 1 {
		t.Fatalf("ImportFromCodexTOML unexpected: %+v err=%v", imported, err)
	}

	ccSwitchJSON := []byte(`{"claude":[{"id":"relay-1","name":"Relay 1","settingsConfig":{"env":{"ANTHROPIC_BASE_URL":"https://ccswitch.example.com/v1","ANTHROPIC_AUTH_TOKEN":"sk-ccs","ANTHROPIC_MODEL":"claude-sonnet-4-5"}}}]}`)
	imported, err = ImportBySource("cc-switch", ccSwitchJSON)
	if err != nil || len(imported) != 1 || imported[0].BaseURL != "https://ccswitch.example.com/v1" || imported[0].APIKey != "sk-ccs" {
		t.Fatalf("ImportFromCCSwitch unexpected: %+v err=%v", imported, err)
	}

	almaJSON := []byte(`{"providers":[{"id":"alma-ds","name":"Alma DeepSeek","baseURL":"https://api.deepseek.com/v1","apiKey":"sk-alma","models":["deepseek-chat","deepseek-reasoner"]}]}`)
	imported, err = ImportBySource("alma", almaJSON)
	if err != nil || len(imported) != 1 || imported[0].Slug != "alma-ds" || len(imported[0].Models) != 2 {
		t.Fatalf("ImportFromAlma unexpected: %+v err=%v", imported, err)
	}
}

func TestFetchModelsDevAndCache(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"openai": {
				"id": "openai",
				"name": "OpenAI",
				"models": {
					"gpt-4o": {
						"id": "gpt-4o",
						"name": "GPT-4o",
						"reasoning": false,
						"tool_call": true,
						"modalities": {"input": ["text", "image"], "output": ["text"]},
						"cost": {"input": 2.5, "output": 10.0, "cache_read": 1.25},
						"limit": {"context": 128000, "output": 16384}
					}
				}
			}
		}`))
	}))
	defer srv.Close()

	cat, err := FetchModelsDev(context.Background(), srv.URL, srv.Client())
	if err != nil {
		t.Fatalf("FetchModelsDev failed: %v", err)
	}
	entry, ok := cat.Lookup("openai/gpt-4o", "gpt-4o")
	if !ok {
		t.Fatal("expected gpt-4o in catalog")
	}
	if entry.ContextLimit != 128000 || entry.MaxOutput != 16384 || !entry.Vision || !entry.ToolCall || entry.CostInput != 2.5 {
		t.Fatalf("unexpected entry: %+v", entry)
	}

	cachePath := filepath.Join(t.TempDir(), "modelsdev-cache.json")
	if err := SaveModelsDevCache(cachePath, cat); err != nil {
		t.Fatalf("SaveModelsDevCache failed: %v", err)
	}
	loaded, err := LoadModelsDevCache(cachePath)
	if err != nil {
		t.Fatalf("LoadModelsDevCache failed: %v", err)
	}
	if _, ok := loaded.Lookup("", "gpt-4o"); !ok {
		t.Fatal("expected cached gpt-4o after reload")
	}
}
