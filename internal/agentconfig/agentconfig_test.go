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
	if byID["gemini-cli"].Support != "read_only" {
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

func TestOpenCodeRejectsJSONComments(t *testing.T) {
	home := t.TempDir()
	writeFixture(t, filepath.Join(home, ".config", "opencode", "opencode.json"), `{
  // user comment
  "model": "other/model"
}
`)
	_, err := Preview(Env{Home: home}, "opencode", Target{Model: "x/y", BaseURL: "http://127.0.0.1:18080"})
	if !errors.Is(err, ErrJSONComments) {
		t.Fatalf("err = %v", err)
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
	original := `# keep this comment
model = "old-model" # inline note
model_provider = "custom"
approval_policy = "on-request"

# custom provider stays untouched
[model_providers.custom]
name = "Custom"
base_url = "https://example.invalid/v1"
`
	writeFixture(t, path, original)
	result, err := Apply(Env{Home: home}, dataDir, "codex", Target{
		Model: "groq/llama-3.3-70b", BaseURL: "http://127.0.0.1:18080",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Verified {
		t.Fatalf("not verified: %+v", result)
	}
	updated := readFixture(t, path)
	for _, want := range []string{
		"# keep this comment",
		`model = "groq/llama-3.3-70b"`,
		`model_provider = "agentmesh"`,
		`approval_policy = "on-request"`,
		`[model_providers.custom]`,
		`base_url = "https://example.invalid/v1"`,
		`[model_providers.agentmesh]`,
		`base_url = "http://127.0.0.1:18080/v1"`,
		`env_key = "AGENTMESH_API_KEY"`,
		`wire_api = "chat"`,
	} {
		if !strings.Contains(updated, want) {
			t.Fatalf("missing %q in:\n%s", want, updated)
		}
	}
	if strings.Contains(updated, "old-model") {
		t.Fatalf("old model remained:\n%s", updated)
	}
	current, err := readCodex([]byte(updated))
	if err != nil {
		t.Fatal(err)
	}
	if current.Model != "groq/llama-3.3-70b" || current.Provider != "agentmesh" {
		t.Fatalf("read back = %+v", current)
	}
	if _, err := Rollback(Env{Home: home}, dataDir, "codex", result.BackupID); err != nil {
		t.Fatal(err)
	}
	if got := readFixture(t, path); got != original {
		t.Fatalf("rollback mismatch:\n%s", got)
	}
}

func TestCodexCreatesNewFileAndRollbackRemovesIt(t *testing.T) {
	home := t.TempDir()
	dataDir := t.TempDir()
	path := filepath.Join(home, ".codex", "config.toml")
	result, err := Apply(Env{Home: home}, dataDir, "codex", Target{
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
		!strings.Contains(updated, `[model_providers.agentmesh]`) {
		t.Fatalf("unexpected codex config:\n%s", updated)
	}
	if _, err := Rollback(Env{Home: home}, dataDir, "codex", result.BackupID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected file removal, got %v", err)
	}
}

func TestGeminiIsReadOnly(t *testing.T) {
	home := t.TempDir()
	_, err := Apply(Env{Home: home}, t.TempDir(), "gemini-cli", Target{Model: "x/y", BaseURL: "http://127.0.0.1:18080"})
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("err = %v", err)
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
