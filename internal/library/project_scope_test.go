package library

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectScopeInstructionMCPSkillSubagentAndRollback(t *testing.T) {
	home := t.TempDir()
	proj := t.TempDir()
	dataDir := t.TempDir()
	env := Env{HomeDir: home, ProjectDir: proj}

	// Pre-populate user content in CLAUDE.md and .mcp.json so rollback preserves it.
	claudePath := filepath.Join(proj, "CLAUDE.md")
	if err := os.WriteFile(claudePath, []byte("# User Project Rules\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mcpPath := filepath.Join(proj, ".mcp.json")
	if err := os.WriteFile(mcpPath, []byte(`{"mcpServers":{"existing":{"command":"echo"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Instruction -> CLAUDE.md, AGENTS.md, GEMINI.md
	resInstr, err := ApplyByKind(env, dataDir, AgentClaudeCode, "lib_instr", KindInstruction, "rules", "Always write tests.")
	if err != nil {
		t.Fatalf("instruction apply failed: %v", err)
	}
	if resInstr.Path != claudePath {
		t.Fatalf("instruction path=%s want=%s", resInstr.Path, claudePath)
	}
	if _, err := ApplyByKind(env, dataDir, AgentCodex, "lib_instr", KindInstruction, "rules", "Always write tests."); err != nil {
		t.Fatalf("codex instruction apply failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(proj, "AGENTS.md")); err != nil {
		t.Fatalf("expected AGENTS.md in project dir: %v", err)
	}
	if _, err := ApplyByKind(env, dataDir, AgentGeminiCLI, "lib_instr", KindInstruction, "rules", "Always write tests."); err != nil {
		t.Fatalf("gemini instruction apply failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(proj, "GEMINI.md")); err != nil {
		t.Fatalf("expected GEMINI.md in project dir: %v", err)
	}

	// 2. MCP Server -> <ProjectDir>/.mcp.json
	resMCP, err := ApplyByKind(env, dataDir, AgentClaudeCode, "lib_mcp", KindMCPServer, "zamap", `{"url":"http://127.0.0.1:18080/mcp"}`)
	if err != nil {
		t.Fatalf("mcp apply failed: %v", err)
	}
	if resMCP.Path != mcpPath {
		t.Fatalf("mcp path=%s want=%s", resMCP.Path, mcpPath)
	}

	// 3. Skill -> <ProjectDir>/.claude/skills/<slug>/SKILL.md
	resSkill, err := ApplyByKind(env, dataDir, AgentClaudeCode, "lib_skill", KindSkill, "go-review", "# Go Review Skill")
	if err != nil {
		t.Fatalf("skill apply failed: %v", err)
	}
	wantSkill := filepath.Join(proj, ".claude", "skills", "go-review", "SKILL.md")
	if resSkill.Path != wantSkill {
		t.Fatalf("skill path=%s want=%s", resSkill.Path, wantSkill)
	}

	// 4. Subagent -> <ProjectDir>/.claude/agents/<slug>.md
	resSub, err := ApplyByKind(env, dataDir, AgentClaudeCode, "lib_sub", KindSubagent, "security-auditor", "# Security Auditor")
	if err != nil {
		t.Fatalf("subagent apply failed: %v", err)
	}
	wantSub := filepath.Join(proj, ".claude", "agents", "security-auditor.md")
	if resSub.Path != wantSub {
		t.Fatalf("subagent path=%s want=%s", resSub.Path, wantSub)
	}

	// Rollback instruction preserves user content
	if _, err := RollbackByKind(env, dataDir, AgentClaudeCode, "lib_instr", KindInstruction, "rules", resInstr.BlockHash, false); err != nil {
		t.Fatalf("instruction rollback failed: %v", err)
	}
	afterClaude, err := os.ReadFile(claudePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(afterClaude), "# User Project Rules") || strings.Contains(string(afterClaude), "Always write tests.") {
		t.Fatalf("unexpected CLAUDE.md after rollback: %q", string(afterClaude))
	}

	// Rollback MCP preserves existing server and removes only zamap
	if _, err := RollbackByKind(env, dataDir, AgentClaudeCode, "lib_mcp", KindMCPServer, "zamap", resMCP.BlockHash, false); err != nil {
		t.Fatalf("mcp rollback failed: %v", err)
	}
	afterMCP, err := os.ReadFile(mcpPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(afterMCP), "existing") || strings.Contains(string(afterMCP), "zamap") {
		t.Fatalf("unexpected .mcp.json after rollback: %q", string(afterMCP))
	}

	// Rollback skill & subagent removes managed files
	if _, err := RollbackByKind(env, dataDir, AgentClaudeCode, "lib_skill", KindSkill, "go-review", resSkill.BlockHash, false); err != nil {
		t.Fatalf("skill rollback failed: %v", err)
	}
	if _, err := os.Stat(wantSkill); !os.IsNotExist(err) {
		t.Fatalf("expected skill file removed")
	}
	if _, err := RollbackByKind(env, dataDir, AgentClaudeCode, "lib_sub", KindSubagent, "security-auditor", resSub.BlockHash, false); err != nil {
		t.Fatalf("subagent rollback failed: %v", err)
	}
	if _, err := os.Stat(wantSub); !os.IsNotExist(err) {
		t.Fatalf("expected subagent file removed")
	}
}

func TestProjectScopeRejectsTraversal(t *testing.T) {
	base := t.TempDir()
	env := Env{HomeDir: base, ProjectDir: filepath.Join(base, "..", "escape")}
	if _, err := ValidateProjectDir(env.ProjectDir); err == nil {
		t.Fatal("expected traversal project dir to be rejected")
	}
	if _, err := ValidateProjectDir("relative/dir"); err == nil {
		t.Fatal("expected relative project dir to be rejected")
	}
}
