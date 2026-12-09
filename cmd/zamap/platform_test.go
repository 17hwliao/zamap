package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"agentmesh/internal/platform"
)

func TestPlatformCLIUsesMCPAndReportsToolErrors(t *testing.T) {
	var gotName string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mcp" || r.Header.Get("Authorization") != "Bearer cli-key" {
			t.Error("bad MCP request")
		}
		var in struct {
			Method string
			Params struct {
				Name      string
				Arguments json.RawMessage
			}
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.Method != "tools/call" {
			t.Error(in)
		}
		gotName = in.Params.Name
		if gotName == "missing" {
			fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{"content":[],"isError":true}}`)
		} else {
			fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"ok"}],"isError":false}}`)
		}
	}))
	defer server.Close()
	t.Setenv("ZAMAP_API_KEY", "cli-key")
	for _, test := range []struct {
		command string
		args    []string
		name    string
		want    int
	}{{"search", []string{"--url", server.URL, "hello", "world"}, "web_search", 0}, {"tool", []string{"--url", server.URL, "memory_search", `{"query":"hello"}`}, "memory_search", 0}, {"tool", []string{"--url", server.URL, "missing", `{}`}, "missing", 1}} {
		var out, err bytes.Buffer
		code := runPlatform(test.command, test.args, &out, &err)
		if code != test.want || gotName != test.name {
			t.Fatalf("%d %s %s %s", code, gotName, out.String(), err.String())
		}
	}
}
func TestSyncCLILoginCookieCSRFAndPassphrase(t *testing.T) {
	var pulled bool
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/admin/session" {
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "test"})
			fmt.Fprint(w, `{"csrf":"csrf-token"}`)
			return
		}
		if r.URL.Path != "/admin/sync/pull" || r.Header.Get("X-CSRF-Token") != "csrf-token" {
			t.Error(r.URL, r.Header)
		}
		if c, e := r.Cookie("session"); e != nil || c.Value != "test" {
			t.Error("missing session cookie")
		}
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in["passphrase"] != "secret-passphrase" {
			t.Error("missing passphrase")
		}
		pulled = true
		fmt.Fprint(w, `{"synced":true}`)
	}))
	defer s.Close()
	t.Setenv("ZAMAP_BACKUP_PASSPHRASE", "secret-passphrase")
	var out, err bytes.Buffer
	if code := runPlatform("sync", []string{"pull", "--admin-url", s.URL}, &out, &err); code != 0 || !pulled {
		t.Fatalf("%d %s %s", code, out.String(), err.String())
	}
	if strings.Contains(out.String(), "secret-passphrase") {
		t.Fatal("passphrase exposed")
	}
}

func TestUpdateAutostartAndAgentVersionsCLI(t *testing.T) {
	rel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"tag_name":"v1.2.0","html_url":"https://github.com/17hwliao/zamap/releases/tag/v1.2.0"}`)
	}))
	defer rel.Close()

	var out, errBuf bytes.Buffer
	if code := run([]string{"update", "--check", "--url", rel.URL}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "1.2.0") {
		t.Fatalf("update --check failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}

	dir := t.TempDir()
	out.Reset()
	errBuf.Reset()
	if code := run([]string{"autostart", "enable", "--dir", dir}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "autostart=true") {
		t.Fatalf("autostart enable failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
	out.Reset()
	if code := run([]string{"autostart", "disable", "--dir", dir}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "autostart=false") {
		t.Fatalf("autostart disable failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := run([]string{"agents", "versions", "--json"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "claude-code") {
		t.Fatalf("agents versions failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
}

func TestUpdateApplyCLI(t *testing.T) {
	payload := []byte("zamap-v1.5.0-cli-binary")
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])
	assetName := platform.ExpectedAssetName(runtime.GOOS, runtime.GOARCH)

	badHash := false
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/checksums.txt":
			if badHash {
				fmt.Fprintf(w, "%s  %s\n", strings.Repeat("0", 64), assetName)
				return
			}
			fmt.Fprintf(w, "%s  %s\n", hexSum, assetName)
		case "/bin":
			_, _ = w.Write(payload)
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.5.0",
				"html_url": "https://github.com/17hwliao/zamap/releases/tag/v1.5.0",
				"assets": []platform.ReleaseAsset{
					{Name: assetName, DownloadURL: srv.URL + "/bin", Size: int64(len(payload))},
					{Name: "checksums.txt", DownloadURL: srv.URL + "/checksums.txt", Size: 128},
				},
			})
		}
	}))
	defer srv.Close()

	target := filepath.Join(t.TempDir(), assetName)
	if err := os.WriteFile(target, []byte("old-cli-binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	if code := run([]string{"update", "--apply", "--endpoint", srv.URL, "--target", target}, &out, &errBuf); code != 0 {
		t.Fatalf("update --apply failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
	if !strings.Contains(out.String(), "1.5.0") || !strings.Contains(out.String(), "Restart Zamap") {
		t.Fatalf("unexpected update --apply output: %q", out.String())
	}
	got, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("target binary mismatch: %q err=%v", string(got), err)
	}

	// Bad checksum must fail and leave target untouched
	badHash = true
	target2 := filepath.Join(t.TempDir(), assetName)
	if err := os.WriteFile(target2, []byte("keep-me"), 0o755); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	if code := run([]string{"update", "--apply", "--endpoint", srv.URL, "--target", target2}, &out, &errBuf); code == 0 {
		t.Fatalf("expected bad checksum to fail, out=%q", out.String())
	}
	got2, _ := os.ReadFile(target2)
	if string(got2) != "keep-me" {
		t.Fatalf("target2 modified on bad checksum: %q", string(got2))
	}
}
