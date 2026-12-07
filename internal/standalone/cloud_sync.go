package standalone

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"agentmesh/internal/catalog"
	"agentmesh/internal/memory"
	"agentmesh/internal/pricing"
	"agentmesh/internal/searchmcp"
	"agentmesh/internal/secrets"
)

func (a *App) SyncPush(ctx context.Context, passphrase string) error {
	a.platformMu.Lock()
	defer a.platformMu.Unlock()
	var c SyncConfig
	if e := a.loadSetting(ctx, "sync", &c); e != nil {
		return e
	}
	b, e := c.backend()
	if e != nil {
		return e
	}
	dir, e := os.MkdirTemp("", "zamap-sync-push-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "backup.zmb")
	if e = a.BackupEncrypted(ctx, file, passphrase); e != nil {
		return e
	}
	raw, e := os.ReadFile(file)
	if e != nil {
		return e
	}
	return b.Push(ctx, c.Name, raw)
}

type syncTable struct {
	name    string
	columns []string
	rows    [][]any
}

var sqlIdentifier = regexp.MustCompile(`^[a-z_]+$`)

func readSyncTable(ctx context.Context, db *sql.DB, name string) (syncTable, error) {
	t := syncTable{name: name}
	rows, e := db.QueryContext(ctx, "SELECT * FROM "+name)
	if e != nil {
		return t, e
	}
	defer rows.Close()
	t.columns, e = rows.Columns()
	if e != nil {
		return t, e
	}
	for _, col := range t.columns {
		if !sqlIdentifier.MatchString(col) {
			return t, errors.New("sync_schema_invalid")
		}
	}
	for rows.Next() {
		values := make([]any, len(t.columns))
		dest := make([]any, len(values))
		for i := range values {
			dest[i] = &values[i]
		}
		if e = rows.Scan(dest...); e != nil {
			return t, e
		}
		for i, v := range values {
			if b, ok := v.([]byte); ok {
				values[i] = append([]byte(nil), b...)
			}
		}
		t.rows = append(t.rows, values)
	}
	return t, rows.Err()
}

// SyncPull atomically imports portable configuration and shared memory. Local
// authentication, usage history and sync/telemetry destinations stay local.
// Provider credentials are re-encrypted with this machine's keyring.
func (a *App) SyncPull(ctx context.Context, passphrase string) error {
	a.platformMu.Lock()
	defer a.platformMu.Unlock()
	if strings.TrimSpace(passphrase) == "" {
		return errors.New("zmb_passphrase_required")
	}
	var c SyncConfig
	if e := a.loadSetting(ctx, "sync", &c); e != nil {
		return e
	}
	backend, e := c.backend()
	if e != nil {
		return e
	}
	raw, e := backend.Pull(ctx, c.Name)
	if e != nil {
		return e
	}
	files, e := openZMB(raw, passphrase)
	if e != nil {
		return e
	}
	dir, e := os.MkdirTemp("", "zamap-sync-pull-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(dir)
	for _, name := range []string{"catalog.db", "master.key"} {
		content, ok := files[name]
		if !ok {
			return ErrZMBCorrupt
		}
		if e = os.WriteFile(filepath.Join(dir, name), content, 0600); e != nil {
			return e
		}
	}
	remote, e := catalog.Open(filepath.Join(dir, "catalog.db"))
	if e != nil {
		return e
	}
	defer remote.Close()
	if e = remote.Migrate(ctx); e != nil {
		return e
	}
	if _, e = memory.New(ctx, remote.DB); e != nil {
		return e
	}
	if _, e = pricing.New(ctx, remote.DB); e != nil {
		return e
	}
	remoteKey, e := secrets.LoadOrCreate(filepath.Join(dir, "master.key"))
	if e != nil {
		return e
	}
	names := []string{"providers", "provider_credentials", "models", "routing_groups", "routing_members", "privacy_settings", "middleware_settings", "model_prices", "memories"}
	tables := make([]syncTable, 0, len(names))
	for _, name := range names {
		table, err := readSyncTable(ctx, remote.DB, name)
		if err != nil {
			return err
		}
		if name == "provider_credentials" {
			indices := map[string]int{}
			for i, k := range table.columns {
				indices[k] = i
			}
			for _, row := range table.rows {
				str := func(k string) string {
					v := row[indices[k]]
					if b, ok := v.([]byte); ok {
						return string(b)
					}
					return fmt.Sprint(v)
				}
				blob := func(k string) []byte {
					v := row[indices[k]]
					if b, ok := v.([]byte); ok {
						return b
					}
					return []byte(fmt.Sprint(v))
				}
				aad := str("provider_id") + "/" + str("id") + "/" + str("version")
				plain, err := remoteKey.Decrypt(blob("ciphertext"), blob("nonce"), str("key_id"), aad)
				if err != nil {
					return err
				}
				cipher, nonce, key, err := a.keyring.Encrypt(plain, aad)
				if err != nil {
					return err
				}
				row[indices["ciphertext"]] = cipher
				row[indices["nonce"]] = nonce
				row[indices["key_id"]] = key
			}
		}
		tables = append(tables, table)
	}
	// Portable search credentials are also authenticated and re-encrypted.
	remoteApp := &App{store: remote, keyring: remoteKey}
	var sources []searchmcp.Source
	if e = remoteApp.loadSetting(ctx, "search", &sources); e != nil {
		return e
	}
	if e = searchmcp.Validate(sources); e != nil {
		return e
	}
	plain, e := json.Marshal(sources)
	if e != nil {
		return e
	}
	cipher, nonce, key, e := a.keyring.Encrypt(plain, "platform/search")
	if e != nil {
		return e
	}
	setting, e := json.Marshal(encryptedSetting{cipher, nonce, key})
	if e != nil {
		return e
	}
	a.toolsMu.Lock()
	defer a.toolsMu.Unlock()
	e = a.manager.mutate(ctx, func(ctx context.Context, tx *sql.Tx) error {
		for i := len(tables) - 1; i >= 0; i-- {
			if _, err := tx.ExecContext(ctx, "DELETE FROM "+tables[i].name); err != nil {
				return err
			}
		}
		for _, t := range tables {
			placeholders := strings.TrimSuffix(strings.Repeat("?,", len(t.columns)), ",")
			query := "INSERT INTO " + t.name + " (" + strings.Join(t.columns, ",") + ") VALUES(" + placeholders + ")"
			for _, row := range t.rows {
				if _, err := tx.ExecContext(ctx, query, row...); err != nil {
					return err
				}
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO catalog_metadata(key,value) VALUES('platform/search',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, string(setting))
		return err
	})
	if e != nil {
		return e
	}
	a.search = &searchmcp.Engine{Sources: sources}
	a.manager.loadPrivacy(ctx)
	a.manager.loadMiddleware(ctx)
	return nil
}
