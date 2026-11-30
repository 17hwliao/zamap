package library

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixtureEnv(t *testing.T) (Env, string) {
	t.Helper()
	home := t.TempDir()
	for _, dir := range []string{".codex", ".claude", ".gemini", ".config/opencode"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return Env{HomeDir: home}, home
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestApplyCreatesFileAndRollbackRemovesIt(t *testing.T) {
	env, home := fixtureEnv(t)
	dataDir := t.TempDir()
	content := "始终使用简体中文回答。"

	result, err := Apply(env, dataDir, AgentCodex, "lib_demo", content)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".codex", "AGENTS.md")
	if !result.Created || result.BackupID == "" {
		t.Fatalf("result = %+v", result)
	}
	written := readFile(t, path)
	if !strings.Contains(written, "<!-- agentmesh:begin lib_demo -->") ||
		!strings.Contains(written, content) ||
		!strings.Contains(written, "<!-- agentmesh:end lib_demo -->") {
		t.Fatalf("written block = %q", written)
	}

	rolled, err := Rollback(env, dataDir, AgentCodex, "lib_demo", result.BlockHash, false)
	if err != nil {
		t.Fatal(err)
	}
	if !rolled.Changed || !rolled.Removed {
		t.Fatalf("rollback = %+v", rolled)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("created file still exists: %v", err)
	}
}

func TestApplyKeepsExistingTextAndReplacesOnlyBlock(t *testing.T) {
	env, home := fixtureEnv(t)
	dataDir := t.TempDir()
	path := filepath.Join(home, ".claude", "CLAUDE.md")
	original := "# 我的规则\n\n保留这一行。\n"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := Apply(env, dataDir, AgentClaudeCode, "lib_demo", "第一版"); err != nil {
		t.Fatal(err)
	}
	result, err := Apply(env, dataDir, AgentClaudeCode, "lib_demo", "第二版")
	if err != nil {
		t.Fatal(err)
	}
	if result.Created {
		t.Fatal("existing file reported as created")
	}
	written := readFile(t, path)
	if strings.Count(written, "<!-- agentmesh:begin lib_demo -->") != 1 {
		t.Fatalf("duplicate blocks: %q", written)
	}
	if !strings.Contains(written, "保留这一行。") || !strings.Contains(written, "第二版") ||
		strings.Contains(written, "第一版") {
		t.Fatalf("written = %q", written)
	}

	if _, err := Rollback(env, dataDir, AgentClaudeCode, "lib_demo", result.BlockHash, false); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, path); got != original {
		t.Fatalf("rollback = %q, want %q", got, original)
	}
}

func TestRollbackRejectsManualEditUnlessForced(t *testing.T) {
	env, home := fixtureEnv(t)
	dataDir := t.TempDir()
	result, err := Apply(env, dataDir, AgentGeminiCLI, "lib_demo", "原始内容")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".gemini", "GEMINI.md")
	edited := strings.ReplaceAll(readFile(t, path), "原始内容", "手工改过的内容")
	if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Rollback(env, dataDir, AgentGeminiCLI, "lib_demo", result.BlockHash, false); err == nil {
		t.Fatal("expected library_block_modified")
	}
	forced, err := Rollback(env, dataDir, AgentGeminiCLI, "lib_demo", result.BlockHash, true)
	if err != nil {
		t.Fatal(err)
	}
	if !forced.Removed {
		t.Fatalf("forced rollback = %+v", forced)
	}
}

func TestPreviewDoesNotWrite(t *testing.T) {
	env, home := fixtureEnv(t)
	change, err := Preview(env, AgentOpenCode, "lib_demo", "预览内容")
	if err != nil {
		t.Fatal(err)
	}
	if !change.Created || !change.Changed || !strings.Contains(change.Diff, "+预览内容") {
		t.Fatalf("change = %+v", change)
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "opencode", "AGENTS.md")); !os.IsNotExist(err) {
		t.Fatalf("preview wrote a file: %v", err)
	}
}

func TestValidationRejectsMarkersOversizeAndUnknownAgent(t *testing.T) {
	env, _ := fixtureEnv(t)
	for _, content := range []string{
		"",
		"   ",
		"x <!-- agentmesh:begin other --> y",
		strings.Repeat("x", MaxContentBytes+1),
	} {
		if _, err := Preview(env, AgentCodex, "lib_demo", content); err == nil {
			t.Fatalf("accepted content %q", content)
		}
	}
	if _, err := Preview(env, "unknown", "lib_demo", "ok"); err == nil {
		t.Fatal("unknown agent accepted")
	}
}

func TestUnavailableAgentIsRejected(t *testing.T) {
	home := t.TempDir()
	env := Env{HomeDir: home}
	if _, err := Apply(env, t.TempDir(), AgentCodex, "lib_demo", "内容"); err == nil {
		t.Fatal("missing .codex directory accepted")
	}
}

func TestReparsePointIsRejected(t *testing.T) {
	env, home := fixtureEnv(t)
	previous := reparseCheck
	reparseCheck = func(path string, _ os.FileInfo) bool {
		return strings.Contains(strings.ToLower(path), "junction")
	}
	defer func() { reparseCheck = previous }()

	junctionHome := filepath.Join(home, "junction")
	if err := os.MkdirAll(filepath.Join(junctionHome, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	env.HomeDir = junctionHome
	if _, err := Apply(env, t.TempDir(), AgentCodex, "lib_demo", "内容"); err == nil {
		t.Fatal("reparse path accepted")
	}
}

func TestRollbackPreservesCRLFFileBytes(t *testing.T) {
	env, home := fixtureEnv(t)
	dataDir := t.TempDir()
	path := filepath.Join(home, ".codex", "AGENTS.md")
	original := "# rules\r\nkeep this line\r\n"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := Apply(env, dataDir, AgentCodex, "lib_crlf", "managed\ncontent")
	if err != nil {
		t.Fatal(err)
	}
	written := strings.ReplaceAll(readFile(t, path), "\r\n", "\n")
	written = strings.ReplaceAll(written, "\n", "\r\n")
	if err := os.WriteFile(path, []byte(written), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Rollback(env, dataDir, AgentCodex, "lib_crlf", result.BlockHash, false); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, path); got != original {
		t.Fatalf("CRLF rollback = %q, want %q", got, original)
	}
}

func TestRollbackHashPreservesBlockWhitespace(t *testing.T) {
	env, home := fixtureEnv(t)
	dataDir := t.TempDir()
	content := "  indented first line\nsecond line with trailing spaces  "
	result, err := Apply(env, dataDir, AgentCodex, "lib_whitespace", content)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Rollback(env, dataDir, AgentCodex, "lib_whitespace", result.BlockHash, false); err != nil {
		t.Fatalf("unmodified whitespace block should roll back: %v", err)
	}

	second, err := Apply(env, dataDir, AgentCodex, "lib_whitespace_edit", content)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".codex", "AGENTS.md")
	edited := strings.Replace(readFile(t, path), content, content+" ", 1)
	if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Rollback(env, dataDir, AgentCodex, "lib_whitespace_edit", second.BlockHash, false); err == nil {
		t.Fatal("manual block edit must still be rejected")
	}
}
