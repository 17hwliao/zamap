package agentsessions

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

type openCodeSession struct {
	ID        string `json:"id"`
	ProjectID string `json:"projectID"`
	Directory string `json:"directory"`
	Title     string `json:"title"`
	ParentID  string `json:"parentID"`
	Time      struct {
		Created int64 `json:"created"`
		Updated int64 `json:"updated"`
	} `json:"time"`
}

func (s *Scanner) scanOpenCode(ctx context.Context, options Options) (sourceResult, error) {
	status := SourceStatus{ID: SourceOpenCode, Label: sourceLabel(SourceOpenCode)}
	var candidates []string
	if s.Env.XDGDataHome != "" {
		candidates = append(candidates, filepath.Join(s.Env.XDGDataHome, "opencode", "storage", "session"))
	}
	if s.Env.LocalAppData != "" {
		candidates = append(candidates, filepath.Join(s.Env.LocalAppData, "opencode", "storage", "session"))
	}
	if s.Env.AppData != "" {
		candidates = append(candidates, filepath.Join(s.Env.AppData, "opencode", "storage", "session"))
	}
	if s.Env.HomeDir != "" {
		candidates = append(candidates, filepath.Join(s.Env.HomeDir, ".local", "share", "opencode", "storage", "session"))
	}
	var roots []string
	seen := map[string]bool{}
	for _, candidate := range candidates {
		if seen[candidate] || !s.rootOK(candidate) {
			continue
		}
		seen[candidate] = true
		roots = append(roots, candidate)
	}
	if len(roots) == 0 {
		return sourceResult{status: status}, nil
	}
	status.Found = true
	status.Roots = roots

	files, partial, err := s.collectFiles(ctx, roots, func(path string) bool {
		return strings.HasSuffix(strings.ToLower(path), ".json")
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
		if file.size > 1<<20 || !s.fileOK(file.path) {
			status.Partial = true
			continue
		}
		raw, readErr := os.ReadFile(file.path)
		if readErr != nil {
			continue
		}
		var row openCodeSession
		if json.Unmarshal(raw, &row) != nil || strings.TrimSpace(row.ID) == "" {
			continue
		}
		if strings.TrimSpace(row.ParentID) != "" {
			continue
		}
		title := cleanTitle(row.Title)
		updated := msTime(row.Time.Updated)
		if updated == nil {
			updated = msTime(row.Time.Created)
		}
		if title == "" {
			title = fallbackTitle(SourceOpenCode, updated)
		}
		command, hint := resumeCommand(SourceOpenCode, row.ID, row.Directory)
		if row.Directory != "" {
			hint = "在 " + row.Directory + " 运行 opencode --session " + row.ID
		}
		sessions = append(sessions, Session{
			ID:            row.ID,
			Source:        SourceOpenCode,
			SourceLabel:   sourceLabel(SourceOpenCode),
			Title:         title,
			Project:       row.Directory,
			StartedAt:     msTime(row.Time.Created),
			UpdatedAt:     updated,
			ResumeCommand: command,
			ResumeHint:    hint,
		})
	}
	status.Sessions = len(sessions)
	return sourceResult{status: status, sessions: sessions}, nil
}
