package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
