package agentsessions

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
)

const codexIndexLimit = 8 << 20

// scanCodex reads the lightweight session index Codex maintains. Rollout files
// can be tens of megabytes each, so they are only opened for an explicit
// Detail lookup, and then with a hard decompressed-byte cap.
func (s *Scanner) scanCodex(ctx context.Context, options Options) (sourceResult, error) {
	status := SourceStatus{ID: SourceCodex, Label: sourceLabel(SourceCodex)}
	root := filepath.Join(s.Env.HomeDir, ".codex")
	if !s.rootOK(root) {
		return sourceResult{status: status}, nil
	}
	status.Found = true
	status.Roots = []string{root}
	index := filepath.Join(root, "session_index.jsonl")
	if !s.fileOK(index) {
		return sourceResult{status: status}, nil
	}

	type entry struct {
		id      string
		title   string
		updated *time.Time
	}
	byID := map[string]entry{}
	truncated, err := readLines(index, codexIndexLimit, func(line []byte) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var row struct {
			ID         string `json:"id"`
			ThreadName string `json:"thread_name"`
			UpdatedAt  string `json:"updated_at"`
		}
		if json.Unmarshal(line, &row) != nil || strings.TrimSpace(row.ID) == "" {
			return nil
		}
		next := entry{id: row.ID, title: row.ThreadName, updated: parseTime(row.UpdatedAt)}
		existing, ok := byID[row.ID]
		if !ok || newerUpdated(next.updated, existing.updated) {
			byID[row.ID] = next
		}
		return nil
	})
	if err != nil {
		status.Error = err.Error()
		return sourceResult{status: status}, nil
	}
	if truncated {
		status.Partial = true
	}

	sessions := make([]Session, 0, len(byID))
	for _, item := range byID {
		title := cleanTitle(item.title)
		if title == "" {
			title = fallbackTitle(SourceCodex, item.updated)
		}
		command, hint := resumeCommand(SourceCodex, item.id, "")
		sessions = append(sessions, Session{
			ID:            item.id,
			Source:        SourceCodex,
			SourceLabel:   sourceLabel(SourceCodex),
			Title:         title,
			UpdatedAt:     item.updated,
			ResumeCommand: command,
			ResumeHint:    hint,
		})
	}
	if len(sessions) > 500 {
		sessions = sessions[:500]
		status.Partial = true
	}
	status.Sessions = len(sessions)
	return sourceResult{status: status, sessions: sessions}, nil
}

func newerUpdated(left, right *time.Time) bool {
	if left == nil {
		return false
	}
	if right == nil {
		return true
	}
	return left.After(*right)
}

const codexRolloutLimit = 2 << 20

func (s *Scanner) enrichCodex(ctx context.Context, session *Session) {
	root := filepath.Join(s.Env.HomeDir, ".codex", "sessions")
	if !s.rootOK(root) {
		return
	}
	path, ok := s.findCodexRollout(ctx, root, session.ID)
	if !ok {
		return
	}
	s.readCodexRollout(ctx, path, session)
}

func (s *Scanner) findCodexRollout(ctx context.Context, root, id string) (string, bool) {
	var found string
	walked := 0
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || found != "" {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		walked++
		if walked > 20000 {
			return io.EOF
		}
		if entry.IsDir() {
			return nil
		}
		name := entry.Name()
		if !strings.Contains(name, id) {
			return nil
		}
		if strings.HasSuffix(name, ".jsonl.zst") || strings.HasSuffix(name, ".jsonl") {
			found = path
		}
		return nil
	})
	return found, found != ""
}

type codexEnvelope struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

func (s *Scanner) readCodexRollout(ctx context.Context, path string, session *Session) {
	file, err := os.Open(path)
	if err != nil {
		return
	}
	defer file.Close()

	var reader io.Reader = file
	var decoder *zstd.Decoder
	if strings.HasSuffix(path, ".zst") {
		decoder, err = zstd.NewReader(file, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(64<<20))
		if err != nil {
			return
		}
		defer decoder.Close()
		reader = decoder
	}
	limited := io.LimitReader(reader, codexRolloutLimit)
	scanner := bufio.NewScanner(limited)
	scanner.Buffer(make([]byte, 64<<10), 2<<20)
	for scanner.Scan() {
		if ctx.Err() != nil {
			return
		}
		var envelope codexEnvelope
		if json.Unmarshal(scanner.Bytes(), &envelope) != nil {
			continue
		}
		switch envelope.Type {
		case "session_meta":
			var meta struct {
				Cwd        string `json:"cwd"`
				CLIVersion string `json:"cli_version"`
			}
			if json.Unmarshal(envelope.Payload, &meta) == nil && strings.TrimSpace(meta.Cwd) != "" {
				session.Project = meta.Cwd
			}
		case "turn_context":
			var turn struct {
				Model string `json:"model"`
			}
			if json.Unmarshal(envelope.Payload, &turn) == nil && strings.TrimSpace(turn.Model) != "" {
				session.Model = turn.Model
			}
		}
		if session.Project != "" && session.Model != "" {
			return
		}
	}
}
