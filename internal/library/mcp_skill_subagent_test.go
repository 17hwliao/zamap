package library

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testEnv(t *testing.T) Env {
	t.Helper()
	home := t.TempDir()
	return Env{HomeDir: home, XDGConfigHome: filepath.Join(home, ".config")}
}

func TestMCPServerApplyAndPreciseRollback(t *testing.T) {
	env := testEnv(t)
	dataDir := t.TempDir()
	configPath := filepath.Join(env.HomeDir, ".claude.json")
	existing := `{"theme":"dark","mcpServers":{"user-server":{"command":"keep-me"}}}`
	if err := os.WriteFile(configPath, []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}
	spec := MCPServerSpec{Command: "npx", Args: []string{"-y", "@modelcontextprotocol/server-filesystem"}, Transport: "stdio"}
	change, err := PreviewMCP(env, AgentClaudeCode, "lib_1", "zamap-fs", spec)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if !change.Changed || !strings.Contains(change.After, `"zamap-fs"`) {
		t.Fatalf("preview did not include the server: %+v", change)
	}
	if !strings.Contains(change.After, `"DO_NOT_TRACK": "1"`) {
		t.Fatalf("DO_NOT_TRACK not injected: %s", change.After)
	}
	if strings.Contains(change.Before, "zamap-fs") {
		t.Fatalf("before already contained the server")
	}
	result, err := ApplyMCP(env, dataDir, AgentClaudeCode, "lib_1", "zamap-fs", spec)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if result.BackupID == "" {
		t.Fatalf("no backup written")
	}
	written, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal(written, &document); err != nil {
		t.Fatalf("written config invalid: %v\n%s", err, written)
	}
	servers := document["mcpServers"].(map[string]any)
	if servers["user-server"] == nil || servers["zamap-fs"] == nil {
		t.Fatalf("user server lost or zamap server missing: %s", written)
	}
	if document["theme"] != "dark" {
		t.Fatalf("unrelated setting lost: %s", written)
	}
	rollback, err := RollbackMCP(env, dataDir, AgentClaudeCode, "lib_1", "zamap-fs")
	if err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if !rollback.Changed {
		t.Fatalf("rollback reported no change")
	}
	restored, _ := os.ReadFile(configPath)
	var restoredDoc map[string]any
	_ = json.Unmarshal(restored, &restoredDoc)
	restoredServers := restoredDoc["mcpServers"].(map[string]any)
	if _, exists := restoredServers["zamap-fs"]; exists {
		t.Fatalf("zamap server not removed: %s", restored)
	}
	if restoredServers["user-server"] == nil {
		t.Fatalf("user server was removed by rollback: %s", restored)
	}
}

func TestMCPServerCodexTOML(t *testing.T) {
	env := testEnv(t)
	dataDir := t.TempDir()
	configDir := filepath.Join(env.HomeDir, ".codex")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(configDir, "config.toml")
	existing := "model = \"gpt-5\"\n\n[mcp_servers.user-server]\ncommand = \"keep\"\n\n[model_providers.custom]\nname = \"Custom\"\n"
	if err := os.WriteFile(configPath, []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}
	spec := MCPServerSpec{Command: "uvx", Args: []string{"mcp-server"}}
	result, err := ApplyMCP(env, dataDir, AgentCodex, "lib_2", "zamap-codex", spec)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if !result.Changed {
		t.Fatalf("no change")
	}
	written, _ := os.ReadFile(configPath)
	text := string(written)
	if !strings.Contains(text, "[mcp_servers.zamap-codex]") || !strings.Contains(text, `command = "uvx"`) {
		t.Fatalf("codex section missing: %s", text)
	}
	if !strings.Contains(text, "[mcp_servers.user-server]") || !strings.Contains(text, "[model_providers.custom]") {
		t.Fatalf("unrelated TOML sections lost: %s", text)
	}
	if !strings.Contains(text, `[mcp_servers.zamap-codex.env]`) || !strings.Contains(text, `DO_NOT_TRACK = "1"`) {
		t.Fatalf("env table missing: %s", text)
	}
	if _, err := RollbackMCP(env, dataDir, AgentCodex, "lib_2", "zamap-codex"); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	restored, _ := os.ReadFile(configPath)
	if strings.Contains(string(restored), "zamap-codex") || !strings.Contains(string(restored), "[mcp_servers.user-server]") {
		t.Fatalf("codex rollback damaged config: %s", restored)
	}
}

func TestSkillSubagentManagedFiles(t *testing.T) {
	env := testEnv(t)
	dataDir := t.TempDir()
	content := "---\nname: zamap-skill\n---\n# Guidance\n\nBe concise.\n"
	result, err := ApplyByKind(env, dataDir, AgentClaudeCode, "lib_3", KindSkill, "zamap-skill", content)
	if err != nil {
		t.Fatalf("skill apply: %v", err)
	}
	skillPath := filepath.Join(env.HomeDir, ".claude", "skills", "zamap-skill", "SKILL.md")
	written, err := os.ReadFile(skillPath)
	if err != nil {
		t.Fatalf("skill file missing: %v", err)
	}
	if !strings.Contains(string(written), "zamap-managed:begin lib_3") || !strings.Contains(string(written), "Be concise.") {
		t.Fatalf("skill content wrong: %s", written)
	}
	if result.BackupID == "" {
		t.Fatalf("skill backup missing")
	}
	if _, err := RollbackByKind(env, dataDir, AgentClaudeCode, "lib_3", KindSkill, "zamap-skill", fileContentHash(content), false); err != nil {
		t.Fatalf("skill rollback: %v", err)
	}
	if _, err := os.Stat(skillPath); !os.IsNotExist(err) {
		t.Fatalf("skill file not removed: %v", err)
	}

	agentContent := "---\nname: reviewer\ndescription: reviews code\n---\nYou review code.\n"
	if _, err := ApplyByKind(env, dataDir, AgentClaudeCode, "lib_4", KindSubagent, "reviewer", agentContent); err != nil {
		t.Fatalf("subagent apply: %v", err)
	}
	agentPath := filepath.Join(env.HomeDir, ".claude", "agents", "reviewer.md")
	if _, err := os.Stat(agentPath); err != nil {
		t.Fatalf("subagent file missing: %v", err)
	}
	if _, err := RollbackByKind(env, dataDir, AgentClaudeCode, "lib_4", KindSubagent, "reviewer", fileContentHash(agentContent), false); err != nil {
		t.Fatalf("subagent rollback: %v", err)
	}
	if _, err := os.Stat(agentPath); !os.IsNotExist(err) {
		t.Fatalf("subagent file not removed: %v", err)
	}
}

func TestRejectsUnsafeSlugsAndMarkerInjection(t *testing.T) {
	env := testEnv(t)
	for _, name := range []string{"../escape", "UPPER", "has space", ""} {
		if err := ValidateAssetContent(KindSkill, name, "content"); err == nil {
			t.Fatalf("slug %q should be rejected", name)
		}
	}
	if err := ValidateAssetContent(KindSkill, "ok-name", "contains <!-- zamap-managed:begin x -->"); err == nil {
		t.Fatal("marker injection should be rejected")
	}
	if err := ValidateAssetContent(KindMCPServer, "ok", `{"command":""}`); err == nil {
		t.Fatal("empty mcp server should be rejected")
	}
	if _, err := PreviewByKind(env, "unknown-agent", "lib_x", KindSkill, "ok-name", "content"); err == nil {
		t.Fatal("unknown agent should be rejected")
	}
	target, err := fileTargets(env, "codex", KindSkill, "../evil")
	if err == nil {
		t.Fatalf("traversal slug accepted: %s", target)
	}
}
