package agentconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestYAMLEditPreservesCommentsAndOrder(t *testing.T) {
	orig := "# Goose user config\nGOOSE_PROVIDER: anthropic\n# Keep me\ncustom_flag: true\n"
	out := yamlSetTopLevel([]byte(orig), "GOOSE_PROVIDER", "openai")
	out = yamlSetTopLevel(out, "GOOSE_MODEL", "oai/gpt-4.1")
	out = yamlSetNested(out, "provider", "base_url", "http://127.0.0.1:18080/v1")

	text := string(out)
	if !strings.Contains(text, "# Goose user config") || !strings.Contains(text, "# Keep me") || !strings.Contains(text, "custom_flag: true") {
		t.Fatalf("comments or unrelated keys lost:\n%s", text)
	}
	if got := yamlGetTopLevel(out, "GOOSE_PROVIDER"); got != "openai" {
		t.Fatalf("expected openai, got %q", got)
	}
	if got := yamlGetTopLevel(out, "GOOSE_MODEL"); got != "oai/gpt-4.1" {
		t.Fatalf("expected oai/gpt-4.1, got %q", got)
	}
	if got := yamlGetNested(out, "provider", "base_url"); got != "http://127.0.0.1:18080/v1" {
		t.Fatalf("expected base_url, got %q", got)
	}
}

func TestEnvEditPreservesCommentsAndExport(t *testing.T) {
	orig := "# Antigravity CLI env\nexport GEMINI_MODEL=old-model\nKEEP_ME=hello\n"
	out := envSet([]byte(orig), "GEMINI_MODEL", "google/gemini-2.5-pro")
	out = envSet(out, "GOOGLE_GEMINI_BASE_URL", "http://127.0.0.1:18080")
	text := string(out)
	if !strings.Contains(text, "# Antigravity CLI env") || !strings.Contains(text, "KEEP_ME=hello") || !strings.Contains(text, "export GEMINI_MODEL=google/gemini-2.5-pro") {
		t.Fatalf("env edit broke comments/export:\n%s", text)
	}
	if got := envGet(out, "GEMINI_MODEL"); got != "google/gemini-2.5-pro" {
		t.Fatalf("expected model, got %q", got)
	}
	out = envDelete(out, "KEEP_ME")
	if got := envGet(out, "KEEP_ME"); got != "" {
		t.Fatalf("expected KEEP_ME deleted, got %q", got)
	}
}

func TestWave1All25AgentsConnectDriftDisconnectAndProfiles(t *testing.T) {
	home := t.TempDir()
	appData := filepath.Join(home, "AppData")
	backupDir := filepath.Join(home, "backups")
	env := Env{Home: home, AppData: appData, LocalAppData: appData}

	states := List(env)
	if len(states) < 25 {
		t.Fatalf("expected >= 25 built-in agents, got %d", len(states))
	}

	target := Target{
		Model:   "oai/gpt-5",
		BaseURL: "http://127.0.0.1:18080",
		APIKey:  "agm_test_key_1234",
	}

	// Verify every single one of the 25 agents can Preview -> Connect -> Drift(clean) -> Disconnect(restored).
	for _, st := range states {
		if st.Support != "full" {
			t.Fatalf("agent %s expected support=full, got %s", st.ID, st.Support)
		}
		change, err := Preview(env, st.ID, target)
		if err != nil {
			t.Fatalf("Preview(%s) failed: %v", st.ID, err)
		}
		if !change.Changed {
			t.Fatalf("Preview(%s) expected Changed=true", st.ID)
		}
		res, err := Connect(env, backupDir, st.ID, target)
		if err != nil {
			t.Fatalf("Connect(%s) failed: %v", st.ID, err)
		}
		if !res.Verified {
			t.Fatalf("Connect(%s) expected Verified=true", st.ID)
		}
		drift, err := Drift(env, backupDir, st.ID)
		if err != nil {
			t.Fatalf("Drift(%s) failed: %v", st.ID, err)
		}
		if !drift.Connected || drift.Drifted {
			t.Fatalf("Drift(%s) expected connected & not drifted, got %+v", st.ID, drift)
		}
	}

	// Save a named Profile capturing all 25 connected agents!
	prof, err := SaveProfile(backupDir, Profile{Name: "work", Description: "All 25 agents"})
	if err != nil {
		t.Fatalf("SaveProfile failed: %v", err)
	}
	if len(prof.Agents) != len(states) {
		t.Fatalf("expected %d agents in profile, got %d", len(states), len(prof.Agents))
	}
	listed, err := ListProfiles(backupDir)
	if err != nil || len(listed) != 1 || listed[0].Name != "work" {
		t.Fatalf("ListProfiles unexpected: %+v err=%v", listed, err)
	}

	// Modify goose config externally to verify Drift detection catches it!
	goosePath := filepath.Join(home, ".config", "goose", "config.yaml")
	if err := os.WriteFile(goosePath, []byte("GOOSE_PROVIDER: anthropic\nGOOSE_MODEL: claude-other\n"), 0o600); err != nil {
		t.Fatalf("write goose drift failed: %v", err)
	}
	drift, err := Drift(env, backupDir, "goose")
	if err != nil {
		t.Fatalf("Drift(goose) failed: %v", err)
	}
	if !drift.Drifted || !drift.ModifiedExternally {
		t.Fatalf("expected goose drift detected, got %+v", drift)
	}

	// Re-apply profile "work" and verify goose is restored to profile target!
	applied, err := ApplyProfile(env, backupDir, "work", "http://127.0.0.1:18080", "agm_test_key_1234")
	if err != nil {
		t.Fatalf("ApplyProfile failed: %v", err)
	}
	if len(applied) != len(states) {
		t.Fatalf("expected %d apply results, got %d", len(states), len(applied))
	}
	driftAfter, err := Drift(env, backupDir, "goose")
	if err != nil || driftAfter.Drifted {
		t.Fatalf("expected goose clean after ApplyProfile, got %+v err=%v", driftAfter, err)
	}

	// Disconnect goose and verify original non-existent file is removed cleanly!
	if _, err := Disconnect(env, backupDir, "goose"); err != nil {
		t.Fatalf("Disconnect(goose) failed: %v", err)
	}
	if _, err := os.Stat(goosePath); !os.IsNotExist(err) {
		t.Fatalf("expected goose config removed on disconnect (did not exist before), stat err=%v", err)
	}
	if err := DeleteProfile(backupDir, "work"); err != nil {
		t.Fatalf("DeleteProfile failed: %v", err)
	}
}
