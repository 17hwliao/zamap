// Package agentsessions indexes the session stores that local coding agents
// already write. It is read-only: nothing is copied into the AgentMesh
// catalog, and prompt bodies never leave the source files.
package agentsessions

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"agentmesh/internal/pricing"
	"agentmesh/internal/privacy"
)

const (
	SourceCodex      = "codex"
	SourceClaudeCode = "claude-code"
	SourceGeminiCLI  = "gemini-cli"
	SourceOpenCode   = "opencode"
	SourceGoose      = "goose"
	SourcePi         = "pi"
	SourceCline      = "cline"
)

var ErrNotFound = errors.New("agentsessions_not_found")

// Env points the scanner at a home directory and the platform data roots.
// Tests use it to keep every read inside a temporary fixture tree.
type Env struct {
	HomeDir      string
	LocalAppData string
	AppData      string
	XDGDataHome  string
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
		HomeDir:      home,
		LocalAppData: os.Getenv("LOCALAPPDATA"),
		AppData:      os.Getenv("APPDATA"),
		XDGDataHome:  os.Getenv("XDG_DATA_HOME"),
	}
}

type Options struct {
	Sources      []string
	Query        string
	Limit        int
	MaxFiles     int
	MaxFileBytes int64
	Timeout      time.Duration
}

type Session struct {
	ID               string     `json:"id"`
	Source           string     `json:"source"`
	SourceLabel      string     `json:"source_label"`
	Title            string     `json:"title"`
	Project          string     `json:"project,omitempty"`
	Model            string     `json:"model,omitempty"`
	StartedAt        *time.Time `json:"started_at,omitempty"`
	UpdatedAt        *time.Time `json:"updated_at,omitempty"`
	Turns            int        `json:"turns"`
	UserTurns        int        `json:"user_turns"`
	AssistantTurns   int        `json:"assistant_turns"`
	InputTokens      int64      `json:"input_tokens"`
	OutputTokens     int64      `json:"output_tokens"`
	CachedTokens     int64      `json:"cached_tokens"`
	TokensKnown      bool       `json:"tokens_known"`
	CacheReadTokens  int64      `json:"cache_read_tokens"`
	CacheWriteTokens int64      `json:"cache_write_tokens"`
	EstimatedUSD     *float64   `json:"estimated_usd,omitempty"`
	EstimatedCNY     *float64   `json:"estimated_cny,omitempty"`
	ResumeCommand    string     `json:"resume_command,omitempty"`
	ResumeHint       string     `json:"resume_hint,omitempty"`
}

type SourceStatus struct {
	ID       string   `json:"id"`
	Label    string   `json:"label"`
	Found    bool     `json:"found"`
	Roots    []string `json:"roots,omitempty"`
	Sessions int      `json:"sessions"`
	Partial  bool     `json:"partial"`
	Error    string   `json:"error,omitempty"`
}

type Result struct {
	Sessions  []Session      `json:"sessions"`
	Sources   []SourceStatus `json:"sources"`
	Partial   bool           `json:"partial"`
	Warnings  []string       `json:"warnings,omitempty"`
	ScannedAt time.Time      `json:"scanned_at"`
}

type Scanner struct {
	Estimate       func(context.Context, string, pricing.Usage, string) (float64, error)
	Env            Env
	Lstat          func(string) (os.FileInfo, error)
	IsReparsePoint func(string, os.FileInfo) bool
}

func New(env Env) *Scanner {
	if strings.TrimSpace(env.HomeDir) == "" {
		env = DefaultEnv()
	}
	return &Scanner{Env: env}
}

type sourceResult struct {
	status   SourceStatus
	sessions []Session
}

func (s *Scanner) Scan(ctx context.Context, options Options) (Result, error) {
	if s == nil {
		return Result{}, errors.New("agentsessions_scanner_nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if s.Lstat == nil {
		s.Lstat = os.Lstat
	}
	if s.IsReparsePoint == nil {
		s.IsReparsePoint = isReparsePoint
	}
	if options.Limit <= 0 {
		options.Limit = 50
	}
	if options.Limit > 500 {
		options.Limit = 500
	}
	if options.MaxFiles <= 0 {
		options.MaxFiles = 400
	}
	if options.MaxFileBytes <= 0 {
		options.MaxFileBytes = 4 << 20
	}
	if options.Timeout <= 0 {
		options.Timeout = 4 * time.Second
	}
	sources := normalizeSources(options.Sources)
	if len(sources) == 0 {
		return Result{}, errors.New("agentsessions_source_invalid")
	}

	scanCtx, cancel := context.WithTimeout(ctx, options.Timeout)
	defer cancel()

	result := Result{ScannedAt: time.Now().UTC()}
	var collected []Session
	for _, source := range sources {
		if scanCtx.Err() != nil {
			result.Partial = true
			result.Warnings = append(result.Warnings, "scan_deadline")
			break
		}
		part, err := s.scanSource(scanCtx, source, options)
		if err != nil {
			part.status.Error = err.Error()
			result.Partial = true
		}
		if part.status.Found {
			collected = append(collected, part.sessions...)
		}
		result.Sources = append(result.Sources, part.status)
		if part.status.Partial {
			result.Partial = true
			result.Warnings = append(result.Warnings, "source_partial:"+source)
		}
	}

	collected = dedupe(collected)
	if query := strings.ToLower(strings.TrimSpace(options.Query)); query != "" {
		filtered := collected[:0]
		for _, session := range collected {
			haystack := strings.ToLower(strings.Join([]string{
				session.Title, session.Project, session.Model, session.Source, session.SourceLabel,
			}, "\n"))
			if strings.Contains(haystack, query) {
				filtered = append(filtered, session)
			}
		}
		collected = filtered
	}
	sort.SliceStable(collected, func(i, j int) bool {
		left, right := collected[i], collected[j]
		if left.UpdatedAt != nil && right.UpdatedAt != nil && !left.UpdatedAt.Equal(*right.UpdatedAt) {
			return left.UpdatedAt.After(*right.UpdatedAt)
		}
		if (left.UpdatedAt == nil) != (right.UpdatedAt == nil) {
			return left.UpdatedAt != nil
		}
		if left.Source != right.Source {
			return left.Source < right.Source
		}
		return left.ID < right.ID
	})
	if len(collected) > options.Limit {
		collected = collected[:options.Limit]
		result.Partial = true
		result.Warnings = append(result.Warnings, "limit_reached")
	}
	if collected == nil {
		collected = []Session{}
	}
	result.Sessions = collected
	for i := range result.Sessions {
		s.estimate(ctx, &result.Sessions[i])
	}
	return result, nil
}

// Detail scans one source and returns a single session, enriched where the
// source allows a bounded lookup (currently Codex rollout metadata).
func (s *Scanner) Detail(ctx context.Context, source, id string) (Session, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return Session{}, ErrNotFound
	}
	result, err := s.Scan(ctx, Options{Sources: []string{source}, Limit: 500, Timeout: 4 * time.Second})
	if err != nil {
		return Session{}, err
	}
	for _, session := range result.Sessions {
		if session.ID != id {
			continue
		}
		if session.Source == SourceCodex {
			s.enrichCodex(ctx, &session)
		}
		s.estimate(ctx, &session)
		return session, nil
	}
	return Session{}, ErrNotFound
}

func (s *Scanner) scanSource(ctx context.Context, source string, options Options) (sourceResult, error) {
	switch source {
	case SourceCodex:
		return s.scanCodex(ctx, options)
	case SourceClaudeCode:
		return s.scanClaudeCode(ctx, options)
	case SourceGeminiCLI:
		return s.scanGeminiCLI(ctx, options)
	case SourceOpenCode:
		return s.scanOpenCode(ctx, options)
	case SourceGoose:
		return s.scanGoose(ctx, options)
	case SourcePi:
		return s.scanPi(ctx, options)
	case SourceCline:
		return s.scanCline(ctx, options)
	default:
		return sourceResult{status: SourceStatus{ID: source, Label: source}}, nil
	}
}

func normalizeSources(sources []string) []string {
	if len(sources) == 0 {
		return []string{SourceCodex, SourceClaudeCode, SourceGeminiCLI, SourceOpenCode, SourceGoose, SourcePi, SourceCline}
	}
	seen := map[string]bool{}
	var out []string
	for _, source := range sources {
		for _, part := range strings.Split(source, ",") {
			part = strings.ToLower(strings.TrimSpace(part))
			if part == "" || seen[part] {
				continue
			}
			switch part {
			case SourceCodex, SourceClaudeCode, SourceGeminiCLI, SourceOpenCode, SourceGoose, SourcePi, SourceCline:
				seen[part] = true
				out = append(out, part)
			}
		}
	}
	return out
}

func sourceLabel(source string) string {
	switch source {
	case SourceCodex:
		return "Codex"
	case SourceClaudeCode:
		return "Claude Code"
	case SourceGeminiCLI:
		return "Gemini CLI"
	case SourceOpenCode:
		return "OpenCode"
	default:
		return source
	}
}

func dedupe(sessions []Session) []Session {
	byKey := map[string]Session{}
	for _, session := range sessions {
		if session.ID == "" {
			continue
		}
		key := session.Source + "\x00" + session.ID
		existing, ok := byKey[key]
		if !ok {
			byKey[key] = session
			continue
		}
		if newer(session, existing) {
			byKey[key] = session
		}
	}
	out := make([]Session, 0, len(byKey))
	for _, session := range byKey {
		out = append(out, session)
	}
	return out
}

func newer(left, right Session) bool {
	if left.UpdatedAt == nil {
		return false
	}
	if right.UpdatedAt == nil {
		return true
	}
	if left.UpdatedAt.Equal(*right.UpdatedAt) {
		return left.Turns > right.Turns
	}
	return left.UpdatedAt.After(*right.UpdatedAt)
}

func (s *Scanner) rootOK(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	info, err := s.Lstat(path)
	if err != nil || !info.IsDir() {
		return false
	}
	return !s.hasReparseAncestor(path)
}

func (s *Scanner) fileOK(path string) bool {
	info, err := s.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	return !s.IsReparsePoint(path, info)
}

func (s *Scanner) hasReparseAncestor(path string) bool {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return true
	}
	volume := filepath.VolumeName(absolute)
	current := volume + string(os.PathSeparator)
	rest := strings.TrimPrefix(absolute, current)
	for _, part := range strings.Split(rest, string(os.PathSeparator)) {
		if part == "" {
			continue
		}
		current = filepath.Join(current, part)
		info, err := s.Lstat(current)
		if err != nil {
			return false
		}
		if info.Mode()&os.ModeSymlink != 0 || s.IsReparsePoint(current, info) {
			return true
		}
		if !info.IsDir() && current != absolute {
			return true
		}
	}
	return false
}

type fileEntry struct {
	path string
	size int64
	mod  time.Time
}

// collectFiles walks the roots without following links and returns the newest
// files first. It is bounded by entries walked and by the caller's deadline.
func (s *Scanner) collectFiles(ctx context.Context, roots []string, match func(string) bool, maxEntries, maxFiles int) ([]fileEntry, bool, error) {
	var entries []fileEntry
	partial := false
	walked := 0
	for _, root := range roots {
		if !s.rootOK(root) {
			continue
		}
		errStop := errors.New("agentsessions_stop_walk")
		err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			walked++
			if walked > maxEntries {
				partial = true
				return errStop
			}
			if entry.IsDir() {
				if path != root {
					info, infoErr := entry.Info()
					if infoErr == nil && (info.Mode()&os.ModeSymlink != 0 || s.IsReparsePoint(path, info)) {
						return filepath.SkipDir
					}
				}
				return nil
			}
			if entry.Type()&os.ModeSymlink != 0 || !match(path) {
				return nil
			}
			info, infoErr := entry.Info()
			if infoErr != nil || !info.Mode().IsRegular() {
				return nil
			}
			entries = append(entries, fileEntry{path: path, size: info.Size(), mod: info.ModTime()})
			return nil
		})
		if err != nil {
			if errors.Is(err, errStop) {
				break
			}
			if ctx.Err() != nil {
				return entries, true, ctx.Err()
			}
		}
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].mod.After(entries[j].mod) })
	if len(entries) > maxFiles {
		entries = entries[:maxFiles]
		partial = true
	}
	return entries, partial, nil
}

// readLines streams a file with a hard byte cap. The bool reports truncation.
func readLines(path string, maxBytes int64, fn func([]byte) error) (bool, error) {
	file, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer file.Close()
	limited := &io.LimitedReader{R: file, N: maxBytes}
	reader := bufio.NewReaderSize(limited, 64<<10)
	truncated := false
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			line = bytesTrimSpace(line)
			if len(line) > 0 {
				if err := fn(line); err != nil {
					return truncated, err
				}
			}
		}
		if readErr != nil {
			if readErr != io.EOF {
				return truncated, readErr
			}
			break
		}
	}
	if limited.N == 0 {
		truncated = true
	}
	return truncated, nil
}

func bytesTrimSpace(value []byte) []byte {
	start, end := 0, len(value)
	for start < end {
		switch value[start] {
		case ' ', '\t', '\r', '\n':
			start++
		default:
			goto tail
		}
	}
tail:
	for end > start {
		switch value[end-1] {
		case ' ', '\t', '\r', '\n':
			end--
		default:
			return value[start:end]
		}
	}
	return value[start:end]
}

func parseTime(raw string) *time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if parsed, err := time.Parse(layout, raw); err == nil {
			value := parsed.UTC()
			return &value
		}
	}
	return nil
}

func msTime(value int64) *time.Time {
	if value <= 0 {
		return nil
	}
	parsed := time.UnixMilli(value).UTC()
	return &parsed
}

var ansiPattern = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)

var titleDetector = privacy.NewDetector([]string{
	privacy.CategoryAPIKey,
	privacy.CategoryPrivateKey,
	privacy.CategoryJWT,
	privacy.CategoryEmail,
	privacy.CategoryBankCard,
	privacy.CategoryCNID,
	privacy.CategoryPhone,
	privacy.CategoryPassword,
}, nil)

const titleLimit = 120

func cleanTitle(raw string) string {
	raw = ansiPattern.ReplaceAllString(raw, "")
	raw = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, raw)
	raw = strings.Join(strings.Fields(raw), " ")
	if raw == "" {
		return ""
	}
	if matches := titleDetector.Detect(raw); len(matches) > 0 {
		sort.Slice(matches, func(i, j int) bool { return matches[i].Start > matches[j].Start })
		for _, match := range matches {
			if match.Start < 0 || match.End > len(raw) || match.Start >= match.End {
				continue
			}
			raw = raw[:match.Start] + "***" + raw[match.End:]
		}
	}
	if utf8.RuneCountInString(raw) > titleLimit {
		runes := []rune(raw)
		raw = string(runes[:titleLimit]) + "…"
	}
	return raw
}

func fallbackTitle(source string, updated *time.Time) string {
	if updated == nil {
		return sourceLabel(source) + " · 未命名会话"
	}
	return fmt.Sprintf("%s · %s", sourceLabel(source), updated.Local().Format("01-02 15:04"))
}

func resumeCommand(source, id, project string) (string, string) {
	switch source {
	case SourceCodex:
		return "codex resume " + id, "在项目目录运行；也可运行 codex resume 打开选择器。"
	case SourceClaudeCode:
		return "claude --resume " + id, "先进入项目目录，再运行该命令。"
	case SourceOpenCode:
		return "opencode --session " + id, "先进入项目目录，再运行该命令。"
	case SourceGeminiCLI:
		hint := "Gemini CLI 按项目内索引恢复：先进入项目目录，运行 gemini --list-sessions。"
		if strings.TrimSpace(project) != "" {
			hint = "在 " + project + " 运行 gemini --list-sessions，再按索引恢复。"
		}
		return "", hint
	default:
		return "", ""
	}
}

func extractText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) == nil {
		var builder strings.Builder
		for _, block := range blocks {
			if block.Type == "text" || block.Type == "" {
				if builder.Len() > 0 {
					builder.WriteString(" ")
				}
				builder.WriteString(block.Text)
			}
		}
		return builder.String()
	}
	var object struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &object) == nil {
		return object.Text
	}
	return ""
}

func hasText(raw json.RawMessage) bool {
	return strings.TrimSpace(extractText(raw)) != ""
}
