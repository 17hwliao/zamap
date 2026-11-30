package standalone_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agentmesh/internal/standalone"
)

func TestLocalAdminSessionNeedsNoToken(t *testing.T) {
	app := newApp(t, t.TempDir())
	defer app.Close(context.Background())
	server := httptest.NewServer(app.AdminHandler())
	defer server.Close()

	noRedirect := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	response, err := noRedirect.Get(server.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusFound || response.Header.Get("Location") != "/admin/" {
		t.Fatalf("root status=%d location=%q", response.StatusCode, response.Header.Get("Location"))
	}

	admin := newAdminClient(t, server.URL, "")
	admin.must(http.MethodGet, "/admin/state", nil, http.StatusOK)

	uiResponse, err := http.Get(server.URL + "/admin/")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(uiResponse.Body)
	uiResponse.Body.Close()
	if uiResponse.StatusCode != http.StatusOK {
		t.Fatalf("admin ui status=%d", uiResponse.StatusCode)
	}
	page := string(raw)
	if !strings.Contains(page, `class="app-shell"`) || strings.Contains(page, `id="login-form"`) {
		t.Fatal("admin ui is not the tokenless application shell")
	}
}

func TestRequireAdminTokenKeepsExplicitAuthentication(t *testing.T) {
	app, err := standalone.New(context.Background(), standalone.Config{
		DataDir:           t.TempDir(),
		DataAddr:          "127.0.0.1:0",
		AdminAddr:         "127.0.0.1:0",
		RequireAdminToken: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close(context.Background())
	server := httptest.NewServer(app.AdminHandler())
	defer server.Close()

	response, err := http.Post(
		server.URL+"/admin/session",
		"application/json",
		strings.NewReader("{}"),
	)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("empty token status=%d body=%s", response.StatusCode, raw)
	}

	admin := newAdminClient(t, server.URL, app.AdminToken())
	admin.must(http.MethodGet, "/admin/state", nil, http.StatusOK)
}

func TestAdminRejectsNonLoopbackHostHeader(t *testing.T) {
	app := newApp(t, t.TempDir())
	defer app.Close(context.Background())
	handler := app.AdminHandler()

	blocked := httptest.NewRequest(http.MethodGet, "http://attacker.example/admin/", nil)
	blocked.RemoteAddr = "127.0.0.1:54321"
	blockedRecorder := httptest.NewRecorder()
	handler.ServeHTTP(blockedRecorder, blocked)
	if blockedRecorder.Code != http.StatusForbidden {
		t.Fatalf("rebinding host status=%d body=%s", blockedRecorder.Code, blockedRecorder.Body.String())
	}

	allowed := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18081/admin/", nil)
	allowed.RemoteAddr = "127.0.0.1:54321"
	allowedRecorder := httptest.NewRecorder()
	handler.ServeHTTP(allowedRecorder, allowed)
	if allowedRecorder.Code != http.StatusOK {
		t.Fatalf("loopback host status=%d body=%s", allowedRecorder.Code, allowedRecorder.Body.String())
	}
}

func TestDataPlaneRootRedirectsLocalBrowserToApp(t *testing.T) {
	app, err := standalone.New(context.Background(), standalone.Config{
		DataDir:   t.TempDir(),
		DataAddr:  "127.0.0.1:0",
		AdminAddr: "127.0.0.1:0",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close(context.Background())
	if err := app.Start(); err != nil {
		t.Fatal(err)
	}

	noRedirect := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	response, err := noRedirect.Get(app.DataURL() + "/")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	want := app.AdminURL() + "/admin/"
	if response.StatusCode != http.StatusFound || response.Header.Get("Location") != want {
		t.Fatalf("data root status=%d location=%q want=%q", response.StatusCode, response.Header.Get("Location"), want)
	}
}
