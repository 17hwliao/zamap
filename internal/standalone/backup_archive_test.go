package standalone

import (
	"context"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func newArchiveTestApp(t *testing.T, dir string) *App {
	t.Helper()
	app, err := New(context.Background(), Config{DataDir: dir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return app
}

// RFC 6070-style vectors for PBKDF2-HMAC-SHA256 (well-known published values).
func TestPBKDF2KnownVectors(t *testing.T) {
	vectors := []struct {
		password, salt string
		iterations     int
		keyLength      int
		want           string
	}{
		{"password", "salt", 1, 32, "120fb6cffcf8b32c43e7225256c4f837a86548c92ccc35480805987cb70be17b"},
		{"password", "salt", 2, 32, "ae4d0c95af6b46d32d0adff928f06dd02a303f8ef3c251dfd6e2d85a95474c43"},
		{"password", "salt", 4096, 32, "c5e478d59288c841aa530db6845c4c8d962893a001ce4e11a4963873aa98134a"},
	}
	for _, vector := range vectors {
		got := hex.EncodeToString(pbkdf2Key(vector.password, []byte(vector.salt), vector.iterations, vector.keyLength))
		if got != vector.want {
			t.Fatalf("pbkdf2(%q,%q,%d) = %s, want %s", vector.password, vector.salt, vector.iterations, got, vector.want)
		}
	}
}

func TestZMBBackupRestoreRoundTripAndFailures(t *testing.T) {
	dir := t.TempDir()
	app := newArchiveTestApp(t, dir)
	localKey := app.LocalKeyOnce()
	ctx := context.Background()
	outFile := filepath.Join(t.TempDir(), "backup.zmb")
	const passphrase = "correct horse battery staple"
	if err := app.BackupEncrypted(ctx, outFile, passphrase); err != nil {
		t.Fatalf("BackupEncrypted: %v", err)
	}
	raw, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw[:4]) != "ZMB1" {
		t.Fatalf("missing ZMB1 magic: %q", raw[:4])
	}
	if err := app.Close(ctx); err != nil {
		t.Fatal(err)
	}

	restoreDir := t.TempDir()
	if err := RestoreEncrypted(outFile, restoreDir, "wrong-passphrase"); !errors.Is(err, ErrZMBWrongPassphrase) {
		t.Fatalf("wrong passphrase err = %v", err)
	}
	for _, name := range []string{"catalog.db", "master.key"} {
		if _, err := os.Stat(filepath.Join(restoreDir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("failed restore must not write %s: %v", name, err)
		}
	}

	tampered := append([]byte(nil), raw...)
	tampered[len(tampered)-1] ^= 0x01
	tamperedFile := filepath.Join(t.TempDir(), "tampered.zmb")
	if err := os.WriteFile(tamperedFile, tampered, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RestoreEncrypted(tamperedFile, restoreDir, passphrase); !errors.Is(err, ErrZMBWrongPassphrase) {
		t.Fatalf("tampered err = %v", err)
	}

	truncatedFile := filepath.Join(t.TempDir(), "truncated.zmb")
	if err := os.WriteFile(truncatedFile, raw[:len(raw)/2], 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RestoreEncrypted(truncatedFile, restoreDir, passphrase); !errors.Is(err, ErrZMBTruncated) {
		t.Fatalf("truncated err = %v", err)
	}

	if err := RestoreEncrypted(outFile, restoreDir, passphrase); err != nil {
		t.Fatalf("RestoreEncrypted: %v", err)
	}
	restored := newArchiveTestApp(t, restoreDir)
	defer restored.Close(ctx)
	if restored.LocalKeyOnce() != "" {
		t.Fatalf("restored catalog unexpectedly reported a fresh local key")
	}
	if _, ok := restored.manager.authenticate(localKey[:8], hashBytes(localKey)); !ok {
		t.Fatalf("restored catalog did not preserve the local key")
	}
}
