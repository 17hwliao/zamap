package standalone_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentmesh/internal/library"
	"agentmesh/internal/standalone"
)

func newAppWithLibrary(t *testing.T, dir string, env library.Env) *standalone.App {
	t.Helper()
	app, err := standalone.New(context.Background(), standalone.Config{
		DataDir: dir, DataAddr: "127.0.0.1:0", AdminAddr: "127.0.0.1:0",
		LibraryEnv: env,
	})
	if err != nil {
		t.Fatal(err)
	}
	return app
}

func libraryFixtureHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	for _, dir := range []string{".codex", ".claude", ".gemini", ".config/opencode"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

func TestLibraryAdminLifecycle(t *testing.T) {
	home := libraryFixtureHome(t)
	agentFile := filepath.Join(home, ".codex", "AGENTS.md")
	dataDir := t.TempDir()
	env := library.Env{HomeDir: home}

	app := newAppWithLibrary(t, dataDir, env)
	adminServer := httptest.NewServer(app.AdminHandler())
	defer adminServer.Close()
	admin := newAdminClient(t, adminServer.URL, app.AdminToken())

	raw := admin.must(http.MethodGet, "/admin/library", nil, http.StatusOK)
	var view struct {
		Assets   []any `json:"assets"`
		Bindings []any `json:"bindings"`
		Targets  []struct {
			ID        string `json:"id"`
			Available bool   `json:"available"`
		} `json:"targets"`
	}
	if err := json.Unmarshal(raw, &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Assets) != 0 || len(view.Bindings) != 0 || len(view.Targets) != 4 {
		t.Fatalf("initial view = %s", raw)
	}
	for _, target := range view.Targets {
		if !target.Available {
			t.Fatalf("target unavailable: %+v", target)
		}
	}

	admin.must(http.MethodPost, "/admin/library", map[string]any{
		"name": "bad", "content": "x <!-- agentmesh:begin other --> y",
	}, http.StatusUnprocessableEntity)

	created := admin.must(http.MethodPost, "/admin/library", map[string]any{
		"kind": "instruction", "name": "团队规则", "description": "统一回答风格",
		"content": "始终使用简体中文回答。\n不要编造命令输出。",
	}, http.StatusCreated)
	var createdPayload struct {
		Asset struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Enabled bool   `json:"enabled"`
		} `json:"asset"`
	}
	if err := json.Unmarshal(created, &createdPayload); err != nil {
		t.Fatal(err)
	}
	if createdPayload.Asset.ID == "" || !createdPayload.Asset.Enabled {
		t.Fatalf("created = %s", created)
	}
	assetID := createdPayload.Asset.ID

	admin.must(http.MethodPost, "/admin/library", map[string]any{
		"name": "团队规则", "content": "重复名称",
	}, http.StatusConflict)

	preview := admin.must(http.MethodPost, "/admin/library/"+assetID+"/preview",
		map[string]any{"agent": "codex"}, http.StatusOK)
	if !bytes.Contains(preview, []byte(`"created":true`)) || !bytes.Contains(preview, []byte("始终使用简体中文回答")) {
		t.Fatalf("preview = %s", preview)
	}
	if _, err := os.Stat(agentFile); !os.IsNotExist(err) {
		t.Fatalf("preview wrote file: %v", err)
	}

	admin.must(http.MethodPost, "/admin/library/"+assetID+"/apply",
		map[string]any{"agents": []string{"codex"}, "confirm": false}, http.StatusUnprocessableEntity)
	applied := admin.must(http.MethodPost, "/admin/library/"+assetID+"/apply",
		map[string]any{"agents": []string{"codex"}, "confirm": true}, http.StatusOK)
	if !bytes.Contains(applied, []byte(`"agent_id":"codex"`)) {
		t.Fatalf("apply = %s", applied)
	}
	written, err := os.ReadFile(agentFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(written), "<!-- agentmesh:begin "+assetID+" -->") {
		t.Fatalf("written = %q", written)
	}

	raw = admin.must(http.MethodGet, "/admin/library", nil, http.StatusOK)
	if !bytes.Contains(raw, []byte(`"agent_id":"codex"`)) || !bytes.Contains(raw, []byte(`"created_file":true`)) {
		t.Fatalf("bindings = %s", raw)
	}

	admin.must(http.MethodPatch, "/admin/library/"+assetID, map[string]any{"enabled": false}, http.StatusOK)
	admin.must(http.MethodPost, "/admin/library/"+assetID+"/apply",
		map[string]any{"agents": []string{"codex"}, "confirm": true}, http.StatusUnprocessableEntity)
	admin.must(http.MethodPatch, "/admin/library/"+assetID, map[string]any{"enabled": true}, http.StatusOK)

	app.Close(context.Background())
	app = newAppWithLibrary(t, dataDir, env)
	defer app.Close(context.Background())
	adminServer2 := httptest.NewServer(app.AdminHandler())
	defer adminServer2.Close()
	admin = newAdminClient(t, adminServer2.URL, app.AdminToken())
	raw = admin.must(http.MethodGet, "/admin/library", nil, http.StatusOK)
	if !bytes.Contains(raw, []byte("团队规则")) || !bytes.Contains(raw, []byte(`"agent_id":"codex"`)) {
		t.Fatalf("restart lost library state: %s", raw)
	}

	admin.must(http.MethodPost, "/admin/library/"+assetID+"/rollback",
		map[string]any{"agents": []string{"codex"}}, http.StatusOK)
	if _, err := os.Stat(agentFile); !os.IsNotExist(err) {
		t.Fatalf("rollback did not remove created file: %v", err)
	}
	raw = admin.must(http.MethodGet, "/admin/library", nil, http.StatusOK)
	if bytes.Contains(raw, []byte(`"agent_id":"codex"`)) {
		t.Fatalf("rollback left binding: %s", raw)
	}

	admin.must(http.MethodDelete, "/admin/library/"+assetID, nil, http.StatusNoContent)
	raw = admin.must(http.MethodGet, "/admin/library", nil, http.StatusOK)
	if bytes.Contains(raw, []byte("团队规则")) {
		t.Fatalf("asset not deleted: %s", raw)
	}
}

func TestLibraryRollbackRejectsManualEdit(t *testing.T) {
	home := libraryFixtureHome(t)
	env := library.Env{HomeDir: home}
	app := newAppWithLibrary(t, t.TempDir(), env)
	defer app.Close(context.Background())
	adminServer := httptest.NewServer(app.AdminHandler())
	defer adminServer.Close()
	admin := newAdminClient(t, adminServer.URL, app.AdminToken())

	created := admin.must(http.MethodPost, "/admin/library", map[string]any{
		"name": "手工修改", "content": "原始内容",
	}, http.StatusCreated)
	var payload struct {
		Asset struct {
			ID string `json:"id"`
		} `json:"asset"`
	}
	if err := json.Unmarshal(created, &payload); err != nil {
		t.Fatal(err)
	}
	admin.must(http.MethodPost, "/admin/library/"+payload.Asset.ID+"/apply",
		map[string]any{"agents": []string{"claude-code"}, "confirm": true}, http.StatusOK)

	path := filepath.Join(home, ".claude", "CLAUDE.md")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(string(raw), "原始内容", "手工内容")), 0o644); err != nil {
		t.Fatal(err)
	}
	conflict := admin.must(http.MethodPost, "/admin/library/"+payload.Asset.ID+"/rollback",
		map[string]any{"agents": []string{"claude-code"}}, http.StatusConflict)
	if !bytes.Contains(conflict, []byte("library_block_modified")) {
		t.Fatalf("conflict = %s", conflict)
	}
	admin.must(http.MethodPost, "/admin/library/"+payload.Asset.ID+"/rollback",
		map[string]any{"agents": []string{"claude-code"}, "force": true}, http.StatusOK)
}
