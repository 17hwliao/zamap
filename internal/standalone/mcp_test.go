package standalone_test

import (
	"agentmesh/internal/standalone"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func platformRPC(t *testing.T, server, key, method string, params any) map[string]any {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "request", "method": method, "params": params})
	r, _ := http.NewRequest("POST", server+"/mcp", bytes.NewReader(raw))
	r.Header.Set("Authorization", "Bearer "+key)
	resp, e := http.DefaultClient.Do(r)
	if e != nil {
		t.Fatal(e)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("RPC %d: %s", resp.StatusCode, b)
	}
	var out map[string]any
	if json.Unmarshal(b, &out) != nil {
		t.Fatalf("invalid RPC %s", b)
	}
	return out
}
func platformTool(t *testing.T, server, key, name string, args any) map[string]any {
	t.Helper()
	out := platformRPC(t, server, key, "tools/call", map[string]any{"name": name, "arguments": args})
	r, ok := out["result"].(map[string]any)
	if !ok {
		t.Fatal(out)
	}
	return r
}
func TestMCPAuthenticationProtocolAndSharedMemory(t *testing.T) {
	a := newApp(t, t.TempDir())
	defer a.Close(context.Background())
	key := a.LocalKeyOnce()
	data := httptest.NewServer(a.DataHandler())
	defer data.Close()
	adminServer := httptest.NewServer(a.AdminHandler())
	defer adminServer.Close()
	admin := newAdminClient(t, adminServer.URL, a.AdminToken())
	resp, e := http.Post(data.URL+"/mcp", "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatal(resp.StatusCode)
	}
	init := platformRPC(t, data.URL, key, "initialize", map[string]any{})
	if init["result"].(map[string]any)["protocolVersion"] != "2024-11-05" {
		t.Fatal(init)
	}
	list := platformRPC(t, data.URL, key, "tools/list", nil)
	if len(list["result"].(map[string]any)["tools"].([]any)) != 6 {
		t.Fatal(list)
	}
	saved := platformTool(t, data.URL, key, "memory_save", map[string]any{"content": "shared project fact", "project": "demo", "tags": []string{"fact"}})
	if saved["isError"] != false {
		t.Fatal(saved)
	}
	var m struct{ ID string }
	if json.Unmarshal([]byte(saved["content"].([]any)[0].(map[string]any)["text"].(string)), &m) != nil || m.ID == "" {
		t.Fatal(saved)
	}
	rows := admin.must("GET", "/admin/memory?project=demo", nil, 200)
	if !bytes.Contains(rows, []byte("shared project fact")) {
		t.Fatal(string(rows))
	}
	found := platformTool(t, data.URL, key, "memory_search", map[string]any{"query": "shared", "project": "demo"})
	if found["isError"] != false {
		t.Fatal(found)
	}
	denied := platformTool(t, data.URL, key, "web_fetch", map[string]any{"url": "http://127.0.0.1/secret"})
	if denied["isError"] != true || !strings.Contains(fmt.Sprint(denied), "fetch_url_forbidden") {
		t.Fatal(denied)
	}
	bad := platformTool(t, data.URL, key, "memory_save", map[string]any{"content": "x", "unexpected": true})
	if bad["isError"] != true {
		t.Fatal(bad)
	}
	notify, _ := http.NewRequest("POST", data.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"memory_delete","arguments":{"id":"`+m.ID+`"}}}`))
	notify.Header.Set("Authorization", "Bearer "+key)
	resp, e = http.DefaultClient.Do(notify)
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
	if resp.StatusCode != 202 {
		t.Fatal(resp.StatusCode)
	}
	if !bytes.Contains(admin.must("GET", "/admin/memory", nil, 200), []byte(m.ID)) {
		t.Fatal("notification executed destructive tool")
	}
	removed := platformTool(t, data.URL, key, "memory_delete", map[string]any{"id": m.ID})
	if removed["isError"] != false {
		t.Fatal(removed)
	}
	unknown := platformRPC(t, data.URL, key, "unknown", nil)
	if unknown["error"].(map[string]any)["code"] != float64(-32601) {
		t.Fatal(unknown)
	}
}
func addPlatformModel(t *testing.T, a *standalone.App, endpoint string) (string, string) {
	t.Helper()
	yes := true
	p, e := a.Manager().CreateProvider(context.Background(), standalone.ProviderInput{Slug: "platform", Name: "Platform", BaseURL: endpoint, AuthType: "bearer", APIKey: "upstream-secret"})
	if e != nil {
		t.Fatal(e)
	}
	model, e := a.Manager().CreateModel(context.Background(), p.ID, standalone.ModelInput{UpstreamID: "gpt-4o", PublicID: "platform/gpt-4o", Enabled: &yes})
	if e != nil {
		t.Fatal(e)
	}
	return p.ID, model.PublicID
}
