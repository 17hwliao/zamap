package agentconfig

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFixture(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestListReadsSupportedAgents(t *testing.T) {
	home := t.TempDir()
	writeFixture(t, filepath.Join(home, ".codex", "config.toml"), `# codex
model = "old-model"
model_provider = "custom"

[model_providers.custom]
base_url = "https://example.invalid/v1"
`)
	writeFixture(t, filepath.Join(home, ".claude", "settings.json"), `{
  "env": {
    "ANTHROPIC_BASE_URL": "http://127.0.0.1:9999",
    "ANTHROPIC_MODEL": "claude-old"
  }
}
`)
	writeFixture(t, filepath.Join(home, ".config", "opencode", "opencode.json"), `{
  "model": "other/model",
  "provider": {"agentmesh": {"options": {"baseURL": "http://127.0.0.1:7777/v1"}}}
}
`)
	writeFixture(t, filepath.Join(home, ".gemini", "settings.json"), `{"model":{"name":"gemini-old"}}`)

	states := List(Env{Home: home})
	byID := map[string]State{}
	for _, state := range states {
		byID[state.ID] = state
	}
	if got := byID["codex"].Current.Model; got != "old-model" {
		t.Fatalf("codex model = %q", got)
	}
	if got := byID["codex"].Current.BaseURL; got != "https://example.invalid/v1" {
		t.Fatalf("codex base = %q", got)
	}
	if got := byID["claude-code"].Current.Model; got != "claude-old" {
		t.Fatalf("claude model = %q", got)
	}
	if got := byID["opencode"].Current.Model; got != "other/model" {
		t.Fatalf("opencode model = %q", got)
	}
	if got := byID["gemini-cli"].Current.Model; got != "gemini-old" {
		t.Fatalf("gemini model = %q", got)
	}
	if byID["gemini-cli"].Support != "full" {
		t.Fatalf("gemini support = %q", byID["gemini-cli"].Support)
	}
}

func TestOpenCodePreviewApplyRollback(t *testing.T) {
	home := t.TempDir()
	dataDir := t.TempDir()
	path := filepath.Join(home, ".config", "opencode", "opencode.json")
	original := `{
  "$schema": "https://opencode.ai/config.json",
  "theme": "system",
  "enabled_providers": ["other"],
  "provider": {
    "other": {"npm": "@ai-sdk/openai-compatible", "options": {"baseURL": "http://127.0.0.1:1/v1", "apiKey": "sk-existing-secret-123456"}}
  }
}
`
	writeFixture(t, path, original)

	target := Target{Model: "groq/llama-3.3-70b", BaseURL: "http://127.0.0.1:18080", APIKey: "agm-secret-key"}
	change, err := Preview(Env{Home: home}, "opencode", target)
	if err != nil {
		t.Fatal(err)
	}
	if !change.Changed {
		t.Fatal("expected a change")
	}
	if strings.Contains(change.After, "agm-secret-key") {
		t.Fatal("preview leaked the api key")
	}
	if !strings.Contains(change.After, "{{REDACTED}}") {
		t.Fatal("preview did not mark the redacted api key")
	}
	if strings.Contains(change.Before, "sk-existing-secret-123456") {
		t.Fatal("preview leaked an existing upstream key")
	}
	if strings.Contains(change.Diff, "sk-existing-secret-123456") || strings.Contains(change.Diff, "agm-secret-key") {
		t.Fatal("diff leaked a credential")
	}
	if !strings.Contains(change.Diff, "agentmesh/") {
		t.Fatalf("diff missing model update: %s", change.Diff)
	}

	result, err := Apply(Env{Home: home}, dataDir, "opencode", target)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Changed || !result.Verified || result.BackupID == "" {
		t.Fatalf("unexpected result: %+v", result)
	}
	updated := readFixture(t, path)
	if !strings.Contains(updated, `"model": "agentmesh/groq/llama-3.3-70b"`) {
		t.Fatalf("model not written: %s", updated)
	}
	if !strings.Contains(updated, `"baseURL": "http://127.0.0.1:18080/v1"`) {
		t.Fatalf("base url not written: %s", updated)
	}
	if !strings.Contains(updated, "other") || !strings.Contains(updated, `"theme": "system"`) {
		t.Fatalf("unrelated config was removed: %s", updated)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(updated), &parsed); err != nil {
		t.Fatalf("written config is not valid json: %v", err)
	}

	backups, err := Backups(dataDir, "opencode")
	if err != nil || len(backups) != 1 {
		t.Fatalf("backups = %+v err=%v", backups, err)
	}
	if _, err := Rollback(Env{Home: home}, dataDir, "opencode", result.BackupID); err != nil {
		t.Fatal(err)
	}
	if got := readFixture(t, path); got != original {
		t.Fatalf("rollback mismatch:\n%s", got)
	}
}

func TestOpenCodeCreatesNewFileAndRollbackRemovesIt(t *testing.T) {
	home := t.TempDir()
	dataDir := t.TempDir()
	path := filepath.Join(home, ".config", "opencode", "opencode.json")
	target := Target{Model: "local/model", BaseURL: "http://127.0.0.1:18080"}
	result, err := Apply(Env{Home: home}, dataDir, "opencode", target)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Verified {
		t.Fatalf("not verified: %+v", result)
	}
	updated := readFixture(t, path)
	if !strings.Contains(updated, "{env:AGENTMESH_API_KEY}") {
		t.Fatalf("missing env key placeholder: %s", updated)
	}
	if _, err := Rollback(Env{Home: home}, dataDir, "opencode", result.BackupID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected file removal, got %v", err)
	}
}

func TestOpenCodePreservesJSONComments(t *testing.T) {
	home := t.TempDir()
	writeFixture(t, filepath.Join(home, ".config", "opencode", "opencode.json"), `{
  // user comment
  "model": "other/model"
}
`)
	change, err := Preview(Env{Home: home}, "opencode", Target{Model: "x/y", BaseURL: "http://127.0.0.1:18080"})
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if !strings.Contains(change.After, "// user comment") {
		t.Fatalf("comment lost:\n%s", change.After)
	}
}

func TestClaudeCodeApplyKeepsUnrelatedEnv(t *testing.T) {
	home := t.TempDir()
	dataDir := t.TempDir()
	path := filepath.Join(home, ".claude", "settings.json")
	writeFixture(t, path, `{
  "env": {
    "HTTP_PROXY": "http://127.0.0.1:7890",
    "ANTHROPIC_MODEL": "old"
  },
  "permissions": {"allow": ["Bash(ls:*)"]}
}
`)
	result, err := Apply(Env{Home: home}, dataDir, "claude-code", Target{
		Model: "groq/llama-3.3-70b", BaseURL: "http://127.0.0.1:18080", APIKey: "agm-key",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Verified {
		t.Fatalf("not verified: %+v", result)
	}
	updated := readFixture(t, path)
	for _, want := range []string{
		`"ANTHROPIC_BASE_URL": "http://127.0.0.1:18080"`,
		`"ANTHROPIC_AUTH_TOKEN": "agm-key"`,
		`"ANTHROPIC_MODEL": "groq/llama-3.3-70b"`,
		`"CLAUDE_CODE_MAX_OUTPUT_TOKENS": "4096"`,
		`"HTTP_PROXY": "http://127.0.0.1:7890"`,
		`"permissions"`,
	} {
		if !strings.Contains(updated, want) {
			t.Fatalf("missing %q in:\n%s", want, updated)
		}
	}
}

func TestCodexApplyPreservesCommentsAndOtherSections(t *testing.T) {
	home := t.TempDir()
	dataDir := t.TempDir()
	path := filepath.Join(home, ".codex", "config.toml")
	catalogPath := filepath.Join(home, ".codex", "agentmesh-models.json")
	original := `# keep this comment
model = "old-model" # inline note
model_provider = "custom"
approval_policy = "on-request"

[projects."C:\\demo\\[repo]"]
trust_level = "trusted"

[mcp_servers.demo]
command = "npx"

# custom provider stays untouched
[model_providers.custom]
name = "Custom"
base_url = "https://example.invalid/v1"
experimental_bearer_token = "old-custom-secret"
`
	writeFixture(t, path, original)
	target := Target{
		Model:           "workbuddy/deepseek-v4.1-flash",
		BaseURL:         "http://127.0.0.1:18080",
		APIKey:          "agm_local_secret_token_123456",
		ReasoningEffort: "high",
	}
	preview, err := Preview(Env{Home: home}, "codex", target)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{preview.Before, preview.After, preview.Diff} {
		if strings.Contains(field, "agm_local_secret_token_123456") || strings.Contains(field, "old-custom-secret") {
			t.Fatalf("codex preview leaked secret:\n%s", field)
		}
	}
	if !strings.Contains(preview.After, "{{REDACTED}}") {
		t.Fatalf("codex preview missing {{REDACTED}}:\n%s", preview.After)
	}

	result, err := Apply(Env{Home: home}, dataDir, "codex", target)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Verified {
		t.Fatalf("not verified: %+v", result)
	}
	updated := readFixture(t, path)
	for _, want := range []string{
		"# keep this comment",
		`model = "workbuddy/deepseek-v4.1-flash"`,
		`model_reasoning_effort = "high"`,
		`model_provider = "agentmesh"`,
		`model_catalog_json =`,
		`approval_policy = "on-request"`,
		`[projects."C:\\demo\\[repo]"]`,
		`[mcp_servers.demo]`,
		`[model_providers.custom]`,
		`base_url = "https://example.invalid/v1"`,
		`[model_providers.agentmesh]`,
		`name = "AgentMesh"`,
		`base_url = "http://127.0.0.1:18080/v1"`,
		`wire_api = "responses"`,
		`experimental_bearer_token = "agm_local_secret_token_123456"`,
	} {
		if !strings.Contains(updated, want) {
			t.Fatalf("missing %q in:\n%s", want, updated)
		}
	}
	if strings.Contains(updated, `wire_api = "chat"`) || strings.Contains(updated, "old-model") {
		t.Fatalf("unexpected legacy codex config:\n%s", updated)
	}
	catRaw := readFixture(t, catalogPath)
	if !strings.Contains(catRaw, `"slug": "workbuddy/deepseek-v4.1-flash"`) || !strings.Contains(catRaw, `"base_instructions"`) {
		t.Fatalf("unexpected agentmesh-models.json:\n%s", catRaw)
	}
	current, err := readCodex([]byte(updated))
	if err != nil {
		t.Fatal(err)
	}
	if current.Model != "workbuddy/deepseek-v4.1-flash" || current.Provider != "agentmesh" || current.ReasoningEffort != "high" {
		t.Fatalf("read back = %+v", current)
	}
	if _, err := Rollback(Env{Home: home}, dataDir, "codex", result.BackupID); err != nil {
		t.Fatal(err)
	}
	if got := readFixture(t, path); got != original {
		t.Fatalf("rollback mismatch:\n%s", got)
	}
	if _, err := os.Stat(catalogPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected newly created agentmesh-models.json to be removed on rollback, got %v", err)
	}
}

func TestCodexCreatesNewFileAndRollbackRemovesIt(t *testing.T) {
	codexHome := filepath.Join(t.TempDir(), "isolated-codex")
	dataDir := t.TempDir()
	path := filepath.Join(codexHome, "config.toml")
	catalogPath := filepath.Join(codexHome, "agentmesh-models.json")
	result, err := Apply(Env{CodexHome: codexHome}, dataDir, "codex", Target{
		Model: "local/model", BaseURL: "http://127.0.0.1:18080",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Verified {
		t.Fatalf("not verified: %+v", result)
	}
	updated := readFixture(t, path)
	if !strings.Contains(updated, `model = "local/model"`) ||
		!strings.Contains(updated, `wire_api = "responses"`) ||
		!strings.Contains(updated, `[model_providers.agentmesh]`) {
		t.Fatalf("unexpected codex config:\n%s", updated)
	}
	if _, err := os.Stat(catalogPath); err != nil {
		t.Fatalf("expected agentmesh-models.json to exist: %v", err)
	}
	if _, err := Rollback(Env{CodexHome: codexHome}, dataDir, "codex", result.BackupID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected file removal, got %v", err)
	}
	if _, err := os.Stat(catalogPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected catalog removal, got %v", err)
	}
}

func TestGeminiPreviewApplyRollback(t *testing.T) {
	home := t.TempDir()
	dataDir := t.TempDir()
	env := Env{Home: home}
	res, err := Apply(env, dataDir, "gemini-cli", Target{Model: "google/gemini-2.5-pro", BaseURL: "http://127.0.0.1:18080", APIKey: "agm_gem_key"})
	if err != nil {
		t.Fatalf("Apply gemini-cli failed: %v", err)
	}
	if !res.Verified {
		t.Fatalf("expected gemini-cli apply verified")
	}
	if _, err := Rollback(env, dataDir, "gemini-cli", res.BackupID); err != nil {
		t.Fatalf("Rollback gemini-cli failed: %v", err)
	}
}

func TestTargetValidationRejectsQueryAndUserinfo(t *testing.T) {
	for _, base := range []string{
		"http://127.0.0.1:18080/?x=1",
		"http://user:pass@127.0.0.1:18080",
		"ftp://127.0.0.1:18080",
	} {
		if _, err := Preview(Env{Home: t.TempDir()}, "opencode", Target{Model: "a/b", BaseURL: base}); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("base %q err = %v", base, err)
		}
	}
}

func TestApplyWithoutChangeDoesNotCreateBackup(t *testing.T) {
	home := t.TempDir()
	dataDir := t.TempDir()
	path := filepath.Join(home, ".config", "opencode", "opencode.json")
	target := Target{Model: "local/model", BaseURL: "http://127.0.0.1:18080", APIKey: "agm-key"}
	if _, err := Apply(Env{Home: home}, dataDir, "opencode", target); err != nil {
		t.Fatal(err)
	}
	first := readFixture(t, path)
	result, err := Apply(Env{Home: home}, dataDir, "opencode", target)
	if err != nil {
		t.Fatal(err)
	}
	if result.Changed || result.BackupID != "" {
		t.Fatalf("expected idempotent apply: %+v", result)
	}
	if got := readFixture(t, path); got != first {
		t.Fatal("idempotent apply changed the file")
	}
}

func TestTopLevelInsertionDoesNotSplitMultilineArray(t *testing.T) {
	raw := []byte(`# keep
notify = [
  "desktop",
  "webhook",
]

[model_providers.custom]
name = "Custom"
`)
	out := string(tomlSetTopLevel(raw, "model", "agentmesh/model"))
	lines := strings.Split(out, "\n")
	closeArray, modelLine, sectionLine := -1, -1, -1
	for index, line := range lines {
		switch {
		case strings.TrimSpace(line) == "]":
			closeArray = index
		case strings.HasPrefix(line, `model = "agentmesh/model"`):
			modelLine = index
		case strings.TrimSpace(line) == "[model_providers.custom]":
			sectionLine = index
		}
	}
	if closeArray < 0 || modelLine < 0 || sectionLine < 0 {
		t.Fatalf("missing expected TOML lines:\n%s", out)
	}
	if !(closeArray < modelLine && modelLine < sectionLine) {
		t.Fatalf("top-level key inserted before multiline array completed:\n%s", out)
	}
	if !strings.Contains(out, "\"desktop\",\n  \"webhook\",\n]") {
		t.Fatalf("multiline array was changed:\n%s", out)
	}
}

func TestRejectUnsafePathChecksAncestors(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(outside, "opencode"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, ".config")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	err := rejectUnsafePath(filepath.Join(link, "opencode", "opencode.json"))
	if !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("ancestor symlink error = %v, want %v", err, ErrUnsafePath)
	}
}
