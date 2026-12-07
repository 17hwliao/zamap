package platform

import (
	"context"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// AgentCLIVersion reports detection status and upgrade guidance for a local Agent CLI.
type AgentCLIVersion struct {
	Agent          string `json:"agent"`
	Binary         string `json:"binary"`
	Installed      bool   `json:"installed"`
	Version        string `json:"version,omitempty"`
	UpgradeCommand string `json:"upgrade_command"`
}

// VersionRunner runs a binary with args and returns combined output.
type VersionRunner func(ctx context.Context, binary string, args ...string) (string, error)

type agentCLISpec struct {
	Agent          string
	Binary         string
	Args           []string
	UpgradeCommand string
}

var defaultAgentCLIs = []agentCLISpec{
	{Agent: "claude-code", Binary: "claude", Args: []string{"--version"}, UpgradeCommand: "npm install -g @anthropic-ai/claude-code@latest"},
	{Agent: "codex", Binary: "codex", Args: []string{"--version"}, UpgradeCommand: "npm install -g @openai/codex@latest"},
	{Agent: "gemini-cli", Binary: "gemini", Args: []string{"--version"}, UpgradeCommand: "npm install -g @google/gemini-cli@latest"},
	{Agent: "opencode", Binary: "opencode", Args: []string{"--version"}, UpgradeCommand: "npm install -g opencode-ai@latest"},
	{Agent: "aider", Binary: "aider", Args: []string{"--version"}, UpgradeCommand: "pip install --upgrade aider-chat"},
	{Agent: "cline", Binary: "cline", Args: []string{"--version"}, UpgradeCommand: "npm install -g cline@latest"},
	{Agent: "goose", Binary: "goose", Args: []string{"--version"}, UpgradeCommand: "brew upgrade block-goose-cli"},
	{Agent: "qwen-code", Binary: "qwen", Args: []string{"--version"}, UpgradeCommand: "npm install -g @qwen-code/qwen-code@latest"},
}

var semverTokenPattern = regexp.MustCompile(`v?\d+\.\d+(?:\.\d+)?(?:-[0-9A-Za-z.-]+)?`)

// ScanAgentCLIVersions detects installed local coding agent CLIs and returns upgrade commands.
// If runner is nil, exec.CommandContext is used with a 1.5s per-binary timeout.
func ScanAgentCLIVersions(ctx context.Context, runner VersionRunner) []AgentCLIVersion {
	if runner == nil {
		runner = defaultVersionRunner
	}
	out := make([]AgentCLIVersion, 0, len(defaultAgentCLIs))
	for _, spec := range defaultAgentCLIs {
		callCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		raw, err := runner(callCtx, spec.Binary, spec.Args...)
		cancel()
		item := AgentCLIVersion{
			Agent:          spec.Agent,
			Binary:         spec.Binary,
			UpgradeCommand: spec.UpgradeCommand,
		}
		if err == nil {
			item.Installed = true
			item.Version = extractVersionToken(raw)
		}
		out = append(out, item)
	}
	return out
}

func defaultVersionRunner(ctx context.Context, binary string, args ...string) (string, error) {
	path, err := exec.LookPath(binary)
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, path, args...)
	raw, err := cmd.CombinedOutput()
	return string(raw), err
}

func extractVersionToken(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if m := semverTokenPattern.FindString(trimmed); m != "" {
		return strings.TrimPrefix(m, "v")
	}
	if idx := strings.IndexAny(trimmed, "\r\n"); idx >= 0 {
		trimmed = trimmed[:idx]
	}
	if len(trimmed) > 64 {
		trimmed = trimmed[:64]
	}
	return trimmed
}
