package standalone_test

import (
	"bytes"
	"context"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentmesh/internal/agentsessions"
	"agentmesh/internal/standalone"
)

func newAppWithSessions(t *testing.T, dir string, env agentsessions.Env) *standalone.App {
	t.Helper()
	app, err := standalone.New(context.Background(), standalone.Config{
		DataDir:    dir,
		DataAddr:   "127.0.0.1:0",
		AdminAddr:  "127.0.0.1:0",
		SessionEnv: env,
	})
	if err != nil {
		t.Fatal(err)
	}
	return app
}

func writeSessionFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSessionsAdminAPIIsReadOnly(t *testing.T) {
	home := t.TempDir()
	writeSessionFixture(t, filepath.Join(home, ".claude", "projects", "demo", "sess-1.jsonl"),
		strings.Join([]string{
			`{"type":"summary","summary":"数据库迁移排查","leafUuid":"a"}`,
			`{"type":"user","sessionId":"sess-1","cwd":"C:\\work\\demo","timestamp":"2026-11-20T10:00:00Z","message":{"role":"user","content":"数据库迁移失败"}}`,
			`{"type":"assistant","sessionId":"sess-1","timestamp":"2026-11-20T10:01:00Z","message":{"role":"assistant","model":"claude-sonnet-4","usage":{"input_tokens":10,"output_tokens":2},"content":[{"type":"text","text":"ok"}]}}`,
		}, "\n"))
	writeSessionFixture(t, filepath.Join(home, ".codex", "session_index.jsonl"),
		`{"id":"codex-1","thread_name":"Codex 会话","updated_at":"2026-11-21T08:00:00Z"}`)

	dir := t.TempDir()
	app := newAppWithSessions(t, dir, agentsessions.Env{HomeDir: home})
	defer app.Close(context.Background())
	adminServer := httptest.NewServer(app.AdminHandler())
	defer adminServer.Close()
	admin := newAdminClient(t, adminServer.URL, app.AdminToken())

	raw := admin.must(http.MethodGet, "/admin/sessions", nil, http.StatusOK)
	if !bytes.Contains(raw, []byte("数据库迁移排查")) || !bytes.Contains(raw, []byte("Codex 会话")) {
		t.Fatalf("session list = %s", raw)
	}
	if !bytes.Contains(raw, []byte(`"sessions":`)) || !bytes.Contains(raw, []byte(`"sources":`)) {
		t.Fatalf("unexpected envelope: %s", raw)
	}

	raw = admin.must(http.MethodGet, "/admin/sessions?source=codex&q=Codex", nil, http.StatusOK)
	if !bytes.Contains(raw, []byte("codex-1")) || bytes.Contains(raw, []byte("sess-1")) {
		t.Fatalf("filtered list = %s", raw)
	}

	raw = admin.must(http.MethodGet, "/admin/sessions/claude-code/sess-1", nil, http.StatusOK)
	if !bytes.Contains(raw, []byte(`"session"`)) || !bytes.Contains(raw, []byte("claude-sonnet-4")) {
		t.Fatalf("session detail = %s", raw)
	}

	admin.must(http.MethodGet, "/admin/sessions/claude-code/missing", nil, http.StatusNotFound)
	admin.must(http.MethodPost, "/admin/sessions", map[string]any{}, http.StatusMethodNotAllowed)

	// The workbench must not copy prompt bodies into its own data directory.
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			// Lock files are held exclusively by the running process.
			return nil
		}
		if bytes.Contains(raw, []byte("数据库迁移失败")) {
			t.Fatalf("prompt body was persisted in %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
