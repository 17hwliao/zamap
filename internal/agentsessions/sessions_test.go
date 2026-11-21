package agentsessions_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"agentmesh/internal/agentsessions"
)

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mustWriteZstd(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	var buffer bytes.Buffer
	writer, err := zstd.NewWriter(&buffer, zstd.WithEncoderConcurrency(1))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buffer.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func findByID(t *testing.T, result agentsessions.Result, source, id string) agentsessions.Session {
	t.Helper()
	for _, session := range result.Sessions {
		if session.Source == source && session.ID == id {
			return session
		}
	}
	t.Fatalf("session %s/%s not found in %+v", source, id, result.Sessions)
	return agentsessions.Session{}
}

func TestScanClaudeCodeSummaryUsageAndResume(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".claude", "projects", "C--work-demo", "sess-1.jsonl")
	mustWrite(t, path, strings.Join([]string{
		`{"type":"summary","summary":"修复登录回调","leafUuid":"a"}`,
		`{"type":"user","sessionId":"sess-1","cwd":"C:\\work\\demo","timestamp":"2026-11-20T10:00:00Z","message":{"role":"user","content":"检查登录回调"}}`,
		`{"type":"assistant","sessionId":"sess-1","timestamp":"2026-11-20T10:01:00Z","message":{"role":"assistant","model":"claude-sonnet-4","usage":{"input_tokens":100,"output_tokens":20,"cache_read_input_tokens":50,"cache_creation_input_tokens":5},"content":[{"type":"text","text":"ok"}]}}`,
	}, "\n"))

	scanner := agentsessions.New(agentsessions.Env{HomeDir: home})
	result, err := scanner.Scan(context.Background(), agentsessions.Options{Sources: []string{agentsessions.SourceClaudeCode}})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Sources) != 1 || !result.Sources[0].Found {
		t.Fatalf("source status = %+v", result.Sources)
	}
	session := findByID(t, result, agentsessions.SourceClaudeCode, "sess-1")
	if session.Title != "修复登录回调" {
		t.Fatalf("title = %q", session.Title)
	}
	if session.Turns != 2 || session.UserTurns != 1 || session.AssistantTurns != 1 {
		t.Fatalf("turn counts = %+v", session)
	}
	if !session.TokensKnown || session.InputTokens != 100 || session.OutputTokens != 20 || session.CachedTokens != 55 {
		t.Fatalf("usage = %+v", session)
	}
	if session.Model != "claude-sonnet-4" || session.Project != `C:\work\demo` {
		t.Fatalf("metadata = %+v", session)
	}
	if session.ResumeCommand != "claude --resume sess-1" {
		t.Fatalf("resume = %q", session.ResumeCommand)
	}
	if session.UpdatedAt == nil || !session.UpdatedAt.Equal(time.Date(2026, 11, 20, 10, 1, 0, 0, time.UTC)) {
		t.Fatalf("updated_at = %v", session.UpdatedAt)
	}
}

func TestScanClaudeCodeRedactsSecretsInTitle(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".claude", "projects", "demo", "sess-secret.jsonl")
	mustWrite(t, path, strings.Join([]string{
		`{"type":"user","sessionId":"sess-secret","cwd":"C:\\work\\demo","timestamp":"2026-11-20T10:00:00Z","message":{"role":"user","content":"这个 key sk-abcdefghijklmnop123456 为什么失效"}}`,
		`{"type":"assistant","sessionId":"sess-secret","timestamp":"2026-11-20T10:01:00Z","message":{"role":"assistant","model":"m","usage":{"input_tokens":1,"output_tokens":1},"content":[{"type":"text","text":"ok"}]}}`,
	}, "\n"))

	result, err := agentsessions.New(agentsessions.Env{HomeDir: home}).Scan(
		context.Background(), agentsessions.Options{Sources: []string{agentsessions.SourceClaudeCode}})
	if err != nil {
		t.Fatal(err)
	}
	session := findByID(t, result, agentsessions.SourceClaudeCode, "sess-secret")
	if strings.Contains(session.Title, "sk-abcdefghijklmnop123456") {
		t.Fatalf("title leaked secret: %q", session.Title)
	}
	if !strings.Contains(session.Title, "***") {
		t.Fatalf("title was not redacted: %q", session.Title)
	}
}

func TestScanCodexIndexDedupesAndDetailReadsRollout(t *testing.T) {
	home := t.TempDir()
	const id = "01a1fd38-761c-76b0-b525-f62c1174e86c"
	mustWrite(t, filepath.Join(home, ".codex", "session_index.jsonl"), strings.Join([]string{
		`{"id":"` + id + `","thread_name":"旧标题","updated_at":"2026-11-20T08:00:00Z"}`,
		`{"id":"` + id + `","thread_name":"新标题","updated_at":"2026-11-21T08:00:00Z"}`,
		`{"id":"second","thread_name":"第二个会话","updated_at":"2026-11-19T08:00:00Z"}`,
	}, "\n"))
	mustWriteZstd(t, filepath.Join(home, ".codex", "sessions", "2026", "11", "21", "rollout-x-"+id+".jsonl.zst"),
		`{"type":"session_meta","payload":{"cwd":"C:\\work\\codex","cli_version":"1.0"}}`+"\n"+
			`{"type":"turn_context","payload":{"model":"gpt-5.6-sol"}}`+"\n")

	scanner := agentsessions.New(agentsessions.Env{HomeDir: home})
	result, err := scanner.Scan(context.Background(), agentsessions.Options{Sources: []string{agentsessions.SourceCodex}})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Sessions) != 2 {
		t.Fatalf("sessions = %+v", result.Sessions)
	}
	session := findByID(t, result, agentsessions.SourceCodex, id)
	if session.Title != "新标题" {
		t.Fatalf("dedupe kept %q", session.Title)
	}
	if session.ResumeCommand != "codex resume "+id {
		t.Fatalf("resume = %q", session.ResumeCommand)
	}
	detail, err := scanner.Detail(context.Background(), agentsessions.SourceCodex, id)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Project != `C:\work\codex` || detail.Model != "gpt-5.6-sol" {
		t.Fatalf("detail = %+v", detail)
	}
}

func TestScanGeminiAndOpenCode(t *testing.T) {
	home := t.TempDir()
	mustWrite(t, filepath.Join(home, ".gemini", "tmp", "projhash", "chats", "session-2026-11-20T10-00-00-abc.jsonl"),
		strings.Join([]string{
			`{"sessionId":"gem-1","projectHash":"projhash","startTime":"2026-11-20T10:00:00Z","lastUpdated":"2026-11-20T10:05:00Z","kind":"chat"}`,
			`{"id":"m1","timestamp":"2026-11-20T10:00:00Z","type":"user","content":"你好"}`,
			`{"id":"m2","timestamp":"2026-11-20T10:00:05Z","type":"gemini","content":"你好"}`,
			`{"$set":{"lastUpdated":"2026-11-20T10:05:00Z"}}`,
		}, "\n"))

	xdg := t.TempDir()
	mustWrite(t, filepath.Join(xdg, "opencode", "storage", "session", "proj", "ses_1.json"),
		`{"id":"ses_1","directory":"C:\\work\\oc","title":"重构路由","time":{"created":1763680800000,"updated":1763684400000}}`)

	scanner := agentsessions.New(agentsessions.Env{HomeDir: home, XDGDataHome: xdg})
	result, err := scanner.Scan(context.Background(), agentsessions.Options{})
	if err != nil {
		t.Fatal(err)
	}
	gemini := findByID(t, result, agentsessions.SourceGeminiCLI, "gem-1")
	if gemini.Title != "你好" || gemini.Turns != 2 || gemini.ResumeCommand != "" || gemini.ResumeHint == "" {
		t.Fatalf("gemini = %+v", gemini)
	}
	openCode := findByID(t, result, agentsessions.SourceOpenCode, "ses_1")
	if openCode.Title != "重构路由" || openCode.Project != `C:\work\oc` ||
		openCode.ResumeCommand != "opencode --session ses_1" {
		t.Fatalf("opencode = %+v", openCode)
	}
	if openCode.UpdatedAt == nil || openCode.UpdatedAt.UnixMilli() != 1763684400000 {
		t.Fatalf("opencode updated = %v", openCode.UpdatedAt)
	}
}

func TestScanRejectsReparseRoot(t *testing.T) {
	home := t.TempDir()
	mustWrite(t, filepath.Join(home, "junction", ".claude", "projects", "p", "s.jsonl"),
		`{"type":"user","sessionId":"s","timestamp":"2026-11-20T10:00:00Z","message":{"role":"user","content":"x"}}`)
	scanner := agentsessions.New(agentsessions.Env{HomeDir: filepath.Join(home, "junction")})
	scanner.IsReparsePoint = func(path string, _ os.FileInfo) bool {
		return strings.Contains(strings.ToLower(path), "junction")
	}
	result, err := scanner.Scan(context.Background(), agentsessions.Options{Sources: []string{agentsessions.SourceClaudeCode}})
	if err != nil {
		t.Fatal(err)
	}
	if result.Sources[0].Found || len(result.Sessions) != 0 {
		t.Fatalf("reparse root accepted: %+v", result)
	}
}

func TestScanCapsFilesAndReportsPartial(t *testing.T) {
	home := t.TempDir()
	for _, name := range []string{"a", "b", "c"} {
		mustWrite(t, filepath.Join(home, ".claude", "projects", "p", name+".jsonl"),
			`{"type":"user","sessionId":"`+name+`","timestamp":"2026-11-20T10:00:00Z","message":{"role":"user","content":"`+name+`"}}`)
	}
	result, err := agentsessions.New(agentsessions.Env{HomeDir: home}).Scan(
		context.Background(), agentsessions.Options{Sources: []string{agentsessions.SourceClaudeCode}, MaxFiles: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Partial || !result.Sources[0].Partial {
		t.Fatalf("expected partial result: %+v", result)
	}
	if len(result.Sessions) != 1 {
		t.Fatalf("sessions = %d", len(result.Sessions))
	}
}

func TestScanDeadlineAndQuery(t *testing.T) {
	home := t.TempDir()
	mustWrite(t, filepath.Join(home, ".claude", "projects", "p", "s.jsonl"),
		`{"type":"user","sessionId":"s","timestamp":"2026-11-20T10:00:00Z","message":{"role":"user","content":"数据库迁移"}}`)
	expired, cancel := context.WithCancel(context.Background())
	cancel()
	result, err := agentsessions.New(agentsessions.Env{HomeDir: home}).Scan(
		expired, agentsessions.Options{Sources: []string{agentsessions.SourceClaudeCode}})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Partial || len(result.Warnings) == 0 {
		t.Fatalf("expected deadline partial: %+v", result)
	}

	result, err = agentsessions.New(agentsessions.Env{HomeDir: home}).Scan(
		context.Background(), agentsessions.Options{Sources: []string{agentsessions.SourceClaudeCode}, Query: "迁移"})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Sessions) != 1 || result.Sessions[0].Title != "数据库迁移" {
		t.Fatalf("query result = %+v", result.Sessions)
	}
	result, err = agentsessions.New(agentsessions.Env{HomeDir: home}).Scan(
		context.Background(), agentsessions.Options{Sources: []string{agentsessions.SourceClaudeCode}, Query: "不存在"})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Sessions) != 0 {
		t.Fatalf("unexpected query match: %+v", result.Sessions)
	}
}

func TestResultJSONUsesEmptyArray(t *testing.T) {
	result, err := agentsessions.New(agentsessions.Env{HomeDir: t.TempDir()}).Scan(context.Background(), agentsessions.Options{})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(`"sessions":null`)) {
		t.Fatalf("sessions encoded as null: %s", raw)
	}
}
