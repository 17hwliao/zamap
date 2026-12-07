package main

import (
	"agentmesh/internal/agentconfig"
	"agentmesh/internal/standalone"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProfileKeepsOpenCodeCredentialAndUninstallLock(t *testing.T) {
	home := t.TempDir()
	backup := t.TempDir()
	path := filepath.Join(home, ".config", "opencode", "opencode.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	original := []byte(`{"theme":"system"}`)
	_ = os.WriteFile(path, original, 0600)
	env := agentconfig.Env{Home: home}
	if _, err := agentconfig.Connect(env, backup, "opencode", agentconfig.Target{Model: "fixture/one", BaseURL: "http://127.0.0.1:18080", APIKey: "original-test-key"}); err != nil {
		t.Fatal(err)
	}
	if _, err := agentconfig.SaveProfile(backup, agentconfig.Profile{Name: "work"}); err != nil {
		t.Fatal(err)
	}
	if _, err := agentconfig.ApplyProfile(env, backup, "work", "http://127.0.0.1:18080", ""); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if !bytes.Contains(raw, []byte("original-test-key")) {
		t.Fatal("profile discarded credential")
	}
	if _, err := agentconfig.Disconnect(env, backup, "opencode"); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(path)
	if !bytes.Equal(raw, original) {
		t.Fatal("original config not restored")
	}
	data := t.TempDir()
	lock, err := standalone.LockForMaintenance(data)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	var out, stderr bytes.Buffer
	if runUninstall([]string{"--data-dir", data, "--purge"}, &out, &stderr) == 0 {
		t.Fatal("uninstall must refuse active data lock")
	}
}

func TestControlCommandsSessionAndPayload(t *testing.T) {
	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/admin/session" {
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "fixture", Path: "/"})
			_, _ = w.Write([]byte(`{"csrf":"fixture"}`))
			return
		}
		if _, e := r.Cookie("session"); e != nil {
			t.Error("missing session")
		}
		if r.Method != "GET" && (r.Header.Get("X-CSRF-Token") != "fixture" || r.Header.Get("Origin") == "") {
			t.Error("missing write protection")
		}
		seen = append(seen, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/admin/providers":
			if r.Method == "POST" {
				var v map[string]any
				_ = json.NewDecoder(r.Body).Decode(&v)
				if v["api_key"] != "test-key" || v["slug"] != "deepseek" {
					t.Error(v)
				}
			}
			_, _ = w.Write([]byte(`{"data":[]}`))
		case "/admin/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"internal-model","public_id":"fixture/model"}]}`))
		case "/admin/routing-groups":
			if r.Method == "POST" {
				var v struct {
					Strategy, AffinityMode string
					Members                []struct {
						ModelID string `json:"model_id"`
					}
				}
				_ = json.NewDecoder(r.Body).Decode(&v)
				if v.Strategy != "pace" || len(v.Members) != 1 || v.Members[0].ModelID != "internal-model" {
					t.Error(v)
				}
			}
			_, _ = w.Write([]byte(`{"data":[]}`))
		case "/admin/bills":
			_, _ = w.Write([]byte(`{"data":[{"model":"fixture/model","usd":1,"cny":7.2,"requests":3,"unpriced_requests":1}]}`))
		default:
			_, _ = w.Write([]byte(`{"data":[]}`))
		}
	}))
	defer server.Close()
	for _, args := range [][]string{{"provider", "add", "deepseek", "test-key"}, {"provider", "list"}, {"group", "add", "fast", "--models", "fixture/model", "--strategy", "pace", "--affinity", "turn"}, {"group", "list"}, {"quota"}, {"bills", "--currency", "CNY"}, {"tui", "--once"}} {
		var out, err bytes.Buffer
		args = append(args, "--admin-url", server.URL)
		if code := run(args, &out, &err); code != 0 {
			t.Fatal(args, code, err.String())
		}
		if args[0] == "bills" && !strings.Contains(out.String(), "7.200000 CNY") {
			t.Fatal(out.String())
		}
	}
	if len(seen) < 7 {
		t.Fatal(seen)
	}
}
func TestProviderImports(t *testing.T) {
	count := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/admin/session" {
			_, _ = w.Write([]byte(`{"csrf":"s"}`))
			return
		}
		count++
		_, _ = w.Write([]byte(`{"id":"p"}`))
	}))
	defer server.Close()
	dir := t.TempDir()
	files := map[string]string{"claude-code": `{"env":{"ANTHROPIC_BASE_URL":"https://example.invalid/v1","ANTHROPIC_API_KEY":"test"}}`, "opencode": `{"provider":{"test":{"options":{"baseURL":"https://example.invalid/v1","apiKey":"test"}}}}`}
	for source, raw := range files {
		path := filepath.Join(dir, source+".json")
		_ = os.WriteFile(path, []byte(raw), 0600)
		var out, err bytes.Buffer
		if run([]string{"provider", "import", "--from", source, "--file", path, "--admin-url", server.URL}, &out, &err) != 0 {
			t.Fatal(err.String())
		}
	}
	var out, err bytes.Buffer
	if run([]string{"provider", "import", "--from", "link", "--link", "zamap://import?slug=test&base_url=https://example.invalid/v1", "--admin-url", server.URL}, &out, &err) != 0 {
		t.Fatal(err.String())
	}
	if count != 3 {
		t.Fatal(count)
	}
}
func TestUninstallDryRunRestorePurgeAndErrors(t *testing.T) {
	home := t.TempDir()
	data := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("APPDATA", filepath.Join(home, "appdata"))
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "local"))
	t.Setenv("ZAMAP_DATA_DIR", data)
	path := filepath.Join(home, ".claude", "settings.json")
	_ = os.MkdirAll(filepath.Dir(path), 0700)
	original := []byte(`{"env":{"UNRELATED":"preserve"}}`)
	_ = os.WriteFile(path, original, 0600)
	var out, err bytes.Buffer
	if run([]string{"claude", "fixture/model", "--api-key", "local-test"}, &out, &err) != 0 {
		t.Fatal(err.String())
	}
	changed, _ := os.ReadFile(path)
	if bytes.Equal(changed, original) {
		t.Fatal("shortcut did not connect")
	}
	if run([]string{"uninstall", "--dry-run", "--purge"}, &out, &err) != 0 {
		t.Fatal(err.String())
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(after, changed) {
		t.Fatal("dry-run wrote config")
	}
	if run([]string{"uninstall", "--purge"}, &out, &err) != 0 {
		t.Fatal(err.String())
	}
	after, _ = os.ReadFile(path)
	if !bytes.Equal(after, original) {
		t.Fatal(string(after))
	}
	if _, e := os.Stat(data); !os.IsNotExist(e) {
		t.Fatal("purge")
	}
	// A malformed ledger must block deletion even when purge was requested.
	data = t.TempDir()
	_ = os.WriteFile(filepath.Join(data, "applied.json"), []byte("bad"), 0600)
	if runUninstall([]string{"--data-dir", data, "--purge"}, &out, &err) == 0 {
		t.Fatal("corrupt ledger accepted")
	}
	if _, e := os.Stat(data); e != nil {
		t.Fatal("data lost")
	}
}
func TestAliasesHelpAndURLValidation(t *testing.T) {
	for a, want := range aliases {
		if agentAlias(a) != want {
			t.Fatal(a)
		}
	}
	for _, args := range [][]string{{"help"}, {"version"}, {"web"}} {
		var out, err bytes.Buffer
		if run(args, &out, &err) != 0 || out.Len() == 0 {
			t.Fatal(args, err.String())
		}
	}
	var out, err bytes.Buffer
	if run([]string{"web", "--admin-url", "https://example.com"}, &out, &err) == 0 {
		t.Fatal("remote URL allowed")
	}
}

func TestUninstallUnwindsBothHistoricalLedgers(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("APPDATA", filepath.Join(home, "appdata"))
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "local"))
	path := filepath.Join(home, ".claude", "settings.json")
	_ = os.MkdirAll(filepath.Dir(path), 0700)
	original := []byte(`{"env":{"EXISTING":"preserve"}}`)
	_ = os.WriteFile(path, original, 0600)
	env := agentconfig.DefaultEnv()
	for i, backup := range []string{root, filepath.Join(root, "agent-backups")} {
		if _, err := agentconfig.Connect(env, backup, "claude-code", agentconfig.Target{Model: []string{"fixture/old", "fixture/new"}[i], BaseURL: "http://127.0.0.1:18080", APIKey: "test-local-key"}); err != nil {
			t.Fatal(err)
		}
	}
	var out, stderr bytes.Buffer
	if runUninstall([]string{"--data-dir", root}, &out, &stderr) != 0 {
		t.Fatal(stderr.String())
	}
	restored, _ := os.ReadFile(path)
	if !bytes.Equal(restored, original) {
		t.Fatalf("historical restore left a managed config: %s", restored)
	}
}
