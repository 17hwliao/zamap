package agentsessions

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func extendedFixture(t *testing.T, path, body string) {
	t.Helper()
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(path, []byte(body), 0600); e != nil {
		t.Fatal(e)
	}
}
func TestPiAndClineMetadataPrivacyAndCosts(t *testing.T) {
	home := t.TempDir()
	app := filepath.Join(home, "AppData")
	pi := filepath.Join(home, ".pi", "agent", "sessions", "project", "s.jsonl")
	extendedFixture(t, pi, strings.Join([]string{`{"type":"session","id":"pi-1","cwd":"/work","timestamp":"2026-12-01T00:00:00Z"}`, `{"type":"session_info","name":"Fix key sk-abcdefghijklmnopqrstuvwxyz0123456789"}`, `{"type":"message","message":{"role":"user","content":"UNEXPORTED_BODY"}}`, `{"type":"message","message":{"role":"assistant","model":"gpt-4o","usage":{"input":100,"output":10,"cacheRead":20,"cacheWrite":5}}}`}, "\n"))
	cline := filepath.Join(app, "Code", "User", "globalStorage", "saoudrizwan.claude-dev", "state", "taskHistory.json")
	extendedFixture(t, cline, `[{"id":"cline-1","task":"Fix a bug","cwd":"/work","ts":1796083200000,"tokensIn":100,"tokensOut":10,"cacheReads":20,"cacheWrites":5,"model":"gpt-4o"}]`)
	scanner := New(Env{HomeDir: home, AppData: app})
	result, e := scanner.Scan(context.Background(), Options{Sources: []string{"pi", "cline"}})
	if e != nil || len(result.Sessions) != 2 {
		t.Fatalf("%+v %v", result, e)
	}
	for _, v := range result.Sessions {
		if !v.TokensKnown || v.InputTokens != 125 || v.OutputTokens != 10 || v.EstimatedUSD == nil || *v.EstimatedUSD <= 0 {
			t.Fatalf("%+v", v)
		}
	}
	encoded, _ := json.Marshal(result)
	if strings.Contains(string(encoded), "UNEXPORTED_BODY") || strings.Contains(string(encoded), "sk-abcdefghijklmnopqrstuvwxyz") {
		t.Fatal("private content exposed", string(encoded))
	}
	before, _ := os.ReadFile(pi)
	detail, e := scanner.Detail(context.Background(), "pi", "pi-1")
	if e != nil || detail.EstimatedUSD == nil {
		t.Fatal(detail, e)
	}
	after, _ := os.ReadFile(pi)
	if string(before) != string(after) {
		t.Fatal("source changed")
	}
	scanner.IsReparsePoint = func(path string, _ os.FileInfo) bool { return strings.Contains(path, ".pi") }
	result, e = scanner.Scan(context.Background(), Options{Sources: []string{"pi"}})
	if e != nil || len(result.Sessions) != 0 {
		t.Fatal("reparse root read", result, e)
	}
}
func TestGooseReadOnlyDatabaseMetadata(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".local", "share", "goose", "sessions", "sessions.db")
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		t.Fatal(e)
	}
	db, e := sql.Open("sqlite", path)
	if e != nil {
		t.Fatal(e)
	}
	_, e = db.Exec(`CREATE TABLE sessions(id TEXT,name TEXT,working_dir TEXT,created_at TEXT,updated_at TEXT,model_config_json TEXT,accumulated_input_tokens INTEGER,accumulated_output_tokens INTEGER,accumulated_cache_read_tokens INTEGER,accumulated_cache_write_tokens INTEGER); INSERT INTO sessions VALUES('goose-1','Goose task','/work','2026-12-01T00:00:00Z','2026-12-01T00:01:00Z','{"model_name":"gpt-4o"}',100,10,20,5)`)
	if e != nil {
		t.Fatal(e)
	}
	db.Close()
	before, _ := os.ReadFile(path)
	scanner := New(Env{HomeDir: home})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	result, e := scanner.Scan(ctx, Options{Sources: []string{"goose"}})
	if e != nil || len(result.Sessions) != 1 {
		t.Fatalf("%+v %v", result, e)
	}
	if result.Sessions[0].EstimatedUSD == nil {
		t.Fatal(result.Sessions[0])
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("goose source modified")
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, e := os.Lstat(path + suffix); e == nil {
			t.Fatal("scanner wrote sidecar", suffix)
		}
	}
}
