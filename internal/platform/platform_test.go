package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestAutoStartAllOSInTempDir(t *testing.T) {
	for _, goos := range []string{"windows", "darwin", "linux"} {
		t.Run(goos, func(t *testing.T) {
			mgr := AutoStartManager{
				GOOS:       goos,
				TargetDir:  t.TempDir(),
				Executable: "/usr/local/bin/zamap",
				Args:       []string{"start"},
			}
			st, err := mgr.Status()
			if err != nil || st.Enabled {
				t.Fatalf("expected disabled initially: %+v err=%v", st, err)
			}
			st, err = mgr.Enable()
			if err != nil || !st.Enabled {
				t.Fatalf("Enable failed: %+v err=%v", st, err)
			}
			raw, err := os.ReadFile(st.TargetPath)
			if err != nil || !strings.Contains(string(raw), "zamap") {
				t.Fatalf("unexpected autostart file: %q err=%v", string(raw), err)
			}
			st, err = mgr.Disable()
			if err != nil || st.Enabled {
				t.Fatalf("Disable failed: %+v err=%v", st, err)
			}
		})
	}
}

func TestKeepAwakeController(t *testing.T) {
	ctrl := NewKeepAwakeController()
	var calls []bool
	ctrl.SetHook(func(enable bool) error {
		calls = append(calls, enable)
		return nil
	})
	if st := ctrl.Status(); st.Enabled {
		t.Fatal("expected initially disabled")
	}
	st, err := ctrl.SetEnabled(true)
	if err != nil || !st.Enabled {
		t.Fatalf("enable failed: %+v err=%v", st, err)
	}
	st, err = ctrl.SetEnabled(false)
	if err != nil || st.Enabled {
		t.Fatalf("disable failed: %+v err=%v", st, err)
	}
	if len(calls) != 2 || !calls[0] || calls[1] {
		t.Fatalf("unexpected hook calls: %+v", calls)
	}
}

func TestSelfUpdateCheckAndSHA256(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"tag_name": "v0.3.0",
			"html_url": "https://github.com/17hwliao/zamap/releases/tag/v0.3.0",
			"published_at": "2026-12-07T00:00:00Z",
			"assets": [{"name":"zamap-windows-amd64.exe","browser_download_url":"https://example.com/zamap.exe","size":12345}]
		}`))
	}))
	defer srv.Close()

	res, err := CheckUpdate(context.Background(), "0.1.0", srv.URL, srv.Client())
	if err != nil {
		t.Fatalf("CheckUpdate failed: %v", err)
	}
	if !res.UpdateAvailable || res.LatestVersion != "0.3.0" || len(res.Assets) != 1 {
		t.Fatalf("unexpected update result: %+v", res)
	}
	resSame, err := CheckUpdate(context.Background(), "0.3.0", srv.URL, srv.Client())
	if err != nil || resSame.UpdateAvailable {
		t.Fatalf("expected no update for same version: %+v err=%v", resSame, err)
	}

	payload := []byte("zamap-binary-payload")
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])
	if err := VerifySHA256(payload, "sha256:"+hexSum); err != nil {
		t.Fatalf("VerifySHA256 valid failed: %v", err)
	}
	if err := VerifySHA256(payload, strings.Repeat("0", 64)); err == nil {
		t.Fatal("expected VerifySHA256 mismatch error")
	}
}

func TestScanAgentCLIVersions(t *testing.T) {
	runner := func(ctx context.Context, binary string, args ...string) (string, error) {
		switch binary {
		case "claude":
			return "2.1.4 (Claude Code)", nil
		case "codex":
			return "codex-cli v0.42.0", nil
		default:
			return "", errors.New("not found")
		}
	}
	items := ScanAgentCLIVersions(context.Background(), runner)
	if len(items) < 6 {
		t.Fatalf("expected >=6 agent CLI entries, got %d", len(items))
	}
	foundClaude, foundCodex := false, false
	for _, it := range items {
		if it.UpgradeCommand == "" {
			t.Fatalf("missing upgrade command for %s", it.Agent)
		}
		if it.Agent == "claude-code" && it.Installed && it.Version == "2.1.4" {
			foundClaude = true
		}
		if it.Agent == "codex" && it.Installed && it.Version == "0.42.0" {
			foundCodex = true
		}
	}
	if !foundClaude || !foundCodex {
		t.Fatalf("expected claude and codex detected: %+v", items)
	}
}
