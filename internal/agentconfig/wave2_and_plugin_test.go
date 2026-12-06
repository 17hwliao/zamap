package agentconfig

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFull103BuiltinAgentsContractAndPluginAgent(t *testing.T) {
	home := t.TempDir()
	appData := filepath.Join(home, "AppData")
	backupDir := filepath.Join(home, "backups")
	env := Env{Home: home, AppData: appData, LocalAppData: appData}

	states := List(env)
	if len(states) < 100 {
		t.Fatalf("expected >= 100 built-in Magpie-parity agents, got %d", len(states))
	}

	target := Target{
		Model:   "oai/gpt-5",
		BaseURL: "http://127.0.0.1:18080",
		APIKey:  "agm_full_test_key",
	}

	seenIDs := map[string]bool{}
	for _, st := range states {
		if seenIDs[st.ID] {
			t.Fatalf("duplicate built-in agent ID: %s", st.ID)
		}
		seenIDs[st.ID] = true
		res, err := Connect(env, backupDir, st.ID, target)
		if err != nil {
			t.Fatalf("Connect(%s) failed: %v", st.ID, err)
		}
		if !res.Verified {
			t.Fatalf("Connect(%s) not verified", st.ID)
		}
		drift, err := Drift(env, backupDir, st.ID)
		if err != nil || !drift.Connected || drift.Drifted {
			t.Fatalf("Drift(%s) unexpected: %+v err=%v", st.ID, drift, err)
		}
		if _, err := Disconnect(env, backupDir, st.ID); err != nil {
			t.Fatalf("Disconnect(%s) failed: %v", st.ID, err)
		}
	}

	// Test passive UA matching
	if id, _, ok := MatchClientByUA("LobeHub/1.50.0"); !ok || id != "lobehub" {
		t.Fatalf("expected lobehub UA match, got id=%q ok=%v", id, ok)
	}
	if len(PassiveClients()) < 15 {
		t.Fatalf("expected >= 15 passive clients, got %d", len(PassiveClients()))
	}

	// Test declarative Plugin Agent loading and lifecycle
	pluginDir := filepath.Join(home, "agent-plugins")
	if err := os.MkdirAll(pluginDir, 0o700); err != nil {
		t.Fatalf("mkdir pluginDir failed: %v", err)
	}
	manifest := `{
  "id": "my-custom-agent",
  "name": "My Custom Agent",
  "protocol": "openai-chat",
  "format": "yaml",
  "config_path": ".my-custom/config.yaml",
  "section": "llm"
}`
	if err := os.WriteFile(filepath.Join(pluginDir, "my-custom.json"), []byte(manifest), 0o600); err != nil {
		t.Fatalf("write plugin manifest failed: %v", err)
	}
	defer ClearPluginAgents()
	loaded, err := LoadPluginAgents(pluginDir)
	if err != nil || len(loaded) != 1 || loaded[0].ID != "my-custom-agent" {
		t.Fatalf("LoadPluginAgents unexpected: %+v err=%v", loaded, err)
	}
	res, err := Connect(env, backupDir, "my-custom-agent", target)
	if err != nil || !res.Verified {
		t.Fatalf("Connect(my-custom-agent) failed: res=%+v err=%v", res, err)
	}
	if _, err := Disconnect(env, backupDir, "my-custom-agent"); err != nil {
		t.Fatalf("Disconnect(my-custom-agent) failed: %v", err)
	}
}
