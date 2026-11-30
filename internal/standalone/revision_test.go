package standalone_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestS1AProviderRevisionConflictIsRejected(t *testing.T) {
	app := newApp(t, t.TempDir())
	t.Cleanup(func() {
		if err := app.Close(context.Background()); err != nil {
			t.Errorf("close app: %v", err)
		}
	})
	adminServer := httptest.NewServer(app.AdminHandler())
	t.Cleanup(adminServer.Close)
	admin := newAdminClient(t, adminServer.URL, app.AdminToken())

	raw := admin.must(http.MethodPost, "/admin/providers", map[string]any{
		"slug": "revision", "name": "Before", "base_url": "https://revision.example/v1",
		"auth_type": "bearer", "api_key": "test-key",
	}, http.StatusCreated)
	var created map[string]any
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}
	id, _ := created["id"].(string)
	revision, ok := created["revision"].(float64)
	if id == "" || !ok || revision < 1 {
		t.Fatalf("invalid create response: %s", raw)
	}

	admin.must(http.MethodPatch, "/admin/providers/"+id, map[string]any{
		"name": "First update", "revision": int(revision),
	}, http.StatusOK)

	status, body := admin.do(http.MethodPatch, "/admin/providers/"+id, map[string]any{
		"name": "Stale update", "revision": int(revision),
	})
	if status != http.StatusConflict {
		t.Fatalf("stale revision status=%d body=%s, want 409", status, body)
	}

	raw = admin.must(http.MethodGet, "/admin/providers/"+id, nil, http.StatusOK)
	var current map[string]any
	if err := json.Unmarshal(raw, &current); err != nil {
		t.Fatal(err)
	}
	if current["name"] != "First update" {
		t.Fatalf("stale update changed provider name: %s", raw)
	}
}
