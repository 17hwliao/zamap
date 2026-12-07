// Package library renders shared instruction assets into the global
// instruction files of local coding agents. Every write is wrapped in a
// managed block so rollback removes only what AgentMesh added.
package library

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	KindInstruction = "instruction"

	AgentCodex      = "codex"
	AgentClaudeCode = "claude-code"
	AgentGeminiCLI  = "gemini-cli"
	AgentOpenCode   = "opencode"

	MaxContentBytes = 64 << 10
)

var (
	ErrUnknownAgent     = errors.New("library_agent_unknown")
	ErrAgentUnavailable = errors.New("library_agent_unavailable")
	ErrBlockMalformed   = errors.New("library_block_malformed")
	ErrBlockDuplicate   = errors.New("library_block_duplicate")
	ErrBlockModified    = errors.New("library_block_modified")
	ErrContentInvalid   = errors.New("library_content_invalid")
)

type Env struct {
	HomeDir       string
	XDGConfigHome string
	AppData       string
	LocalAppData  string
	ProjectDir    string
}

// ValidateProjectDir checks that dir is an existing, non-symlink/junction absolute
// directory with no traversal components.
func ValidateProjectDir(dir string) (string, error) {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" || strings.ContainsRune(trimmed, '\x00') {
		return "", ErrAgentUnavailable
	}
	if !filepath.IsAbs(trimmed) {
		return "", ErrAgentUnavailable
	}
	for _, seg := range strings.FieldsFunc(trimmed, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return "", ErrAgentUnavailable
		}
	}
	cleaned := filepath.Clean(trimmed)
	if err := ensureSafePath(cleaned); err != nil {
		return "", err
	}
	info, err := os.Lstat(cleaned)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || reparseCheck(cleaned, info) {
		return "", ErrAgentUnavailable
	}
	return cleaned, nil
}

func DefaultEnv() Env {
	home, _ := os.UserHomeDir()
	if strings.TrimSpace(home) == "" {
		home = os.Getenv("HOME")
	}
	if strings.TrimSpace(home) == "" {
		home = os.Getenv("USERPROFILE")
	}
	return Env{
		HomeDir:       home,
		XDGConfigHome: os.Getenv("XDG_CONFIG_HOME"),
		AppData:       os.Getenv("APPDATA"),
		LocalAppData:  os.Getenv("LOCALAPPDATA"),
	}
}

type Target struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Path      string `json:"path"`
	Available bool   `json:"available"`
}

type Change struct {
	AgentID   string `json:"agent_id"`
	Path      string `json:"path"`
	Before    string `json:"before"`
	After     string `json:"after"`
	Diff      string `json:"diff"`
	Changed   bool   `json:"changed"`
	Created   bool   `json:"created"`
	BlockHash string `json:"block_hash"`
}

type Result struct {
	Change
	BackupID string `json:"backup_id,omitempty"`
}

type RollbackResult struct {
	AgentID  string `json:"agent_id"`
	Path     string `json:"path"`
	Changed  bool   `json:"changed"`
	Removed  bool   `json:"removed"`
	BackupID string `json:"backup_id,omitempty"`
}

func Targets(env Env) []Target {
	if strings.TrimSpace(env.ProjectDir) != "" {
		proj, err := ValidateProjectDir(env.ProjectDir)
		if err != nil {
			return []Target{
				{ID: AgentCodex, Label: "Codex", Available: false},
				{ID: AgentClaudeCode, Label: "Claude Code", Available: false},
				{ID: AgentGeminiCLI, Label: "Gemini CLI", Available: false},
				{ID: AgentOpenCode, Label: "OpenCode", Available: false},
			}
		}
		return []Target{
			{ID: AgentCodex, Label: "Codex", Path: filepath.Join(proj, "AGENTS.md"), Available: true},
			{ID: AgentClaudeCode, Label: "Claude Code", Path: filepath.Join(proj, "CLAUDE.md"), Available: true},
			{ID: AgentGeminiCLI, Label: "Gemini CLI", Path: filepath.Join(proj, "GEMINI.md"), Available: true},
			{ID: AgentOpenCode, Label: "OpenCode", Path: filepath.Join(proj, "AGENTS.md"), Available: true},
		}
	}
	definitions := []struct {
		id, label string
		paths     []string
	}{
		{AgentCodex, "Codex", []string{filepath.Join(env.HomeDir, ".codex", "AGENTS.md")}},
		{AgentClaudeCode, "Claude Code", []string{filepath.Join(env.HomeDir, ".claude", "CLAUDE.md")}},
		{AgentGeminiCLI, "Gemini CLI", []string{filepath.Join(env.HomeDir, ".gemini", "GEMINI.md")}},
		{AgentOpenCode, "OpenCode", openCodePaths(env)},
	}
	out := make([]Target, 0, len(definitions))
	for _, definition := range definitions {
		path := choosePath(definition.paths)
		out = append(out, Target{
			ID:        definition.id,
			Label:     definition.label,
			Path:      path,
			Available: path != "" && parentExists(path),
		})
	}
	return out
}

func openCodePaths(env Env) []string {
	var out []string
	if env.XDGConfigHome != "" {
		out = append(out, filepath.Join(env.XDGConfigHome, "opencode", "AGENTS.md"))
	}
	if env.HomeDir != "" {
		out = append(out, filepath.Join(env.HomeDir, ".config", "opencode", "AGENTS.md"))
	}
	for _, root := range []string{env.AppData, env.LocalAppData} {
		if root != "" {
			out = append(out, filepath.Join(root, "opencode", "AGENTS.md"))
		}
	}
	return out
}

func choosePath(paths []string) string {
	for _, path := range paths {
		if parentExists(path) {
			return path
		}
	}
	if len(paths) > 0 {
		return paths[0]
	}
	return ""
}

func parentExists(path string) bool {
	info, err := os.Stat(filepath.Dir(path))
	return err == nil && info.IsDir()
}

func targetFor(env Env, agentID string) (Target, error) {
	for _, target := range Targets(env) {
		if target.ID == agentID {
			return target, nil
		}
	}
	return Target{}, ErrUnknownAgent
}

func beginMarker(id string) string { return "<!-- agentmesh:begin " + id + " -->" }
func endMarker(id string) string   { return "<!-- agentmesh:end " + id + " -->" }

func renderBlock(id, content string) string {
	return beginMarker(id) + "\n" + normalizeContent(content) + "\n" + endMarker(id) + "\n"
}

func normalizeContent(content string) string {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	content = strings.ReplaceAll(content, "\r", "\n")
	return strings.TrimRight(content, "\n")
}

func BlockHash(content string) string {
	sum := sha256.Sum256([]byte(normalizeContent(content)))
	return hex.EncodeToString(sum[:])
}

type block struct {
	start, end int
	body       string
}

func findBlock(text, id string) (block, bool, error) {
	begin := beginMarker(id)
	end := endMarker(id)
	first := strings.Index(text, begin)
	if first < 0 {
		if strings.Contains(text, end) {
			return block{}, false, ErrBlockMalformed
		}
		return block{}, false, nil
	}
	if strings.Index(text[first+len(begin):], begin) >= 0 {
		return block{}, false, ErrBlockDuplicate
	}
	endAt := strings.Index(text[first:], end)
	if endAt < 0 {
		return block{}, false, ErrBlockMalformed
	}
	endAt += first
	bodyStart := first + len(begin)
	return block{
		start: first,
		end:   endAt + len(end),
		body:  blockBody(text[bodyStart:endAt]),
	}, true, nil
}

func blockBody(raw string) string {
	if strings.HasPrefix(raw, "\r\n") {
		raw = raw[2:]
	} else if strings.HasPrefix(raw, "\n") || strings.HasPrefix(raw, "\r") {
		raw = raw[1:]
	}
	if strings.HasSuffix(raw, "\r\n") {
		raw = raw[:len(raw)-2]
	} else if strings.HasSuffix(raw, "\n") || strings.HasSuffix(raw, "\r") {
		raw = raw[:len(raw)-1]
	}
	return raw
}

func Preview(env Env, agentID, assetID, content string) (Change, error) {
	if err := validateContent(content); err != nil {
		return Change{}, err
	}
	target, err := targetFor(env, agentID)
	if err != nil {
		return Change{}, err
	}
	if !target.Available {
		return Change{}, ErrAgentUnavailable
	}
	before, existed, err := readTarget(target.Path)
	if err != nil {
		return Change{}, err
	}
	after, err := applyBlock(before, assetID, content)
	if err != nil {
		return Change{}, err
	}
	return Change{
		AgentID:   agentID,
		Path:      target.Path,
		Before:    before,
		After:     after,
		Diff:      lineDiff(target.Path, before, after),
		Changed:   before != after,
		Created:   !existed,
		BlockHash: BlockHash(content),
	}, nil
}

func Apply(env Env, dataDir, agentID, assetID, content string) (Result, error) {
	change, err := Preview(env, agentID, assetID, content)
	if err != nil {
		return Result{}, err
	}
	if !change.Changed {
		return Result{Change: change}, nil
	}
	target, err := targetFor(env, agentID)
	if err != nil {
		return Result{}, err
	}
	if err := ensureSafePath(target.Path); err != nil {
		return Result{}, err
	}
	backupID, err := writeBackup(dataDir, agentID, assetID, target.Path, change.Before)
	if err != nil {
		return Result{}, err
	}
	if err := writeAtomic(target.Path, []byte(change.After)); err != nil {
		return Result{}, err
	}
	return Result{Change: change, BackupID: backupID}, nil
}

func Rollback(env Env, dataDir, agentID, assetID, expectedHash string, force bool) (RollbackResult, error) {
	target, err := targetFor(env, agentID)
	if err != nil {
		return RollbackResult{}, err
	}
	if !target.Available {
		return RollbackResult{}, ErrAgentUnavailable
	}
	before, existed, err := readTarget(target.Path)
	if err != nil {
		return RollbackResult{}, err
	}
	if !existed {
		return RollbackResult{AgentID: agentID, Path: target.Path}, nil
	}
	found, ok, err := findBlock(before, assetID)
	if err != nil {
		return RollbackResult{}, err
	}
	if !ok {
		return RollbackResult{AgentID: agentID, Path: target.Path}, nil
	}
	if expectedHash != "" && BlockHash(found.body) != expectedHash && !force {
		return RollbackResult{}, ErrBlockModified
	}
	after := removeBlock(before, found)
	backupID, err := writeBackup(dataDir, agentID, assetID, target.Path, before)
	if err != nil {
		return RollbackResult{}, err
	}
	removed := false
	if strings.TrimSpace(after) == "" {
		if err := os.Remove(target.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return RollbackResult{}, err
		}
		removed = true
	} else if err := writeAtomic(target.Path, []byte(after)); err != nil {
		return RollbackResult{}, err
	}
	return RollbackResult{
		AgentID: agentID, Path: target.Path, Changed: true, Removed: removed, BackupID: backupID,
	}, nil
}

func applyBlock(before, assetID, content string) (string, error) {
	existing, ok, err := findBlock(before, assetID)
	if err != nil {
		return "", err
	}
	rendered := renderBlock(assetID, content)
	if ok {
		return before[:existing.start] + rendered + strings.TrimPrefix(before[existing.end:], "\n"), nil
	}
	if before == "" {
		return rendered, nil
	}
	return before + "\n" + rendered, nil
}

func removeBlock(text string, found block) string {
	start, end := found.start, found.end
	if start >= 2 && text[start-2:start] == "\r\n" {
		start -= 2
	} else if start > 0 && (text[start-1] == '\n' || text[start-1] == '\r') {
		start--
	}
	if end+1 < len(text) && text[end:end+2] == "\r\n" {
		end += 2
	} else if end < len(text) && (text[end] == '\n' || text[end] == '\r') {
		end++
	}
	return text[:start] + text[end:]
}

func validateContent(content string) error {
	if strings.TrimSpace(content) == "" {
		return ErrContentInvalid
	}
	if len(content) > MaxContentBytes {
		return ErrContentInvalid
	}
	if strings.Contains(content, "agentmesh:begin") || strings.Contains(content, "agentmesh:end") {
		return ErrContentInvalid
	}
	return nil
}

// ValidateInstructionContent is the exported guard used by the catalog layer
// before an asset is stored.
func ValidateInstructionContent(content string) error {
	return validateContent(content)
}

func readTarget(path string) (string, bool, error) {
	if err := ensureSafePath(path); err != nil {
		return "", false, err
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if info.Mode()&os.ModeSymlink != 0 || reparseCheck(path, info) {
		return "", false, ErrAgentUnavailable
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", false, err
	}
	return string(raw), true, nil
}

func writeAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".agentmesh-*.tmp")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	if _, err := temp.Write(data); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(tempName, path)
}

func writeBackup(dataDir, agentID, assetID, path, content string) (string, error) {
	if strings.TrimSpace(dataDir) == "" {
		return "", nil
	}
	dir := filepath.Join(dataDir, "library-backups", agentID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	stamp := time.Now().UTC().Format("20060102T150405.000000000Z")
	id := stamp + "-" + assetID
	meta := fmt.Sprintf("path=%s\nasset=%s\nat=%s\n", path, assetID, stamp)
	if err := os.WriteFile(filepath.Join(dir, id+".json"), []byte(meta), 0o600); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, id+".orig"), []byte(content), 0o600); err != nil {
		return "", err
	}
	return id, nil
}

func lineDiff(path, before, after string) string {
	if before == after {
		return ""
	}
	oldLines := splitLines(before)
	newLines := splitLines(after)
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(oldLines)-prefix && suffix < len(newLines)-prefix &&
		oldLines[len(oldLines)-1-suffix] == newLines[len(newLines)-1-suffix] {
		suffix++
	}
	var builder strings.Builder
	builder.WriteString("--- " + path + "\n+++ " + path + "\n")
	builder.WriteString(fmt.Sprintf("@@ line %d @@\n", prefix+1))
	for _, line := range oldLines[prefix : len(oldLines)-suffix] {
		builder.WriteString("-" + line + "\n")
	}
	for _, line := range newLines[prefix : len(newLines)-suffix] {
		builder.WriteString("+" + line + "\n")
	}
	return builder.String()
}

func splitLines(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.TrimSuffix(text, "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}
