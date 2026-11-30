package standalone_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentmesh/internal/standalone"
)

func TestRestoreRejectsTargetSidecars(t *testing.T) {
	source := t.TempDir()
	destination := t.TempDir()
	if err := os.WriteFile(filepath.Join(destination, "catalog.db-wal"), []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := standalone.RestoreDataDir(source, destination)
	if err == nil || !strings.Contains(err.Error(), "restore_target_sidecar_present") {
		t.Fatalf("RestoreDataDir error = %v, want restore_target_sidecar_present", err)
	}
}
