package catalog

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

type LibraryAsset struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Content     string    `json:"content"`
	Enabled     bool      `json:"enabled"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type LibraryBinding struct {
	AssetID     string    `json:"asset_id"`
	AgentID     string    `json:"agent_id"`
	Path        string    `json:"path"`
	ContentHash string    `json:"content_hash"`
	CreatedFile bool      `json:"created_file"`
	AppliedAt   time.Time `json:"applied_at"`
}

func (s *Store) ListLibraryAssets(ctx context.Context) ([]LibraryAsset, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id,kind,name,description,content,enabled,created_at,updated_at
		FROM library_assets ORDER BY updated_at DESC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LibraryAsset
	for rows.Next() {
		asset, err := scanLibraryAsset(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, asset)
	}
	return out, rows.Err()
}

func (s *Store) GetLibraryAsset(ctx context.Context, id string) (LibraryAsset, error) {
	row := s.DB.QueryRowContext(ctx, `SELECT id,kind,name,description,content,enabled,created_at,updated_at
		FROM library_assets WHERE id=?`, id)
	asset, err := scanLibraryAsset(row)
	if errors.Is(err, sql.ErrNoRows) {
		return LibraryAsset{}, ErrNotFound
	}
	return asset, err
}

func (s *Store) CreateLibraryAsset(ctx context.Context, asset LibraryAsset) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO library_assets
		(id,kind,name,description,content,enabled,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?)`,
		asset.ID, asset.Kind, asset.Name, asset.Description, asset.Content, boolInt(asset.Enabled),
		formatTime(asset.CreatedAt), formatTime(asset.UpdatedAt))
	if isUniqueError(err) {
		return ErrConflict
	}
	return err
}

func (s *Store) UpdateLibraryAsset(ctx context.Context, asset LibraryAsset) error {
	result, err := s.DB.ExecContext(ctx, `UPDATE library_assets
		SET kind=?,name=?,description=?,content=?,enabled=?,updated_at=? WHERE id=?`,
		asset.Kind, asset.Name, asset.Description, asset.Content, boolInt(asset.Enabled),
		formatTime(asset.UpdatedAt), asset.ID)
	if err != nil {
		if isUniqueError(err) {
			return ErrConflict
		}
		return err
	}
	return requireChanged(result)
}

func (s *Store) DeleteLibraryAsset(ctx context.Context, id string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM library_bindings WHERE asset_id=?`, id); err != nil {
		_ = tx.Rollback()
		return err
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM library_assets WHERE id=?`, id)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := requireChanged(result); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func (s *Store) ListLibraryBindings(ctx context.Context, assetID string) ([]LibraryBinding, error) {
	query := `SELECT asset_id,agent_id,path,content_hash,created_file,applied_at FROM library_bindings`
	var args []any
	if strings.TrimSpace(assetID) != "" {
		query += ` WHERE asset_id=?`
		args = append(args, assetID)
	}
	query += ` ORDER BY applied_at DESC`
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LibraryBinding
	for rows.Next() {
		var binding LibraryBinding
		var created int
		var applied string
		if err := rows.Scan(&binding.AssetID, &binding.AgentID, &binding.Path, &binding.ContentHash, &created, &applied); err != nil {
			return nil, err
		}
		binding.CreatedFile = created != 0
		binding.AppliedAt = parseTime(applied)
		out = append(out, binding)
	}
	return out, rows.Err()
}

func (s *Store) UpsertLibraryBinding(ctx context.Context, binding LibraryBinding) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO library_bindings
		(asset_id,agent_id,path,content_hash,created_file,applied_at)
		VALUES(?,?,?,?,?,?)
		ON CONFLICT(asset_id,agent_id) DO UPDATE SET
			path=excluded.path, content_hash=excluded.content_hash,
			created_file=excluded.created_file, applied_at=excluded.applied_at`,
		binding.AssetID, binding.AgentID, binding.Path, binding.ContentHash,
		boolInt(binding.CreatedFile), formatTime(binding.AppliedAt))
	return err
}

func (s *Store) DeleteLibraryBinding(ctx context.Context, assetID, agentID string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM library_bindings WHERE asset_id=? AND agent_id=?`, assetID, agentID)
	return err
}

type libraryScanner interface {
	Scan(...any) error
}

func scanLibraryAsset(row libraryScanner) (LibraryAsset, error) {
	var asset LibraryAsset
	var enabled int
	var created, updated string
	if err := row.Scan(&asset.ID, &asset.Kind, &asset.Name, &asset.Description, &asset.Content,
		&enabled, &created, &updated); err != nil {
		return LibraryAsset{}, err
	}
	asset.Enabled = enabled != 0
	asset.CreatedAt = parseTime(created)
	asset.UpdatedAt = parseTime(updated)
	return asset, nil
}
