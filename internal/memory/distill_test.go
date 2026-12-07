package memory

import (
	"context"
	"path/filepath"
	"testing"

	"agentmesh/internal/catalog"
)

func TestDistillExtractsAndDeduplicates(t *testing.T) {
	catStore, err := catalog.Open(filepath.Join(t.TempDir(), "mem.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer catStore.Close()
	store, err := New(context.Background(), catStore.DB)
	if err != nil {
		t.Fatal(err)
	}

	// Pre-existing memory to test deduplication
	if _, err := store.Save(context.Background(), Memory{
		Project: "zamap",
		Agent:   "claude-code",
		Content: "Always keep go.mod zero new dependencies",
		Tags:    []string{"rule"},
	}); err != nil {
		t.Fatal(err)
	}

	mockLLM := func(ctx context.Context, prompt string) (string, error) {
		return "```json\n[\n" +
			"  {\"content\":\"Always keep   go.mod zero new dependencies\",\"tags\":[\"rule\"]},\n" +
			"  {\"content\":\"Use PowerShell syntax on Windows\",\"tags\":[\"env\",\"windows\"]}\n" +
			"]\n```", nil
	}

	saved, err := store.Distill(context.Background(), "User: remember to use PowerShell syntax on Windows and keep go.mod clean", "zamap", "codex", mockLLM)
	if err != nil {
		t.Fatalf("Distill failed: %v", err)
	}
	if len(saved) != 1 {
		t.Fatalf("expected 1 new memory after dedupe, got %d: %+v", len(saved), saved)
	}
	if saved[0].Content != "Use PowerShell syntax on Windows" || saved[0].Project != "zamap" || len(saved[0].Tags) != 2 {
		t.Fatalf("unexpected saved memory: %+v", saved[0])
	}

	// Re-running with same output should save 0 duplicates
	saved2, err := store.Distill(context.Background(), "same transcript", "zamap", "codex", mockLLM)
	if err != nil {
		t.Fatalf("second Distill failed: %v", err)
	}
	if len(saved2) != 0 {
		t.Fatalf("expected 0 duplicates on second run, got %d", len(saved2))
	}
}
