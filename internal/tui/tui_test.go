package tui

import (
	"agentmesh/internal/adminclient"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestKeys(t *testing.T) {
	s := State{}
	s.Panels[0].Rows = []string{"alpha", "beta"}
	for _, k := range []string{"\x1b[B", "\x1b[B"} {
		s.Key(k)
	}
	if s.Selected != 1 {
		t.Fatal(s.Selected)
	}
	s.Key("\x1b[A")
	if s.Selected != 0 {
		t.Fatal(s.Selected)
	}
	s.Key("/")
	s.Key("b")
	if len(s.Rows()) != 1 || s.Rows()[0] != "beta" {
		t.Fatal(s.Rows())
	}
	s.Key("\b")
	s.Key("a")
	s.Key("\x1b")
	if s.Searching {
		t.Fatal("escape must exit search")
	}
	for i := 0; i < 8; i++ {
		s.Key(string(rune('1' + i)))
		if s.Tab != i || s.Query != "" {
			t.Fatalf("tab %d: %+v", i, s)
		}
	}
	s.Key("\t")
	if s.Tab != 0 {
		t.Fatal(s.Tab)
	}
	s.Key("\x1b[D")
	if s.Tab != 7 {
		t.Fatal(s.Tab)
	}
	if !s.Key("r") {
		t.Fatal("refresh")
	}
	s.Key("q")
	if !s.Quit {
		t.Fatal("quit")
	}
	s.Quit = false
	s.Key("\x03")
	if !s.Quit {
		t.Fatal("interrupt")
	}
}
func TestEveryPanelAndOnce(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]string{"name": "fixture", "api_key": "never-print", "content": "\x1b[2Junsafe"}}, "ready": true})
	}))
	defer server.Close()
	client, _ := adminclient.New(server.URL)
	var out bytes.Buffer
	if err := Run(context.Background(), Options{Client: client, Input: strings.NewReader(""), Output: &out, Once: true}); err != nil {
		t.Fatal(err)
	}
	for _, tab := range Tabs {
		if !strings.Contains(out.String(), "\n\n"+tab+"\n") {
			t.Fatal(tab)
		}
	}
	if strings.Contains(out.String(), "never-print") || strings.Contains(out.String(), "\x1b") {
		t.Fatal("snapshot must redact secrets and strip control sequences")
	}
	s := State{}
	s.Refresh(context.Background(), client)
	before := s.Panels[0].Rows
	server.Close()
	s.Refresh(context.Background(), client)
	if s.Panels[0].Error == "" || len(s.Panels[0].Rows) != len(before) {
		t.Fatal("stale data must be retained")
	}
	if !strings.Contains(s.Render(false), "Refresh failed") {
		t.Fatal(s.Render(false))
	}
	for i := range Tabs {
		s.Tab = i
		s.Panels[i].Rows = []string{"row"}
		if !strings.Contains(s.Render(true), "\x1b[H") {
			t.Fatal("ANSI renderer")
		}
	}
}
func TestInvalidOptionsAndEmpty(t *testing.T) {
	if Run(context.Background(), Options{}) == nil {
		t.Fatal("invalid options")
	}
	s := State{}
	if !strings.Contains(s.Render(false), "No entries") {
		t.Fatal("empty state")
	}
}
