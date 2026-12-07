package agentsessions

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"
)

type claudeLine struct {
	Type        string `json:"type"`
	Summary     string `json:"summary"`
	SessionID   string `json:"sessionId"`
	Cwd         string `json:"cwd"`
	GitBranch   string `json:"gitBranch"`
	Version     string `json:"version"`
	Timestamp   string `json:"timestamp"`
	IsSidechain bool   `json:"isSidechain"`
	Message     *struct {
		Role    string          `json:"role"`
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
		Usage   *struct {
			InputTokens              int64 `json:"input_tokens"`
			OutputTokens             int64 `json:"output_tokens"`
			CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
			CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

func (s *Scanner) scanClaudeCode(ctx context.Context, options Options) (sourceResult, error) {
	status := SourceStatus{ID: SourceClaudeCode, Label: sourceLabel(SourceClaudeCode)}
	root := filepath.Join(s.Env.HomeDir, ".claude", "projects")
	if !s.rootOK(root) {
		return sourceResult{status: status}, nil
	}
	status.Found = true
	status.Roots = []string{root}

	files, partial, err := s.collectFiles(ctx, []string{root}, func(path string) bool {
		return strings.HasSuffix(strings.ToLower(path), ".jsonl")
	}, 20000, options.MaxFiles)
	if err != nil {
		status.Error = err.Error()
	}
	if partial {
		status.Partial = true
	}

	var sessions []Session
	for _, file := range files {
		if ctx.Err() != nil {
			status.Partial = true
			break
		}
		session, truncated := parseClaudeSession(file)
		if truncated {
			status.Partial = true
		}
		if session.ID == "" {
			continue
		}
		sessions = append(sessions, session)
	}
	status.Sessions = len(sessions)
	return sourceResult{status: status, sessions: sessions}, nil
}

func parseClaudeSession(file fileEntry) (Session, bool) {
	fallbackID := strings.TrimSuffix(filepath.Base(file.path), filepath.Ext(file.path))
	projectDir := filepath.Base(filepath.Dir(file.path))

	session := Session{
		ID:          fallbackID,
		Source:      SourceClaudeCode,
		SourceLabel: sourceLabel(SourceClaudeCode),
	}
	var firstUserTitle string
	var summaryTitle string
	var started, updated *time.Time

	truncated, _ := readLines(file.path, 4<<20, func(line []byte) error {
		var row claudeLine
		if json.Unmarshal(line, &row) != nil {
			return nil
		}
		if row.SessionID != "" {
			session.ID = row.SessionID
		}
		if row.Cwd != "" {
			session.Project = row.Cwd
		}
		if row.Type == "summary" && strings.TrimSpace(row.Summary) != "" {
			summaryTitle = row.Summary
		}
		if stamp := parseTime(row.Timestamp); stamp != nil {
			if started == nil || stamp.Before(*started) {
				started = stamp
			}
			if updated == nil || stamp.After(*updated) {
				updated = stamp
			}
		}
		if row.IsSidechain {
			return nil
		}
		switch row.Type {
		case "user":
			if row.Message == nil || !hasText(row.Message.Content) {
				return nil
			}
			session.UserTurns++
			session.Turns++
			text := strings.TrimSpace(extractText(row.Message.Content))
			if firstUserTitle == "" && titleCandidate(text) {
				firstUserTitle = text
			}
		case "assistant":
			if row.Message == nil {
				return nil
			}
			session.AssistantTurns++
			session.Turns++
			if model := strings.TrimSpace(row.Message.Model); model != "" && model != "<synthetic>" {
				session.Model = model
			}
			if usage := row.Message.Usage; usage != nil {
				session.InputTokens += usage.InputTokens
				session.OutputTokens += usage.OutputTokens
				session.CachedTokens += usage.CacheReadInputTokens + usage.CacheCreationInputTokens
				session.CacheReadTokens += usage.CacheReadInputTokens
				session.CacheWriteTokens += usage.CacheCreationInputTokens
				session.TokensKnown = true
			}
		}
		return nil
	})

	if session.Project == "" {
		session.Project = projectDir
	}
	if updated == nil {
		mod := file.mod.UTC()
		updated = &mod
	}
	session.StartedAt = started
	session.UpdatedAt = updated
	title := cleanTitle(summaryTitle)
	if title == "" {
		title = cleanTitle(firstUserTitle)
	}
	if title == "" {
		title = fallbackTitle(SourceClaudeCode, updated)
	}
	session.Title = title
	session.ResumeCommand, session.ResumeHint = resumeCommand(SourceClaudeCode, session.ID, session.Project)
	if session.Project != "" {
		session.ResumeHint = "在 " + session.Project + " 运行 claude --resume " + session.ID
	}
	return session, truncated
}

func titleCandidate(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	// Claude Code injects command wrappers and environment notes as user
	// messages. They are not conversation titles.
	if strings.HasPrefix(text, "<") || strings.HasPrefix(text, "Caveat:") {
		return false
	}
	return true
}
