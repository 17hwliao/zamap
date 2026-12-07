// Package agentconfig adapts the configuration files of locally installed AI
// agents so they can point at an AgentMesh gateway.
//
// Every write is preceded by an on-disk backup, uses an atomic replace, and is
// verified by reading the file back. Adapters only touch the keys they own;
// unrelated comments, ordering and formatting are left in place.
package agentconfig

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"agentmesh/internal/codexcatalog"
)

const maxConfigBytes = 2 << 20

var (
	ErrUnsupported  = errors.New("agentconfig_unsupported")
	ErrUnsafePath   = errors.New("agentconfig_unsafe_path")
	ErrJSONComments = errors.New("agentconfig_json_comments_unsupported")
	ErrInvalidInput = errors.New("agentconfig_invalid_input")
)

// Env carries the directories used to locate agent configuration files.
type Env struct {
	Home         string
	AppData      string
	LocalAppData string
	CodexHome    string
}

func DefaultEnv() Env {
	home, _ := os.UserHomeDir()
	return Env{
		Home:         home,
		AppData:      os.Getenv("APPDATA"),
		LocalAppData: os.Getenv("LOCALAPPDATA"),
		CodexHome:    os.Getenv("CODEX_HOME"),
	}
}

func (e Env) withDefaults() Env {
	if e.Home == "" && e.CodexHome == "" {
		e.Home, _ = os.UserHomeDir()
	}
	return e
}

// Current is the subset of an agent configuration we are willing to surface.
// Credentials are never read into this structure.
type Current struct {
	Model           string `json:"model,omitempty"`
	BaseURL         string `json:"base_url,omitempty"`
	Provider        string `json:"provider,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
}

// State describes one supported agent and its current configuration.
type State struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Protocol   string   `json:"protocol"`
	Support    string   `json:"support"`
	ConfigPath string   `json:"config_path,omitempty"`
	Exists     bool     `json:"exists"`
	Current    Current  `json:"current"`
	Notes      []string `json:"notes,omitempty"`
	Error      string   `json:"error,omitempty"`
}

// Target is the gateway endpoint to write into an agent configuration.
// BaseURL is the listener root, without a trailing /v1.
type Target struct {
	Model           string `json:"model"`
	BaseURL         string `json:"base_url"`
	APIKey          string `json:"api_key,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	CatalogJSON     []byte `json:"-"`

	configPath string
}

type Change struct {
	AgentID  string   `json:"agent_id"`
	Path     string   `json:"path"`
	Before   string   `json:"before"`
	After    string   `json:"after"`
	Diff     string   `json:"diff"`
	Changed  bool     `json:"changed"`
	Warnings []string `json:"warnings,omitempty"`
}

type ApplyResult struct {
	AgentID  string   `json:"agent_id"`
	Path     string   `json:"path"`
	BackupID string   `json:"backup_id"`
	Changed  bool     `json:"changed"`
	Verified bool     `json:"verified"`
	Warnings []string `json:"warnings,omitempty"`
}

type Backup struct {
	ID        string    `json:"id"`
	AgentID   string    `json:"agent_id"`
	Path      string    `json:"path"`
	Existed   bool      `json:"existed"`
	CreatedAt time.Time `json:"created_at"`
}

type adapter struct {
	id       string
	name     string
	protocol string
	support  string
	notes    []string
	paths    func(Env) []string
	read     func([]byte) (Current, error)
	edit     func([]byte, Target) ([]byte, []string, error)
	verify   func(Current, Target) bool
}

// List returns the state of every supported agent. Missing agents are still
// listed so the UI can offer to create a configuration.
func List(env Env) []State {
	env = env.withDefaults()
	all := allAdapters()
	out := make([]State, 0, len(all))
	for _, ad := range all {
		state := State{
			ID: ad.id, Name: ad.name, Protocol: ad.protocol, Support: ad.support,
			Notes: append([]string(nil), ad.notes...),
		}
		path := choosePath(env, ad)
		state.ConfigPath = path
		if path == "" {
			out = append(out, state)
			continue
		}
		raw, err := readConfig(path)
		if errors.Is(err, os.ErrNotExist) {
			out = append(out, state)
			continue
		}
		if err != nil {
			state.Error = stableError(err, "read_failed")
			out = append(out, state)
			continue
		}
		state.Exists = true
		if ad.read != nil {
			current, err := ad.read(raw)
			if err != nil {
				state.Error = stableError(err, "invalid_config")
			} else {
				state.Current = current
			}
		}
		out = append(out, state)
	}
	return append(out, cachedWSLStates()...)
}

// Preview renders the exact bytes that Apply would write.
func Preview(env Env, id string, target Target) (Change, error) {
	ad, err := findAdapter(id)
	if err != nil {
		return Change{}, err
	}
	env = env.withDefaults()
	if err := validateTarget(&target); err != nil {
		return Change{}, err
	}
	path := choosePath(env, ad)
	if path == "" {
		return Change{}, fmt.Errorf("%w: %s", ErrUnsupported, id)
	}
	if err := rejectUnsafePath(path); err != nil {
		return Change{}, err
	}
	target.configPath = path
	before, err := readConfig(path)
	if errors.Is(err, os.ErrNotExist) {
		before = nil
	} else if err != nil {
		return Change{}, err
	}
	after, warnings, err := ad.edit(before, target)
	if err != nil {
		return Change{}, err
	}
	changed := string(before) != string(after)
	if id == "codex" || strings.HasSuffix(id, ":codex") {
		compPath, compAfter, cErr := prepareCodexCatalogFile(path, target)
		if cErr != nil {
			return Change{}, cErr
		}
		compBefore, rErr := readConfig(compPath)
		if errors.Is(rErr, os.ErrNotExist) {
			compBefore = nil
		} else if rErr != nil {
			return Change{}, rErr
		}
		if string(compBefore) != string(compAfter) {
			changed = true
		}
	}
	return Change{
		AgentID: id, Path: path,
		Before:  redactSecrets(redact(string(before), target.APIKey)),
		After:   redactSecrets(redact(string(after), target.APIKey)),
		Diff:    redactSecrets(redact(unifiedDiff(string(before), string(after), path), target.APIKey)),
		Changed: changed, Warnings: warnings,
	}, nil
}

// Apply backs up the current file, atomically writes the new bytes and verifies
// the result by parsing the file again.
func Apply(env Env, dataDir, id string, target Target) (ApplyResult, error) {
	ad, err := findAdapter(id)
	if err != nil {
		return ApplyResult{}, err
	}
	env = env.withDefaults()
	if err := validateTarget(&target); err != nil {
		return ApplyResult{}, err
	}
	if strings.TrimSpace(dataDir) == "" {
		return ApplyResult{}, fmt.Errorf("%w: data directory is required", ErrInvalidInput)
	}
	path := choosePath(env, ad)
	if path == "" {
		return ApplyResult{}, fmt.Errorf("%w: %s", ErrUnsupported, id)
	}
	if err := rejectUnsafePath(path); err != nil {
		return ApplyResult{}, err
	}
	target.configPath = path
	before, err := readConfig(path)
	existed := true
	if errors.Is(err, os.ErrNotExist) {
		before, existed = nil, false
	} else if err != nil {
		return ApplyResult{}, err
	}
	after, warnings, err := ad.edit(before, target)
	if err != nil {
		return ApplyResult{}, err
	}

	var companions []companionFileState
	companionChanged := false
	if id == "codex" || strings.HasSuffix(id, ":codex") {
		compPath, compAfter, cErr := prepareCodexCatalogFile(path, target)
		if cErr != nil {
			return ApplyResult{}, cErr
		}
		compBefore, rErr := readConfig(compPath)
		compExisted := true
		if errors.Is(rErr, os.ErrNotExist) {
			compBefore, compExisted = nil, false
		} else if rErr != nil {
			return ApplyResult{}, rErr
		}
		if string(compBefore) != string(compAfter) {
			companionChanged = true
		}
		companions = append(companions, companionFileState{
			path:    compPath,
			before:  compBefore,
			after:   compAfter,
			existed: compExisted,
		})
	}

	result := ApplyResult{AgentID: id, Path: path, Changed: string(before) != string(after) || companionChanged}
	if !result.Changed {
		result.Verified = true
		return result, nil
	}
	backup, err := writeBackupWithCompanions(dataDir, id, path, before, existed, companions)
	if err != nil {
		return ApplyResult{}, err
	}
	result.BackupID = backup.ID
	for _, comp := range companions {
		if err := writeConfigAtomic(comp.path, comp.after); err != nil {
			_ = restoreBackup(dataDir, backup)
			return ApplyResult{}, err
		}
	}
	if err := writeConfigAtomic(path, after); err != nil {
		_ = restoreBackup(dataDir, backup)
		return ApplyResult{}, err
	}
	written, err := readConfig(path)
	if err == nil && ad.read != nil {
		var current Current
		current, err = ad.read(written)
		if err == nil && ad.verify != nil && !ad.verify(current, target) {
			err = errors.New("agentconfig_verify_failed")
		}
	}
	if err != nil {
		_ = restoreBackup(dataDir, backup)
		return ApplyResult{}, err
	}
	result.Verified = true
	result.Warnings = warnings
	return result, nil
}

func prepareCodexCatalogFile(configPath string, target Target) (string, []byte, error) {
	compPath := filepath.Join(filepath.Dir(configPath), "agentmesh-models.json")
	if err := rejectUnsafePath(compPath); err != nil {
		return "", nil, err
	}
	if len(target.CatalogJSON) > 0 {
		var check codexcatalog.Catalog
		if err := json.Unmarshal(target.CatalogJSON, &check); err != nil {
			return "", nil, fmt.Errorf("%w: invalid codex catalog json", ErrInvalidInput)
		}
		return compPath, target.CatalogJSON, nil
	}
	raw, err := codexcatalog.MarshalJSONBytes([]codexcatalog.SourceModel{{
		Slug:        target.Model,
		DisplayName: target.Model,
		Vision:      true,
		Tools:       true,
	}}, target.ReasoningEffort)
	if err != nil {
		return "", nil, err
	}
	return compPath, raw, nil
}

// Backups lists saved originals for one agent, newest first.
func Backups(dataDir, id string) ([]Backup, error) {
	if _, err := findAdapter(id); err != nil {
		return nil, err
	}
	root := filepath.Join(dataDir, "agent-backups", backupAgentFolder(id))
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return []Backup{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]Backup, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		meta, err := readBackupMeta(filepath.Join(root, entry.Name()))
		if err != nil {
			continue
		}
		out = append(out, meta)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

// Rollback restores one saved original. A file that did not exist before Apply
// is removed instead.
func Rollback(env Env, dataDir, id, backupID string) (ApplyResult, error) {
	ad, err := findAdapter(id)
	if err != nil {
		return ApplyResult{}, err
	}
	env = env.withDefaults()
	path := choosePath(env, ad)
	if path == "" {
		return ApplyResult{}, fmt.Errorf("%w: %s", ErrUnsupported, id)
	}
	if !validBackupID(backupID) {
		return ApplyResult{}, fmt.Errorf("%w: invalid backup", ErrInvalidInput)
	}
	if err := rejectUnsafePath(path); err != nil {
		return ApplyResult{}, err
	}
	backup, err := readBackupMeta(filepath.Join(dataDir, "agent-backups", backupAgentFolder(id), backupID))
	if err != nil {
		return ApplyResult{}, err
	}
	if backup.AgentID != id || !samePath(backup.Path, path) {
		return ApplyResult{}, errors.New("agentconfig_backup_mismatch")
	}
	if err := restoreBackup(dataDir, backup); err != nil {
		return ApplyResult{}, err
	}
	return ApplyResult{AgentID: id, Path: path, BackupID: backupID, Changed: true, Verified: true}, nil
}

func findAdapter(id string) (*adapter, error) {
	if strings.HasPrefix(id, "wsl:") {
		if ad := cachedWSLAdapter(id); ad != nil {
			return ad, nil
		}
		return nil, ErrUnsupported
	}
	for _, ad := range allAdapters() {
		if ad.id == id {
			return ad, nil
		}
	}
	return nil, fmt.Errorf("%w: %s", ErrUnsupported, id)
}

func choosePath(env Env, ad *adapter) string {
	candidates := ad.paths(env)
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	if len(candidates) > 0 {
		return candidates[0]
	}
	return ""
}

func validateTarget(target *Target) error {
	target.Model = strings.TrimSpace(target.Model)
	if target.Model == "" || len(target.Model) > 512 || strings.ContainsAny(target.Model, " \t\r\n\x00") {
		return fmt.Errorf("%w: invalid model", ErrInvalidInput)
	}
	normalized, err := normalizeBaseURL(target.BaseURL)
	if err != nil {
		return err
	}
	target.BaseURL = normalized
	if strings.ContainsAny(target.APIKey, "\r\n\x00") {
		return fmt.Errorf("%w: invalid api key", ErrInvalidInput)
	}
	target.ReasoningEffort = strings.ToLower(strings.TrimSpace(target.ReasoningEffort))
	if strings.ContainsAny(target.ReasoningEffort, " \t\r\n\x00\"'") {
		return fmt.Errorf("%w: invalid reasoning effort", ErrInvalidInput)
	}
	return nil
}

func normalizeBaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("%w: invalid base url", ErrInvalidInput)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", fmt.Errorf("%w: unsupported scheme", ErrInvalidInput)
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("%w: base url must not carry credentials, query or fragment", ErrInvalidInput)
	}
	path := strings.TrimRight(parsed.EscapedPath(), "/")
	if path == "/v1" {
		path = ""
	} else if strings.HasSuffix(path, "/v1") {
		path = strings.TrimSuffix(path, "/v1")
	}
	return parsed.Scheme + "://" + parsed.Host + path, nil
}

func readConfig(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Size() > maxConfigBytes {
		return nil, errors.New("agentconfig_file_too_large")
	}
	return os.ReadFile(path)
}

func writeConfigAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".agentmesh-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func rejectUnsafePath(path string) error {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrUnsafePath, path)
	}
	volume := filepath.VolumeName(absolute)
	current := volume + string(os.PathSeparator)
	rest := strings.TrimPrefix(absolute, current)
	for _, part := range strings.Split(rest, string(os.PathSeparator)) {
		if part == "" || part == "." {
			continue
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || isReparsePoint(info) {
			return fmt.Errorf("%w: %s", ErrUnsafePath, current)
		}
		if !info.IsDir() && current != absolute {
			return fmt.Errorf("%w: %s", ErrUnsafePath, current)
		}
	}
	return nil
}

func samePath(a, b string) bool {
	left, err := filepath.Abs(a)
	if err != nil {
		return false
	}
	right, err := filepath.Abs(b)
	if err != nil {
		return false
	}
	left, right = filepath.Clean(left), filepath.Clean(right)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(left, right)
	}
	return left == right
}

var backupIDPattern = regexp.MustCompile(`^[0-9TZ.\-]+$`)

func validBackupID(id string) bool {
	return id != "" && len(id) <= 64 && backupIDPattern.MatchString(id) && !strings.Contains(id, "..")
}

func stableError(err error, fallback string) string {
	if err == nil {
		return ""
	}
	switch {
	case errors.Is(err, ErrUnsupported):
		return "unsupported"
	case errors.Is(err, ErrJSONComments):
		return "json_comments_unsupported"
	case errors.Is(err, ErrUnsafePath):
		return "unsafe_path"
	case errors.Is(err, ErrInvalidInput):
		return "invalid_input"
	}
	text := err.Error()
	if strings.HasPrefix(text, "agentconfig_") && !strings.ContainsAny(text, " \t\r\n") {
		return text
	}
	return fallback
}

func redact(text, secret string) string {
	if secret == "" {
		return text
	}
	return strings.ReplaceAll(text, secret, "{{REDACTED}}")
}

var (
	jsonSecretAssignment = regexp.MustCompile(`(?i)("(?:api[_-]?key|apikey|auth[_-]?token|access[_-]?token|token|secret|password|authorization)"\s*:\s*")([^"\r\n]{4,})(")`)
	tomlSecretAssignment = regexp.MustCompile(`(?im)^([+-]?\s*[A-Za-z0-9_.-]*(?:api[_-]?key|apikey|bearer[_-]?token|auth[_-]?token|access[_-]?token|token|secret|password)\s*=\s*)"[^"\r\n]*"`)
	prefixedSecret       = regexp.MustCompile(`\b(?:sk|agm|ghp|gho|ghs|xox[abp])[-_A-Za-z0-9]{12,}\b`)
	googleAPIKey         = regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{20,}\b`)
)

// redactSecrets masks credential values that already existed in the user's
// configuration. The preview is for reviewing structural changes, not for
// reading back stored secrets.
func redactSecrets(text string) string {
	text = jsonSecretAssignment.ReplaceAllString(text, `$1{{REDACTED}}$3`)
	text = tomlSecretAssignment.ReplaceAllString(text, `$1"{{REDACTED}}"`)
	text = prefixedSecret.ReplaceAllString(text, "{{REDACTED}}")
	text = googleAPIKey.ReplaceAllString(text, "{{REDACTED}}")
	return text
}

func marshalIndent(value any) ([]byte, error) {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}
