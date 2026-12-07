package standalone

import (
	"agentmesh/internal/agentconfig"
	"agentmesh/internal/agentsessions"
	"agentmesh/internal/catalog"
	"agentmesh/internal/identity"
	"agentmesh/internal/library"
	"agentmesh/internal/subscription"
	"context"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSubscriptionOptInAndNetworkBoundary(t *testing.T) {
	home := t.TempDir()
	cfg := Config{DataDir: t.TempDir(), Stdout: io.Discard, Stderr: io.Discard, AgentEnv: agentconfig.Env{Home: home}, SessionEnv: agentsessions.Env{HomeDir: home}, LibraryEnv: library.Env{HomeDir: home}}
	a, e := New(context.Background(), cfg)
	if e != nil {
		t.Fatal(e)
	}
	if a.SubscriptionAccounts().Enabled() {
		t.Fatal("enabled by default")
	}
	_ = a.Close(context.Background())
	cfg.DataDir = t.TempDir()
	cfg.EnableSubscriptionAdapters = true
	a, e = New(context.Background(), cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer a.Close(context.Background())
	localID, e := a.store.GetMeta(context.Background(), catalog.MetaLocalKeyID)
	if e != nil {
		t.Fatal(e)
	}
	calls := 0
	e = a.SubscriptionAccounts().Register(subscription.Account{ID: "fixture", Provider: "fixture"}, subscription.Token{Value: "test", ExpiresAt: time.Now().Add(time.Hour)}, func(context.Context) (subscription.Token, error) {
		t.Fatal("unexpected refresh")
		return subscription.Token{}, nil
	}, func(context.Context) error { return nil }, func(_ context.Context, token string, b []byte) ([]byte, error) {
		calls++
		if token != "test" {
			t.Fatal("token")
		}
		return []byte(`{"ok":true}`), nil
	})
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		kind   identity.Kind
		remote string
		status int
	}{{identity.KindAppKey, "127.0.0.1:1234", 403}, {identity.KindLocal, "192.168.1.1:1234", 403}, {identity.KindLocal, "127.0.0.1:1234", 200}} {
		r := httptest.NewRequest("POST", "/subscription/fixture", strings.NewReader(`{}`))
		r.RemoteAddr = tc.remote
		r = r.WithContext(identity.WithPrincipal(r.Context(), identity.Principal{ID: localID, Kind: tc.kind}))
		w := httptest.NewRecorder()
		a.handleSubscription(w, r)
		if w.Code != tc.status {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
	_, key, e := a.manager.CreateClientKey(context.Background(), ClientKeyInput{Name: "local"})
	if e != nil {
		t.Fatal(e)
	}
	r := httptest.NewRequest("POST", "/subscription/fixture", strings.NewReader(`{}`))
	r.RemoteAddr = "127.0.0.1:1234"
	r.Header.Set("Authorization", "Bearer "+key)
	w := httptest.NewRecorder()
	a.DataHandler().ServeHTTP(w, r)
	if w.Code != 403 || calls != 1 {
		t.Fatalf("an app key named local bypassed the boundary: %d %s", w.Code, w.Body.String())
	}
}
