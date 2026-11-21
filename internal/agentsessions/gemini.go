package agentsessions

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"
)

type geminiHeader struct {
	SessionID   string `json:"sessionId"`
	ProjectHash string `json:"projectHash"`
	StartTime   string `json:"startTime"`
	LastUpdated string `json:"lastUpdated"`
	Kind        string `json:"kind"`
}

type geminiLine struct {
	Type      string          `json:"type"`
	Timestamp string          `json:"timestamp"`
	Content   json.RawMessage `json:"content"`
}

func (s *Scanner) scanGeminiCLI(ctx context.Context, options Options) (sourceResult, error) {
	status := SourceStatus{ID: SourceGeminiCLI, Label: sourceLabel(SourceGeminiCLI)}
	roots := []string{
		filepath.Join(s.Env.HomeDir, ".gemini", "tmp"),
		filepath.Join(s.Env.HomeDir, ".gemini", "history"),
	}
	var foundRoots []string
	for _, root := range roots {
		if s.rootOK(root) {
			foundRoots = append(foundRoots, root)
		}
	}
	if len(foundRoots) == 0 {
		return sourceResult{status: status}, nil
	}
	status.Found = true
	status.Roots = foundRoots

	files, partial, err := s.collectFiles(ctx, foundRoots, func(path string) bool {
		name := strings.ToLower(filepath.Base(path))
		return strings.HasPrefix(name, "session-") && strings.HasSuffix(name, ".jsonl")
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
		session, truncated := parseGeminiSession(file)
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

func parseGeminiSession(file fileEntry) (Session, bool) {
	session := Session{
		ID:          strings.TrimSuffix(filepath.Base(file.path), filepath.Ext(file.path)),
		Source:      SourceGeminiCLI,
		SourceLabel: sourceLabel(SourceGeminiCLI),
		Project:     filepath.Base(filepath.Dir(filepath.Dir(file.path))),
	}
	var started, updated *time.Time
	var firstUserTitle string
	lineNumber := 0

	truncated, _ := readLines(file.path, 4<<20, func(line []byte) error {
		lineNumber++
		if lineNumber == 1 {
			var header geminiHeader
			if json.Unmarshal(line, &header) == nil {
				if header.SessionID != "" {
					session.ID = header.SessionID
				}
				started = parseTime(header.StartTime)
				updated = parseTime(header.LastUpdated)
			}
			return nil
		}
		var row geminiLine
		if json.Unmarshal(line, &row) != nil {
			return nil
		}
		if stamp := parseTime(row.Timestamp); stamp != nil {
			if started == nil || stamp.Before(*started) {
				started = stamp
			}
			if updated == nil || stamp.After(*updated) {
				updated = stamp
			}
		}
		kind := strings.ToLower(strings.TrimSpace(row.Type))
		switch kind {
		case "user":
			session.UserTurns++
			session.Turns++
			text := strings.TrimSpace(extractText(row.Content))
			if firstUserTitle == "" && titleCandidate(text) {
				firstUserTitle = text
			}
		case "gemini", "model", "assistant":
			session.AssistantTurns++
			session.Turns++
		}
		return nil
	})

	if updated == nil {
		mod := file.mod.UTC()
		updated = &mod
	}
	session.StartedAt = started
	session.UpdatedAt = updated
	title := cleanTitle(firstUserTitle)
	if title == "" {
		title = fallbackTitle(SourceGeminiCLI, updated)
	}
	session.Title = title
	session.ResumeCommand, session.ResumeHint = resumeCommand(SourceGeminiCLI, session.ID, session.Project)
	return session, truncated
}
