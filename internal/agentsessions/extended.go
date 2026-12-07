package agentsessions

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agentmesh/internal/pricing"
	_ "modernc.org/sqlite"
)

func (s *Scanner) estimate(ctx context.Context, v *Session) {
	if !v.TokensKnown || v.Model == "" {
		return
	}
	u := pricing.Usage{Input: v.InputTokens, Output: v.OutputTokens, CacheRead: v.CacheReadTokens, CacheWrite: v.CacheWriteTokens}
	if v.Source == SourceClaudeCode {
		u.Input += u.CacheRead + u.CacheWrite
	}
	if u.CacheRead == 0 && u.CacheWrite == 0 {
		u.CacheRead = v.CachedTokens
	}
	estimate := s.Estimate
	if estimate == nil {
		estimate = func(_ context.Context, m string, u pricing.Usage, c string) (float64, error) {
			return pricing.EstimateCost(m, u, c)
		}
	}
	usd, e := estimate(ctx, v.Model, u, "USD")
	if e != nil {
		return
	}
	cny, e := estimate(ctx, v.Model, u, "CNY")
	if e == nil {
		v.EstimatedUSD = &usd
		v.EstimatedCNY = &cny
	}
}
func (s *Scanner) boundedJSON(path string, max int64, out any) error {
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, max+1))
	if e != nil {
		return e
	}
	if int64(len(b)) > max {
		return io.ErrShortBuffer
	}
	return json.Unmarshal(b, out)
}
func (s *Scanner) scanPi(ctx context.Context, o Options) (sourceResult, error) {
	root := filepath.Join(s.Env.HomeDir, ".pi", "agent", "sessions")
	status := SourceStatus{ID: SourcePi, Label: "Pi"}
	if !s.rootOK(root) {
		return sourceResult{status: status}, nil
	}
	status.Found = true
	status.Roots = []string{root}
	files, partial, e := s.collectFiles(ctx, []string{root}, func(p string) bool { return strings.HasSuffix(p, ".jsonl") }, 20000, o.MaxFiles)
	status.Partial = partial
	if e != nil {
		return sourceResult{status: status}, e
	}
	var out []Session
	for _, f := range files {
		if ctx.Err() != nil {
			status.Partial = true
			break
		}
		if !s.fileOK(f.path) {
			continue
		}
		v := Session{Source: SourcePi, SourceLabel: "Pi"}
		truncated, _ := readLines(f.path, o.MaxFileBytes, func(b []byte) error {
			var row struct {
				Type, ID, Cwd, Timestamp, Name, ModelID string
				Message                                 struct {
					Role, Model string
					Usage       *struct{ Input, Output, CacheRead, CacheWrite int64 }
				}
			}
			if json.Unmarshal(b, &row) != nil {
				return nil
			}
			switch row.Type {
			case "session":
				v.ID = row.ID
				v.Project = cleanTitle(row.Cwd)
				v.StartedAt = parseTime(row.Timestamp)
			case "session_info":
				v.Title = cleanTitle(row.Name)
			case "model_change":
				v.Model = row.ModelID
			case "message":
				if row.Message.Role == "user" {
					v.UserTurns++
					v.Turns++
				}
				if row.Message.Role == "assistant" {
					v.AssistantTurns++
					v.Turns++
					v.Model = row.Message.Model
					if u := row.Message.Usage; u != nil {
						v.InputTokens += u.Input + u.CacheRead + u.CacheWrite
						v.OutputTokens += u.Output
						v.CacheReadTokens += u.CacheRead
						v.CacheWriteTokens += u.CacheWrite
						v.CachedTokens += u.CacheRead + u.CacheWrite
						v.TokensKnown = true
					}
				}
			}
			if t := parseTime(row.Timestamp); t != nil {
				v.UpdatedAt = t
			}
			return nil
		})
		if truncated {
			status.Partial = true
		}
		if v.ID == "" {
			continue
		}
		if v.UpdatedAt == nil {
			mod := f.mod.UTC()
			v.UpdatedAt = &mod
		}
		if v.Title == "" {
			v.Title = fallbackTitle(SourcePi, v.UpdatedAt)
		}
		out = append(out, v)
	}
	status.Sessions = len(out)
	return sourceResult{status: status, sessions: out}, nil
}
func (s *Scanner) scanCline(ctx context.Context, o Options) (sourceResult, error) {
	candidates := []string{}
	for _, base := range []string{s.Env.AppData, filepath.Join(s.Env.HomeDir, ".config")} {
		if base == "" {
			continue
		}
		for _, app := range []string{"Code", "Code - Insiders", "VSCodium", "Cursor"} {
			candidates = append(candidates, filepath.Join(base, app, "User", "globalStorage", "saoudrizwan.claude-dev"))
		}
	}
	status := SourceStatus{ID: SourceCline, Label: "Cline"}
	var out []Session
	for _, root := range candidates {
		if ctx.Err() != nil {
			status.Partial = true
			break
		}
		if !s.rootOK(root) {
			continue
		}
		status.Found = true
		status.Roots = append(status.Roots, root)
		for _, path := range []string{filepath.Join(root, "state", "taskHistory.json"), filepath.Join(root, "taskHistory.json")} {
			if !s.fileOK(path) || s.hasReparseAncestor(path) {
				continue
			}
			var rows []struct {
				ID          string `json:"id"`
				Task        string `json:"task"`
				Cwd         string `json:"cwd"`
				Model       string `json:"model"`
				TS          int64  `json:"ts"`
				TokensIn    *int64 `json:"tokensIn"`
				TokensOut   int64  `json:"tokensOut"`
				CacheReads  int64  `json:"cacheReads"`
				CacheWrites int64  `json:"cacheWrites"`
			}
			if s.boundedJSON(path, o.MaxFileBytes, &rows) != nil {
				status.Partial = true
				continue
			}
			for _, row := range rows {
				if len(out) >= o.MaxFiles {
					status.Partial = true
					break
				}
				if row.ID == "" {
					continue
				}
				v := Session{ID: row.ID, Source: SourceCline, SourceLabel: "Cline", Title: cleanTitle(row.Task), Project: cleanTitle(row.Cwd), Model: row.Model, UpdatedAt: msTime(row.TS), TokensKnown: row.TokensIn != nil, OutputTokens: row.TokensOut, CacheReadTokens: row.CacheReads, CacheWriteTokens: row.CacheWrites, CachedTokens: row.CacheReads + row.CacheWrites}
				if row.TokensIn != nil {
					v.InputTokens = *row.TokensIn + v.CachedTokens
				}
				if v.Title == "" {
					v.Title = fallbackTitle(SourceCline, v.UpdatedAt)
				}
				out = append(out, v)
			}
		}
	}
	status.Sessions = len(out)
	return sourceResult{status: status, sessions: out}, nil
}
func (s *Scanner) scanGoose(ctx context.Context, o Options) (sourceResult, error) {
	candidates := []string{filepath.Join(s.Env.HomeDir, ".local", "share", "goose", "sessions"), filepath.Join(s.Env.HomeDir, ".config", "goose", "sessions")}
	for _, base := range []string{s.Env.XDGDataHome, s.Env.AppData, s.Env.LocalAppData} {
		if base != "" {
			candidates = append(candidates, filepath.Join(base, "goose", "sessions"))
		}
	}
	status := SourceStatus{ID: SourceGoose, Label: "Goose"}
	out := []Session{}
	seen := map[string]bool{}
	for _, root := range candidates {
		if seen[root] || !s.rootOK(root) {
			continue
		}
		seen[root] = true
		status.Found = true
		status.Roots = append(status.Roots, root)
		path := filepath.Join(root, "sessions.db")
		if !s.fileOK(path) || s.hasReparseAncestor(path) {
			continue
		}
		// immutable=1 forbids even journal/SHM creation in the agent's store. A
		// nonempty WAL means the stable main-file view may omit recent sessions.
		if info, e := os.Lstat(path + "-wal"); e == nil && info.Size() > 0 {
			status.Partial = true
		}
		u := url.URL{Path: filepath.ToSlash(path)}
		db, e := sql.Open("sqlite", "file:"+u.EscapedPath()+"?mode=ro&immutable=1&_pragma=query_only(1)")
		if e != nil {
			status.Partial = true
			continue
		}
		db.SetMaxOpenConns(1)
		rows, e := db.QueryContext(ctx, `SELECT id,COALESCE(name,''),working_dir,created_at,updated_at,COALESCE(model_config_json,'{}'),accumulated_input_tokens,COALESCE(accumulated_output_tokens,0),COALESCE(accumulated_cache_read_tokens,0),COALESCE(accumulated_cache_write_tokens,0) FROM sessions ORDER BY updated_at DESC LIMIT ?`, o.MaxFiles)
		if e != nil {
			db.Close()
			status.Partial = true
			continue
		}
		for rows.Next() {
			var v Session
			var created, updated, model string
			var input sql.NullInt64
			v.Source = SourceGoose
			v.SourceLabel = "Goose"
			if rows.Scan(&v.ID, &v.Title, &v.Project, &created, &updated, &model, &input, &v.OutputTokens, &v.CacheReadTokens, &v.CacheWriteTokens) != nil {
				status.Partial = true
				continue
			}
			v.Title = cleanTitle(v.Title)
			v.Project = cleanTitle(v.Project)
			var mc struct {
				Model     string `json:"model"`
				ModelName string `json:"model_name"`
			}
			_ = json.Unmarshal([]byte(model), &mc)
			v.Model = mc.Model
			if v.Model == "" {
				v.Model = mc.ModelName
			}
			v.InputTokens = input.Int64
			v.TokensKnown = input.Valid
			v.CachedTokens = v.CacheReadTokens + v.CacheWriteTokens
			v.InputTokens += v.CachedTokens
			v.StartedAt = parseTime(created)
			v.UpdatedAt = parseTime(updated)
			if v.UpdatedAt == nil {
				if t, e := time.Parse("2006-01-02 15:04:05", updated); e == nil {
					v.UpdatedAt = &t
				}
			}
			if v.Title == "" {
				v.Title = fallbackTitle(SourceGoose, v.UpdatedAt)
			}
			out = append(out, v)
		}
		if rows.Err() != nil {
			status.Partial = true
		}
		rows.Close()
		db.Close()
	}
	status.Sessions = len(out)
	return sourceResult{status: status, sessions: out}, nil
}
