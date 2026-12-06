package presets

import "testing"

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
}
