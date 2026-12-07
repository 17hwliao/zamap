package agentconfig

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWSLDiscoveryCachedAndSafe(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, ".claude", "settings.json")
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(path, []byte(`{"env":{"ANTHROPIC_MODEL":"old"}}`), 0600); e != nil {
		t.Fatal(e)
	}
	d := &WSLDiscovery{Runner: func(ctx context.Context, args ...string) ([]byte, error) {
		if args[0] == "--list" {
			return []byte("Ubuntu\r\n../escape\n"), nil
		}
		return []byte("/home/user\n172.20.0.1\n"), nil
	}, Root: func(distro, home string) string { return root }}
	done := d.Refresh(context.Background())
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("discovery stuck")
	}
	got := d.List()
	if len(got) != 1 || got[0].ID != "wsl:Ubuntu:claude-code" {
		t.Fatalf("%+v", got)
	}
	ad := d.adapters[got[0].ID]
	b, _, e := ad.edit([]byte(`{}`), Target{BaseURL: "http://127.0.0.1:18080", Model: "m"})
	if e != nil || !strings.Contains(string(b), "172.20.0.1:18080") {
		t.Fatalf("%s %v", b, e)
	}
	for _, home := range []string{"/home/../root", "/home/user/../../etc", "C:/home/user"} {
		if _, e := WSLHomePath("Ubuntu", home); e == nil {
			t.Fatal(home)
		}
	}
	if _, e := WSLHomePath("../Ubuntu", "/home/user"); e == nil {
		t.Fatal("unsafe distro")
	}
	if p, e := WSLHomePath("Ubuntu", "/home/user"); e != nil || p != `\\wsl$\Ubuntu\home\user` {
		t.Fatal(p, e)
	}
}
func TestWSLBackgroundFailureDoesNotBlockList(t *testing.T) {
	entered := make(chan struct{})
	d := &WSLDiscovery{Runner: func(ctx context.Context, _ ...string) ([]byte, error) {
		close(entered)
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 3*time.Second {
			t.Error("missing deadline")
		}
		<-ctx.Done()
		return nil, errors.New("failed")
	}}
	ctx, cancel := context.WithCancel(context.Background())
	done := d.Refresh(ctx)
	<-entered
	start := time.Now()
	for range 100 {
		_ = d.List()
	}
	if time.Since(start) > 50*time.Millisecond {
		t.Fatal("List blocked")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("runner not canceled")
	}
	if len(d.List()) != 0 {
		t.Fatal("failed probe returned states")
	}
}

func TestWSLUsesCancellableRunnerForUNCProbes(t *testing.T) {
	calls := 0
	d := &WSLDiscovery{Runner: func(ctx context.Context, args ...string) ([]byte, error) {
		calls++
		if _, ok := ctx.Deadline(); !ok {
			t.Error("missing probe deadline")
		}
		if args[0] == "--list" {
			return []byte("Ubuntu"), nil
		}
		if len(args) == 6 {
			return []byte("/home/user\n172.20.0.1\n"), nil
		}
		if !strings.Contains(args[5], "-L") || !strings.Contains(args[5], "2097153") {
			t.Error("missing bounded symlink-safe probe")
		}
		if strings.HasSuffix(args[len(args)-1], "/.claude/settings.json") {
			return []byte(`{"env":{"ANTHROPIC_MODEL":"x"}}`), nil
		}
		return nil, os.ErrNotExist
	}}
	<-d.Refresh(context.Background())
	states := d.List()
	if len(states) != 1 || calls < 3 {
		t.Fatalf("%+v calls=%d", states, calls)
	}
}

func TestWSLCodexApplyBackupAndRollback(t *testing.T) {
	root := t.TempDir()
	config := filepath.Join(root, ".codex", "config.toml")
	original := []byte("model = \"original\"\n")
	extendedWrite := func(p string, b []byte) {
		t.Helper()
		if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(p, b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	extendedWrite(config, original)
	d := &WSLDiscovery{Runner: func(ctx context.Context, args ...string) ([]byte, error) {
		if args[0] == "--list" {
			return []byte("Ubuntu"), nil
		}
		return []byte("/home/user\n172.20.0.1"), nil
	}, Root: func(string, string) string { return root }}
	<-d.Refresh(context.Background())
	previous := defaultWSL
	defaultWSL = d
	defer func() { defaultWSL = previous }()
	data := t.TempDir()
	result, e := Apply(Env{Home: root}, data, "wsl:Ubuntu:codex", Target{Model: "test/model", BaseURL: "http://127.0.0.1:18080", APIKey: "fixture"})
	if e != nil || !result.Verified {
		t.Fatalf("%+v %v", result, e)
	}
	raw, _ := os.ReadFile(config)
	if !strings.Contains(string(raw), "/home/user/.codex/agentmesh-models.json") {
		t.Fatal(string(raw))
	}
	if _, e = os.Stat(filepath.Join(root, ".codex", "agentmesh-models.json")); e != nil {
		t.Fatal(e)
	}
	backups, e := Backups(data, "wsl:Ubuntu:codex")
	if e != nil || len(backups) != 1 {
		t.Fatal(backups, e)
	}
	if _, e = Rollback(Env{Home: root}, data, "wsl:Ubuntu:codex", result.BackupID); e != nil {
		t.Fatal(e)
	}
	raw, _ = os.ReadFile(config)
	if string(raw) != string(original) {
		t.Fatal("rollback mismatch")
	}
}
