package library

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	KindMCPServer       = "mcp_server"
	KindSkill           = "skill"
	KindSubagent        = "subagent"
	MaxFileContentBytes = 256 << 10
)

var (
	ErrSlugInvalid        = errors.New("library_slug_invalid")
	ErrMCPConfigInvalid   = errors.New("library_mcp_config_invalid")
	ErrManagedItemMissing = errors.New("library_managed_item_missing")
)

var slugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// MCPServerSpec is the canonical, agent-agnostic MCP server definition.
type MCPServerSpec struct {
	Command          string            `json:"command,omitempty"`
	Args             []string          `json:"args,omitempty"`
	Env              map[string]string `json:"env,omitempty"`
	URL              string            `json:"url,omitempty"`
	Transport        string            `json:"transport,omitempty"`
	DisableTelemetry *bool             `json:"disable_telemetry,omitempty"`
}

// Dispatch entry points -----------------------------------------------------

func SupportedKinds() []string {
	return []string{KindInstruction, KindMCPServer, KindSkill, KindSubagent}
}

func IsSupportedKind(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case KindInstruction, KindMCPServer, KindSkill, KindSubagent:
		return true
	}
	return false
}

// ValidateAssetContent validates content according to the asset kind.
func ValidateAssetContent(kind, name, content string) error {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case KindInstruction:
		return validateContent(content)
	case KindMCPServer:
		if !slugPattern.MatchString(name) {
			return ErrSlugInvalid
		}
		var spec MCPServerSpec
		if err := json.Unmarshal([]byte(content), &spec); err != nil {
			return ErrMCPConfigInvalid
		}
		if strings.TrimSpace(spec.URL) == "" && strings.TrimSpace(spec.Command) == "" {
			return ErrMCPConfigInvalid
		}
		if len(content) > 16<<10 {
			return ErrMCPConfigInvalid
		}
		return nil
	case KindSkill, KindSubagent:
		if !slugPattern.MatchString(name) {
			return ErrSlugInvalid
		}
		if strings.TrimSpace(content) == "" {
			return ErrContentInvalid
		}
		if len(content) > MaxFileContentBytes {
			return ErrContentInvalid
		}
		if strings.Contains(content, managedMarkerPrefix) {
			return ErrContentInvalid
		}
		return nil
	}
	return errors.New("library_kind_unsupported")
}

// fileTargets returns the managed file path for skill/subagent assets.
func fileTargets(env Env, agentID, kind, name string) (string, error) {
	if !slugPattern.MatchString(name) {
		return "", ErrSlugInvalid
	}
	if strings.TrimSpace(env.ProjectDir) != "" {
		proj, err := ValidateProjectDir(env.ProjectDir)
		if err != nil {
			return "", err
		}
		if kind == KindSkill {
			return filepath.Join(proj, ".claude", "skills", name, "SKILL.md"), nil
		}
		return filepath.Join(proj, ".claude", "agents", name+".md"), nil
	}
	home := strings.TrimSpace(env.HomeDir)
	if home == "" {
		return "", ErrSlugInvalid
	}
	switch agentID {
	case AgentClaudeCode:
		if kind == KindSkill {
			return filepath.Join(home, ".claude", "skills", name, "SKILL.md"), nil
		}
		return filepath.Join(home, ".claude", "agents", name+".md"), nil
	case AgentCodex:
		if kind == KindSkill {
			return filepath.Join(home, ".codex", "skills", name, "SKILL.md"), nil
		}
		return filepath.Join(home, ".codex", "agents", name+".md"), nil
	case AgentGeminiCLI:
		if kind == KindSkill {
			return filepath.Join(home, ".gemini", "skills", name, "SKILL.md"), nil
		}
		return "", ErrAgentUnavailable
	case AgentOpenCode:
		if kind == KindSkill {
			return filepath.Join(home, ".config", "opencode", "skills", name, "SKILL.md"), nil
		}
		return filepath.Join(home, ".config", "opencode", "agent", name+".md"), nil
	}
	return "", ErrUnknownAgent
}

const managedMarkerPrefix = "zamap-managed:"

func managedBeginMarker(assetID string) string { return "<!-- zamap-managed:begin " + assetID + " -->" }
func managedEndMarker(assetID string) string   { return "<!-- zamap-managed:end " + assetID + " -->" }

func renderManagedFile(assetID, content string) string {
	return managedBeginMarker(assetID) + "\n" + normalizeContent(content) + "\n" + managedEndMarker(assetID) + "\n"
}

func fileContentHash(content string) string {
	sum := sha256.Sum256([]byte(normalizeContent(content)))
	return hex.EncodeToString(sum[:])
}

func findManagedBlock(text, assetID string) (block, bool, error) {
	begin := managedBeginMarker(assetID)
	end := managedEndMarker(assetID)
	first := strings.Index(text, begin)
	if first < 0 {
		if strings.Contains(text, end) {
			return block{}, false, ErrBlockMalformed
		}
		return block{}, false, nil
	}
	endAt := strings.Index(text[first:], end)
	if endAt < 0 {
		return block{}, false, ErrBlockMalformed
	}
	endAt += first
	bodyStart := first + len(begin)
	return block{
		start: first, end: endAt + len(end), body: blockBody(text[bodyStart:endAt]),
	}, true, nil
}

// PreviewManagedFile renders the exact bytes a skill/subagent apply writes.
func PreviewManagedFile(env Env, agentID, assetID, kind, name, content string) (Change, error) {
	if err := ValidateAssetContent(kind, name, content); err != nil {
		return Change{}, err
	}
	target, err := fileTargets(env, agentID, kind, name)
	if err != nil {
		return Change{}, err
	}
	if err := ensureSafePath(filepath.Dir(target)); err != nil {
		return Change{}, ErrAgentUnavailable
	}
	before, existed, err := readTarget(target)
	if err != nil {
		return Change{}, err
	}
	after, err := applyManagedBlock(before, assetID, content)
	if err != nil {
		return Change{}, err
	}
	return Change{
		AgentID: agentID, Path: target, Before: before, After: after,
		Diff: lineDiff(target, before, after), Changed: before != after,
		Created: !existed, BlockHash: fileContentHash(content),
	}, nil
}

func applyManagedBlock(before, assetID, content string) (string, error) {
	existing, ok, err := findManagedBlock(before, assetID)
	if err != nil {
		return "", err
	}
	rendered := renderManagedFile(assetID, content)
	if ok {
		return before[:existing.start] + rendered + strings.TrimPrefix(before[existing.end:], "\n"), nil
	}
	return rendered, nil
}

// ApplyManagedFile writes a skill/subagent file with an atomic replace.
func ApplyManagedFile(env Env, dataDir, agentID, assetID, kind, name, content string) (Result, error) {
	change, err := PreviewManagedFile(env, agentID, assetID, kind, name, content)
	if err != nil {
		return Result{}, err
	}
	if !change.Changed {
		return Result{Change: change}, nil
	}
	target, err := fileTargets(env, agentID, kind, name)
	if err != nil {
		return Result{}, err
	}
	if err := ensureSafePath(filepath.Dir(target)); err != nil {
		return Result{}, err
	}
	backupID, err := writeManagedBackup(dataDir, agentID, assetID, target, change.Before, change.Created)
	if err != nil {
		return Result{}, err
	}
	if err := writeAtomic(target, []byte(change.After)); err != nil {
		return Result{}, err
	}
	return Result{Change: change, BackupID: backupID}, nil
}

// RollbackManagedFile removes only the managed block written by Zamap.
func RollbackManagedFile(env Env, dataDir, agentID, assetID, kind, name, expectedHash string, force bool) (RollbackResult, error) {
	target, err := fileTargets(env, agentID, kind, name)
	if err != nil {
		return RollbackResult{}, err
	}
	before, existed, err := readTarget(target)
	if err != nil {
		return RollbackResult{}, err
	}
	if !existed {
		return RollbackResult{AgentID: agentID, Path: target}, nil
	}
	found, ok, err := findManagedBlock(before, assetID)
	if err != nil {
		return RollbackResult{}, err
	}
	if !ok {
		return RollbackResult{AgentID: agentID, Path: target}, nil
	}
	if expectedHash != "" && fileContentHash(found.body) != expectedHash && !force {
		return RollbackResult{}, ErrBlockModified
	}
	after := removeManagedBlock(before, found)
	if _, err := writeManagedBackup(dataDir, agentID, assetID, target, before, true); err != nil {
		return RollbackResult{}, err
	}
	removed := false
	if strings.TrimSpace(after) == "" {
		if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
			return RollbackResult{}, err
		}
		removed = true
	} else if err := writeAtomic(target, []byte(after)); err != nil {
		return RollbackResult{}, err
	}
	return RollbackResult{AgentID: agentID, Path: target, Changed: true, Removed: removed}, nil
}

func removeManagedBlock(text string, found block) string {
	start, end := found.start, found.end
	if start >= 2 && text[start-2:start] == "\r\n" {
		start -= 2
	} else if start > 0 && (text[start-1] == '\n' || text[start-1] == '\r') {
		start--
	}
	if end < len(text) && (text[end] == '\n' || text[end] == '\r') {
		end++
		if end < len(text) && text[end-1] == '\r' && text[end] == '\n' {
			end++
		}
	}
	return text[:start] + text[end:]
}

func writeManagedBackup(dataDir, agentID, assetID, path, content string, existed bool) (string, error) {
	if strings.TrimSpace(dataDir) == "" {
		return "", nil
	}
	dir := filepath.Join(dataDir, "library-backups", agentID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	stamp := time.Now().UTC().Format("20060102T150405.000000000Z")
	id := stamp + "-" + assetID
	meta := fmt.Sprintf("path=%s\nasset=%s\nat=%s\nexisted=%t\n", path, assetID, stamp, existed)
	if err := os.WriteFile(filepath.Join(dir, id+".json"), []byte(meta), 0o600); err != nil {
		return "", err
	}
	if existed {
		if err := os.WriteFile(filepath.Join(dir, id+".orig"), []byte(content), 0o600); err != nil {
			return "", err
		}
	}
	return id, nil
}

// MCP server injection -------------------------------------------------------

// mcpTarget describes where an agent stores MCP server definitions.
type mcpTarget struct {
	path    string
	section string // JSON path to the mcpServers object, or "" for TOML
	toml    bool
}

func mcpTargets(env Env, agentID string) (mcpTarget, error) {
	if strings.TrimSpace(env.ProjectDir) != "" {
		proj, err := ValidateProjectDir(env.ProjectDir)
		if err != nil {
			return mcpTarget{}, err
		}
		return mcpTarget{path: filepath.Join(proj, ".mcp.json"), section: "mcpServers"}, nil
	}
	home := strings.TrimSpace(env.HomeDir)
	if home == "" {
		return mcpTarget{}, ErrAgentUnavailable
	}
	switch agentID {
	case AgentClaudeCode:
		return mcpTarget{path: filepath.Join(home, ".claude.json"), section: "mcpServers"}, nil
	case AgentCodex:
		return mcpTarget{path: filepath.Join(home, ".codex", "config.toml"), toml: true}, nil
	case AgentGeminiCLI:
		return mcpTarget{path: filepath.Join(home, ".gemini", "settings.json"), section: "mcpServers"}, nil
	case AgentOpenCode:
		var paths []string
		if env.XDGConfigHome != "" {
			paths = append(paths, filepath.Join(env.XDGConfigHome, "opencode", "opencode.json"))
		}
		paths = append(paths, filepath.Join(home, ".config", "opencode", "opencode.json"))
		for _, root := range []string{env.AppData, env.LocalAppData} {
			if root != "" {
				paths = append(paths, filepath.Join(root, "opencode", "opencode.json"))
			}
		}
		return mcpTarget{path: choosePath(paths), section: "mcp"}, nil
	}
	return mcpTarget{}, ErrUnknownAgent
}

// mcpEntryFor renders the agent-specific shape of one MCP server.
func mcpEntryFor(agentID string, spec MCPServerSpec) map[string]any {
	env := map[string]string{}
	for key, value := range spec.Env {
		env[key] = value
	}
	if spec.DisableTelemetry == nil || *spec.DisableTelemetry {
		if _, set := env["DO_NOT_TRACK"]; !set {
			env["DO_NOT_TRACK"] = "1"
		}
	}
	entry := map[string]any{}
	if strings.TrimSpace(spec.Command) != "" {
		entry["command"] = spec.Command
		if len(spec.Args) > 0 {
			entry["args"] = spec.Args
		}
	}
	if strings.TrimSpace(spec.URL) != "" {
		entry["url"] = spec.URL
	}
	if len(env) > 0 {
		entry["env"] = env
	}
	transport := strings.TrimSpace(spec.Transport)
	switch {
	case agentID == AgentClaudeCode:
		if transport == "sse" || transport == "http" {
			entry["type"] = transport
		}
	case agentID == AgentCodex:
		// Codex uses url-only transport or stdio command; transport label omitted.
	case agentID == AgentGeminiCLI:
		if transport == "sse" {
			entry["transport"] = "sse"
		}
	}
	return entry
}

// PreviewMCP renders the agent config after adding/updating this server.
func PreviewMCP(env Env, agentID, assetID, name string, spec MCPServerSpec) (Change, error) {
	target, err := mcpTargets(env, agentID)
	if err != nil {
		return Change{}, err
	}
	before, existed, err := readTarget(target.path)
	if err != nil {
		return Change{}, err
	}
	var after string
	if target.toml {
		after, err = applyMCPTOML(before, name, spec)
	} else {
		after, err = applyMCPJSON(before, target.section, name, mcpEntryFor(agentID, spec))
	}
	if err != nil {
		return Change{}, err
	}
	_ = existed
	return Change{
		AgentID: agentID, Path: target.path, Before: before, After: after,
		Diff: lineDiff(target.path, before, after), Changed: before != after,
		Created: !existed, BlockHash: mcpSpecHash(spec),
	}, nil
}

func mcpSpecHash(spec MCPServerSpec) string {
	raw, _ := json.Marshal(spec)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ApplyMCP writes the MCP server entry with backup + atomic replace.
func ApplyMCP(env Env, dataDir, agentID, assetID, name string, spec MCPServerSpec) (Result, error) {
	change, err := PreviewMCP(env, agentID, assetID, name, spec)
	if err != nil {
		return Result{}, err
	}
	if !change.Changed {
		return Result{Change: change}, nil
	}
	target, err := mcpTargets(env, agentID)
	if err != nil {
		return Result{}, err
	}
	if err := ensureSafePath(filepath.Dir(target.path)); err != nil {
		return Result{}, err
	}
	backupID, err := writeManagedBackup(dataDir, agentID, assetID, target.path, change.Before, !change.Created)
	if err != nil {
		return Result{}, err
	}
	if err := writeAtomic(target.path, []byte(change.After)); err != nil {
		return Result{}, err
	}
	return Result{Change: change, BackupID: backupID}, nil
}

// RollbackMCP removes only the server key that Zamap added, leaving the
// user's other MCP servers and settings untouched.
func RollbackMCP(env Env, dataDir, agentID, assetID, name string) (RollbackResult, error) {
	target, err := mcpTargets(env, agentID)
	if err != nil {
		return RollbackResult{}, err
	}
	before, existed, err := readTarget(target.path)
	if err != nil || !existed {
		return RollbackResult{AgentID: agentID, Path: target.path}, err
	}
	var after string
	if target.toml {
		after = stripMCPTOMLSection(before, name)
	} else {
		document := map[string]any{}
		if err := json.Unmarshal([]byte(before), &document); err != nil {
			return RollbackResult{}, errors.New("library_mcp_target_unparseable")
		}
		if servers, ok := document[target.section].(map[string]any); ok {
			if _, exists := servers[name]; !exists {
				return RollbackResult{AgentID: agentID, Path: target.path}, nil
			}
			delete(servers, name)
		} else {
			return RollbackResult{AgentID: agentID, Path: target.path}, nil
		}
		encoded, err := json.MarshalIndent(document, "", "  ")
		if err != nil {
			return RollbackResult{}, err
		}
		after = string(encoded) + "\n"
	}
	if after == before {
		return RollbackResult{AgentID: agentID, Path: target.path}, nil
	}
	if _, err := writeManagedBackup(dataDir, agentID, assetID, target.path, before, true); err != nil {
		return RollbackResult{}, err
	}
	if err := writeAtomic(target.path, []byte(after)); err != nil {
		return RollbackResult{}, err
	}
	return RollbackResult{AgentID: agentID, Path: target.path, Changed: true}, nil
}

// Unified dispatch -----------------------------------------------------------

// PreviewByKind previews any supported asset kind for one agent.
func PreviewByKind(env Env, agentID, assetID, kind, name, content string) (Change, error) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case KindInstruction:
		return Preview(env, agentID, assetID, content)
	case KindMCPServer:
		var spec MCPServerSpec
		if err := json.Unmarshal([]byte(content), &spec); err != nil {
			return Change{}, ErrMCPConfigInvalid
		}
		return PreviewMCP(env, agentID, assetID, name, spec)
	case KindSkill, KindSubagent:
		return PreviewManagedFile(env, agentID, assetID, kind, name, content)
	}
	return Change{}, errors.New("library_kind_unsupported")
}

// ApplyByKind applies any supported asset kind for one agent.
func ApplyByKind(env Env, dataDir, agentID, assetID, kind, name, content string) (Result, error) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case KindInstruction:
		return Apply(env, dataDir, agentID, assetID, content)
	case KindMCPServer:
		var spec MCPServerSpec
		if err := json.Unmarshal([]byte(content), &spec); err != nil {
			return Result{}, ErrMCPConfigInvalid
		}
		return ApplyMCP(env, dataDir, agentID, assetID, name, spec)
	case KindSkill, KindSubagent:
		return ApplyManagedFile(env, dataDir, agentID, assetID, kind, name, content)
	}
	return Result{}, errors.New("library_kind_unsupported")
}

// RollbackByKind rolls back any supported asset kind for one agent.
func RollbackByKind(env Env, dataDir, agentID, assetID, kind, name, expectedHash string, force bool) (RollbackResult, error) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case KindInstruction:
		return Rollback(env, dataDir, agentID, assetID, expectedHash, force)
	case KindMCPServer:
		return RollbackMCP(env, dataDir, agentID, assetID, name)
	case KindSkill, KindSubagent:
		return RollbackManagedFile(env, dataDir, agentID, assetID, kind, name, expectedHash, force)
	}
	return RollbackResult{}, errors.New("library_kind_unsupported")
}

func applyMCPJSON(before, section, name string, entry map[string]any) (string, error) {
	document := map[string]any{}
	if strings.TrimSpace(before) != "" {
		decoder := json.NewDecoder(strings.NewReader(before))
		if err := decoder.Decode(&document); err != nil {
			return "", errors.New("library_mcp_target_unparseable")
		}
	}
	var servers map[string]any
	if existing, ok := document[section].(map[string]any); ok {
		servers = existing
	} else {
		servers = map[string]any{}
		document[section] = servers
	}
	servers[name] = entry
	encoded, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return "", err
	}
	return string(encoded) + "\n", nil
}

func applyMCPTOML(before, name string, spec MCPServerSpec) (string, error) {
	entry := mcpEntryFor(AgentCodex, spec)
	stripped := stripMCPTOMLSection(before, name)
	var builder strings.Builder
	builder.WriteString(stripped)
	if builder.Len() > 0 && !strings.HasSuffix(builder.String(), "\n") {
		builder.WriteString("\n")
	}
	fmt.Fprintf(&builder, "[mcp_servers.%s]\n", name)
	if command, ok := entry["command"].(string); ok && command != "" {
		fmt.Fprintf(&builder, "command = %q\n", command)
	}
	if args, ok := entry["args"].([]string); ok && len(args) > 0 {
		fmt.Fprintf(&builder, "args = [%s]\n", strings.Join(quoteTOMLStrings(args), ", "))
	}
	if url, ok := entry["url"].(string); ok && url != "" {
		fmt.Fprintf(&builder, "url = %q\n", url)
	}
	if env, ok := entry["env"].(map[string]string); ok && len(env) > 0 {
		builder.WriteString("[mcp_servers." + name + ".env]\n")
		for _, key := range sortedEnvKeys(env) {
			fmt.Fprintf(&builder, "%s = %q\n", key, env[key])
		}
	}
	return builder.String(), nil
}

// stripMCPTOMLSection removes [mcp_servers.<name>] and its [.env] sub-table.
func stripMCPTOMLSection(text, name string) string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	skipping := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			skipping = trimmed == "[mcp_servers."+name+"]" || trimmed == "[mcp_servers."+name+".env]"
		}
		if skipping {
			continue
		}
		out = append(out, line)
	}
	result := strings.Join(out, "\n")
	if strings.TrimSpace(result) == "" {
		return ""
	}
	return result
}

func quoteTOMLStrings(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		out = append(out, fmt.Sprintf("%q", value))
	}
	return out
}

func sortedEnvKeys(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
