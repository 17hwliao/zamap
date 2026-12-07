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
	"sync"
	"testing"
	"time"
)

func TestBillsOTLPAndImageAreWiredToGateway(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]bool{}
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen[r.URL.Path] = true
		mu.Unlock()
		w.WriteHeader(200)
	}))
	defer collector.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer upstream-secret" {
			t.Error("missing upstream credential")
		}
		if strings.HasSuffix(r.URL.Path, "/images/generations") {
			fmt.Fprint(w, `{"data":[{"b64_json":"YWJj"}]}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":20,\"prompt_tokens_details\":{\"cached_tokens\":40}}}\n\ndata: [DONE]\n\n")
	}))
	defer upstream.Close()
	a := newApp(t, t.TempDir())
	defer a.Close(context.Background())
	key := a.LocalKeyOnce()
	providerID, model := addPlatformModel(t, a, upstream.URL)
	if _, e := a.Manager().UpsertRoutingGroup(context.Background(), standalone.RoutingGroupInput{Name: "billing", Members: []standalone.RoutingMemberInput{{ModelID: a.Manager().Snapshot().Models[model].Catalog.ID}}}); e != nil {
		t.Fatal(e)
	}
	data := httptest.NewServer(a.DataHandler())
	defer data.Close()
	as := httptest.NewServer(a.AdminHandler())
	defer as.Close()
	admin := newAdminClient(t, as.URL, a.AdminToken())
	admin.must("PUT", "/admin/otlp", map[string]any{"enabled": true, "endpoint": collector.URL, "timeout_ms": 100}, 200)
	admin.must("PUT", "/admin/prices", map[string]any{"model": "gpt-4o", "currency": "USD", "input": 1, "output": 2, "cache_read": .5, "cache_write": 1.5}, 200)
	r, _ := http.NewRequest("POST", data.URL+"/v1/chat/completions", strings.NewReader(`{"model":"group/billing","stream":true,"messages":[{"role":"user","content":"hello"}]}`))
	r.Header.Set("Authorization", "Bearer "+key)
	resp, e := http.DefaultClient.Do(r)
	if e != nil {
		t.Fatal(e)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !bytes.Contains(body, []byte("[DONE]")) {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	for _, group := range []string{"key", "provider", "model", "all"} {
		raw := admin.must("GET", "/admin/bills?group_by="+group, nil, 200)
		var got struct{ Data []standalone.Bill }
		if e = json.Unmarshal(raw, &got); e != nil || len(got.Data) != 1 {
			t.Fatalf("%s %v", raw, e)
		}
		b := got.Data[0]
		if b.Usage.Input != 100 || b.Usage.Output != 20 || b.Usage.CacheRead != 40 || b.USD < .000119999 || b.USD > .000120001 || b.UnpricedRequests != 0 {
			t.Fatalf("%+v", b)
		}
		if group == "provider" && b.Provider != providerID {
			t.Fatal(b)
		}
		if group == "model" && b.Model != model {
			t.Fatalf("billed requested group instead of actual model: %+v", b)
		}
	}
	image := platformTool(t, data.URL, key, "generate_image", map[string]any{"model": model, "prompt": "a tree"})
	if image["isError"] != false || !strings.Contains(fmt.Sprint(image), "YWJj") {
		t.Fatal(image)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := seen["/v1/metrics"] && seen["/v1/traces"]
		mu.Unlock()
		if done {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("gateway request did not export OTLP")
}

func TestEncryptedSyncAcrossMachinesRekeysAndPreservesLocalAuth(t *testing.T) {
	var mu sync.Mutex
	var archive []byte
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != "user" || p != "dav-password" {
			w.WriteHeader(401)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case "PUT":
			archive, _ = io.ReadAll(r.Body)
			w.WriteHeader(201)
		case "GET":
			w.Write(archive)
		default:
			w.WriteHeader(405)
		}
	}))
	defer remote.Close()
	imageUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer upstream-secret" {
			t.Error("credential not rekeyed")
		}
		fmt.Fprint(w, `{"data":[{"url":"https://example.com/image.png"}]}`)
	}))
	defer imageUpstream.Close()
	makeApp := func() (*standalone.App, *adminClient, string, string) {
		a := newApp(t, t.TempDir())
		t.Cleanup(func() { a.Close(context.Background()) })
		key := a.LocalKeyOnce()
		ds := httptest.NewServer(a.DataHandler())
		t.Cleanup(ds.Close)
		as := httptest.NewServer(a.AdminHandler())
		t.Cleanup(as.Close)
		ad := newAdminClient(t, as.URL, a.AdminToken())
		return a, ad, ds.URL, key
	}
	a, admin, ds, key := makeApp()
	_, model := addPlatformModel(t, a, imageUpstream.URL)
	config := map[string]any{"backend": "webdav", "endpoint": remote.URL + "/backups", "username": "user", "password": "dav-password", "name": "config.zmb"}
	admin.must("PUT", "/admin/sync/config", config, 200)
	admin.must("PUT", "/admin/prices", map[string]any{"model": "custom-model", "currency": "CNY", "input": 1, "output": 2}, 200)
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer search-secret" {
			t.Error("missing search key")
		}
		fmt.Fprint(w, `{"results":[{"title":"test","url":"https://example.com"}]}`)
	}))
	defer source.Close()
	admin.must("PUT", "/admin/tools/config", map[string]any{"sources": []any{map[string]any{"kind": "custom", "endpoint": source.URL, "keys": []string{"search-secret"}}}}, 200)
	_ = platformTool(t, ds, key, "memory_save", map[string]any{"content": "portable shared memory"})
	admin.must("POST", "/admin/sync/push", map[string]string{"passphrase": "archive-passphrase"}, 200)
	mu.Lock()
	raw := append([]byte(nil), archive...)
	mu.Unlock()
	if !bytes.HasPrefix(raw, []byte("ZMB1")) || bytes.Contains(raw, []byte("upstream-secret")) || bytes.Contains(raw, []byte("portable shared memory")) {
		t.Fatal("cloud saw plaintext")
	}
	b, other, otherDS, otherKey := makeApp()
	other.must("PUT", "/admin/sync/config", config, 200)
	if e := b.SyncPull(context.Background(), "wrong"); e == nil {
		t.Fatal("wrong passphrase accepted")
	}
	if len(b.Manager().Snapshot().ModelList) != 0 {
		t.Fatal("failed pull changed config")
	}
	other.must("POST", "/admin/sync/pull", map[string]string{"passphrase": "archive-passphrase"}, 200)
	found := platformTool(t, otherDS, otherKey, "memory_search", map[string]any{"query": "portable"})
	if found["isError"] != false || !strings.Contains(fmt.Sprint(found), "portable shared memory") {
		t.Fatal(found)
	}
	image := platformTool(t, otherDS, otherKey, "generate_image", map[string]any{"model": model, "prompt": "test"})
	if image["isError"] != false {
		t.Fatal(image)
	}
	search := platformTool(t, otherDS, otherKey, "web_search", map[string]any{"query": "test"})
	if search["isError"] != false {
		t.Fatal(search)
	}
	for _, path := range []string{"/admin/sync/config", "/admin/tools/config"} {
		body := other.must("GET", path, nil, 200)
		if bytes.Contains(body, []byte("dav-password")) || bytes.Contains(body, []byte("search-secret")) {
			t.Fatal("config leaked secret", string(body))
		}
	}
	if !bytes.Contains(other.must("GET", "/admin/prices", nil, 200), []byte("custom-model")) {
		t.Fatal("custom prices missing")
	}
	var persisted string
	if e := b.Store().DB.QueryRow(`SELECT value FROM catalog_metadata WHERE key='platform/sync'`).Scan(&persisted); e != nil || strings.Contains(persisted, "dav-password") {
		t.Fatal("sync credential plaintext", e)
	}
	request, _ := http.NewRequest("POST", otherDS+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	request.Header.Set("Authorization", "Bearer "+key)
	resp, e := http.DefaultClient.Do(request)
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatal("source local key was imported")
	}
}
