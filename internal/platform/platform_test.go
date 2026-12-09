package platform

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

func TestFindAssetForPlatformAndParseChecksums(t *testing.T) {
	assets := []ReleaseAsset{
		{Name: "zamap-linux-arm64", DownloadURL: "https://example.com/zamap-linux-arm64", Size: 100},
		{Name: "zamap-windows-amd64.exe", DownloadURL: "https://example.com/zamap-windows-amd64.exe", Size: 200},
		{Name: "checksums.txt", DownloadURL: "https://example.com/checksums.txt", Size: 50},
	}
	bin, csum, err := FindAssetForPlatform(assets, "windows", "amd64")
	if err != nil || bin.Name != "zamap-windows-amd64.exe" || csum == nil || csum.Name != "checksums.txt" {
		t.Fatalf("unexpected windows/amd64 match: bin=%+v csum=%+v err=%v", bin, csum, err)
	}
	bin, csum, err = FindAssetForPlatform(assets, "linux", "arm64")
	if err != nil || bin.Name != "zamap-linux-arm64" || csum == nil {
		t.Fatalf("unexpected linux/arm64 match: bin=%+v csum=%+v err=%v", bin, csum, err)
	}
	if _, _, err := FindAssetForPlatform(assets, "darwin", "amd64"); err == nil {
		t.Fatal("expected error for missing darwin/amd64 asset")
	}

	h1 := strings.Repeat("a", 64)
	h2 := strings.Repeat("b", 64)
	parsed := ParseChecksums(fmt.Sprintf("# comment\n\n%s  zamap-windows-amd64.exe\n%s *./dist/zamap-linux-arm64\nbadline\nshort  bad.exe\n", h1, h2))
	if parsed["zamap-windows-amd64.exe"] != h1 || parsed["zamap-linux-arm64"] != h2 || len(parsed) != 2 {
		t.Fatalf("unexpected parsed checksums: %+v", parsed)
	}
}

func TestApplyUpdateSuccessRollbackAndValidation(t *testing.T) {
	newBin := []byte("zamap-v0.4.0-binary-content")
	sum := sha256.Sum256(newBin)
	goodHex := hex.EncodeToString(sum[:])

	var mode string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/release":
			assets := []ReleaseAsset{
				{Name: "zamap-windows-amd64.exe", DownloadURL: srv.URL + "/bin", Size: int64(len(newBin))},
				{Name: "checksums.txt", DownloadURL: srv.URL + "/checksums.txt", Size: 128},
			}
			switch mode {
			case "digest-only":
				assets = []ReleaseAsset{
					{Name: "zamap-windows-amd64.exe", DownloadURL: srv.URL + "/bin", Size: int64(len(newBin)), Digest: "sha256:" + goodHex},
				}
			case "no-checksum":
				assets = []ReleaseAsset{
					{Name: "zamap-windows-amd64.exe", DownloadURL: srv.URL + "/bin", Size: int64(len(newBin))},
				}
			case "insecure-url":
				assets = []ReleaseAsset{
					{Name: "zamap-windows-amd64.exe", DownloadURL: "http://example.com/zamap.exe", Size: int64(len(newBin)), Digest: goodHex},
				}
			case "too-large":
				assets = []ReleaseAsset{
					{Name: "zamap-windows-amd64.exe", DownloadURL: srv.URL + "/bin", Size: MaxUpdateBinaryBytes + 1, Digest: goodHex},
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":     "v0.4.0",
				"html_url":     "https://github.com/17hwliao/zamap/releases/tag/v0.4.0",
				"published_at": "2026-12-09T00:00:00Z",
				"assets":       assets,
			})
		case "/checksums.txt":
			if mode == "bad-hash" {
				fmt.Fprintf(w, "%s  zamap-windows-amd64.exe\n", strings.Repeat("0", 64))
				return
			}
			fmt.Fprintf(w, "%s  zamap-windows-amd64.exe\n", goodHex)
		case "/bin":
			_, _ = w.Write(newBin)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// 1. Happy path with checksums.txt + Windows .old backup + CleanupOldBinary
	dir := t.TempDir()
	target := filepath.Join(dir, "zamap.exe")
	origBin := []byte("zamap-v0.1.0-old")
	if err := os.WriteFile(target, origBin, 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := ApplyUpdate(context.Background(), ApplyUpdateOptions{
		CurrentVersion: "0.1.0",
		Endpoint:       srv.URL + "/release",
		TargetPath:     target,
		GOOS:           "windows",
		GOARCH:         "amd64",
		Client:         srv.Client(),
	})
	if err != nil {
		t.Fatalf("ApplyUpdate happy path failed: %v", err)
	}
	if !res.Updated || !res.RestartRequired || res.LatestVersion != "0.4.0" || res.SHA256 != goodHex || res.BackupPath != target+".old" {
		t.Fatalf("unexpected ApplyUpdate result: %+v", res)
	}
	gotNew, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(gotNew, newBin) {
		t.Fatalf("target not updated: %q err=%v", string(gotNew), err)
	}
	gotOld, err := os.ReadFile(target + ".old")
	if err != nil || !bytes.Equal(gotOld, origBin) {
		t.Fatalf("backup .old missing or mismatch: %q err=%v", string(gotOld), err)
	}
	if err := CleanupOldBinary(target); err != nil {
		t.Fatalf("CleanupOldBinary failed: %v", err)
	}
	if _, err := os.Stat(target + ".old"); !os.IsNotExist(err) {
		t.Fatalf("expected .old to be removed, stat err=%v", err)
	}
	// Idempotent cleanup when .old does not exist
	if err := CleanupOldBinary(target); err != nil {
		t.Fatalf("CleanupOldBinary idempotent failed: %v", err)
	}

	// 2. Up-to-date check (no-op)
	resSame, err := ApplyUpdate(context.Background(), ApplyUpdateOptions{
		CurrentVersion: "0.4.0",
		Endpoint:       srv.URL + "/release",
		TargetPath:     target,
		GOOS:           "windows",
		GOARCH:         "amd64",
		Client:         srv.Client(),
	})
	if err != nil || resSame.Updated || resSame.RestartRequired {
		t.Fatalf("expected no-op for same version: %+v err=%v", resSame, err)
	}

	// 3. Digest fallback without checksums.txt
	mode = "digest-only"
	if err := os.WriteFile(target, origBin, 0o755); err != nil {
		t.Fatal(err)
	}
	resDigest, err := ApplyUpdate(context.Background(), ApplyUpdateOptions{
		CurrentVersion: "0.1.0",
		Endpoint:       srv.URL + "/release",
		TargetPath:     target,
		GOOS:           "windows",
		GOARCH:         "amd64",
		Client:         srv.Client(),
	})
	if err != nil || !resDigest.Updated {
		t.Fatalf("digest fallback failed: %+v err=%v", resDigest, err)
	}

	// 4. Reject tampered/mismatched SHA-256, missing checksum, insecure URL, oversized asset
	for _, tc := range []struct {
		name     string
		testMode string
		wantErr  string
	}{
		{"bad-hash", "bad-hash", "sha256_mismatch"},
		{"no-checksum", "no-checksum", "update_checksum_missing"},
		{"insecure-url", "insecure-url", "update_download_url_insecure"},
		{"too-large", "too-large", "update_binary_too_large"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode = tc.testMode
			p := filepath.Join(t.TempDir(), "zamap.exe")
			if err := os.WriteFile(p, origBin, 0o755); err != nil {
				t.Fatal(err)
			}
			_, err := ApplyUpdate(context.Background(), ApplyUpdateOptions{
				CurrentVersion: "0.1.0",
				Endpoint:       srv.URL + "/release",
				TargetPath:     p,
				GOOS:           "windows",
				GOARCH:         "amd64",
				Client:         srv.Client(),
			})
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
			}
			after, _ := os.ReadFile(p)
			if !bytes.Equal(after, origBin) {
				t.Fatalf("original binary was modified on error: %q", string(after))
			}
		})
	}

	// 5. Rollback when second rename fails during Windows swap
	mode = ""
	rbTarget := filepath.Join(t.TempDir(), "zamap.exe")
	if err := os.WriteFile(rbTarget, origBin, 0o755); err != nil {
		t.Fatal(err)
	}
	calls := 0
	_, err = ApplyUpdate(context.Background(), ApplyUpdateOptions{
		CurrentVersion: "0.1.0",
		Endpoint:       srv.URL + "/release",
		TargetPath:     rbTarget,
		GOOS:           "windows",
		GOARCH:         "amd64",
		Client:         srv.Client(),
		renameFunc: func(oldpath, newpath string) error {
			calls++
			if calls == 1 {
				return os.Rename(oldpath, newpath)
			}
			return errors.New("simulated_rename_failure")
		},
	})
	if err == nil || !strings.Contains(err.Error(), "simulated_rename_failure") {
		t.Fatalf("expected simulated rename failure, got %v", err)
	}
	restored, err := os.ReadFile(rbTarget)
	if err != nil || !bytes.Equal(restored, origBin) {
		t.Fatalf("expected rollback to restore original binary, got %q err=%v", string(restored), err)
	}
}

func TestUpdateWatcherPeriodicAndDisabled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"tag_name":"v0.5.0","html_url":"https://github.com/17hwliao/zamap/releases/tag/v0.5.0"}`))
	}))
	defer srv.Close()

	// Disabled watcher
	disabled := NewUpdateWatcher(UpdateWatcherConfig{
		CurrentVersion:         "0.1.0",
		Endpoint:               srv.URL,
		Interval:               10 * time.Millisecond,
		DisableAutoUpdateCheck: true,
		Client:                 srv.Client(),
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	disabled.Start(ctx)
	time.Sleep(30 * time.Millisecond)
	if st := disabled.Status(); st.Enabled || st.Result != nil {
		t.Fatalf("disabled watcher should not poll: %+v", st)
	}

	// Enabled watcher with short interval
	watcher := NewUpdateWatcher(UpdateWatcherConfig{
		CurrentVersion: "0.1.0",
		Endpoint:       srv.URL,
		Interval:       15 * time.Millisecond,
		Client:         srv.Client(),
	})
	watcher.Start(ctx)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st := watcher.Status()
		if st.Result != nil && st.Result.UpdateAvailable && st.Result.LatestVersion == "0.5.0" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	st := watcher.Status()
	watcher.Stop()
	if !st.Enabled || st.Result == nil || !st.Result.UpdateAvailable || st.Result.LatestVersion != "0.5.0" || st.LastCheckedAt == "" {
		t.Fatalf("unexpected watcher status: %+v", st)
	}
}
