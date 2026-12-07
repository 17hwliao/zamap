package catalog

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrNotFound = errors.New("catalog_not_found")
	ErrConflict = errors.New("catalog_conflict")
)

func InsertProvider(ctx context.Context, tx *sql.Tx, p Provider) error {
	if p.Kind == "" {
		p.Kind = ProviderOpenAICompatible
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO providers
		(id,slug,name,base_url,kind,auth_type,proxy_url,tls_insecure,enabled,revision,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		p.ID, p.Slug, p.Name, p.BaseURL, p.Kind, p.AuthType, p.ProxyURL, boolInt(p.TLSInsecure), boolInt(p.Enabled), p.Revision,
		formatTime(p.CreatedAt), formatTime(p.UpdatedAt))
	if isUniqueError(err) {
		return ErrConflict
	}
	return err
}

func UpdateProvider(ctx context.Context, tx *sql.Tx, p Provider) error {
	return updateProvider(ctx, tx, p, nil)
}

// UpdateProviderCAS updates a provider only when the caller's expected
// revision still matches. A stale write is reported as ErrConflict instead of
// silently overwriting a newer administrator edit.
func UpdateProviderCAS(ctx context.Context, tx *sql.Tx, p Provider, expectedRevision int) error {
	if expectedRevision <= 0 {
		return ErrConflict
	}
	return updateProvider(ctx, tx, p, &expectedRevision)
}

func updateProvider(ctx context.Context, tx *sql.Tx, p Provider, expectedRevision *int) error {
	query := `UPDATE providers SET
		name=?,base_url=?,kind=?,auth_type=?,proxy_url=?,tls_insecure=?,enabled=?,revision=?,updated_at=?
		WHERE id=? AND deleted_at IS NULL`
	args := []any{
		p.Name, p.BaseURL, p.Kind, p.AuthType, p.ProxyURL, boolInt(p.TLSInsecure), boolInt(p.Enabled),
		p.Revision, formatTime(p.UpdatedAt), p.ID,
	}
	if expectedRevision != nil {
		query += ` AND revision=?`
		args = append(args, *expectedRevision)
	}
	result, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed > 0 {
		return nil
	}
	if expectedRevision == nil {
		return ErrNotFound
	}
	var exists int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM providers WHERE id=? AND deleted_at IS NULL`, p.ID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	return ErrConflict
}

func SoftDeleteProvider(ctx context.Context, tx *sql.Tx, id string, at time.Time) error {
	result, err := tx.ExecContext(ctx, `UPDATE providers SET deleted_at=?,enabled=0,revision=revision+1,updated_at=?
		WHERE id=? AND deleted_at IS NULL`, formatTime(at), formatTime(at), id)
	if err != nil {
		return err
	}
	return requireChanged(result)
}

func InsertCredential(ctx context.Context, tx *sql.Tx, c Credential) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO provider_credentials
		(id,provider_id,key_id,ciphertext,nonce,mask,version,active,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?)`,
		c.ID, c.ProviderID, c.KeyID, c.Ciphertext, c.Nonce, c.Mask, c.Version, boolInt(c.Active),
		formatTime(c.CreatedAt), formatTime(c.UpdatedAt))
	if isUniqueError(err) {
		return ErrConflict
	}
	return err
}

func UpdateCredential(ctx context.Context, tx *sql.Tx, c Credential) error {
	result, err := tx.ExecContext(ctx, `UPDATE provider_credentials SET
		key_id=?,ciphertext=?,nonce=?,mask=?,version=?,updated_at=?
		WHERE id=? AND provider_id=? AND active=1`,
		c.KeyID, c.Ciphertext, c.Nonce, c.Mask, c.Version, formatTime(c.UpdatedAt), c.ID, c.ProviderID)
	if err != nil {
		return err
	}
	return requireChanged(result)
}

type DiscoveryResult struct {
	Added   int `json:"added"`
	Kept    int `json:"kept"`
	Stale   int `json:"stale"`
	Updated int `json:"updated"`
}

type DiscoveredModelSpec struct {
	UpstreamID      string
	Tools           bool
	Vision          bool
	ForceVisionOff  bool
	MaxOutputTokens int
}

func UpsertDiscoveredModels(ctx context.Context, tx *sql.Tx, providerID, slug string, upstream []string, at time.Time) (DiscoveryResult, error) {
	specs := make([]DiscoveredModelSpec, 0, len(upstream))
	for _, id := range upstream {
		specs = append(specs, DiscoveredModelSpec{
			UpstreamID:      id,
			MaxOutputTokens: DefaultModelOutputTokens,
		})
	}
	return UpsertDiscoveredModelSpecs(ctx, tx, providerID, slug, specs, at)
}

func UpsertDiscoveredModelSpecs(ctx context.Context, tx *sql.Tx, providerID, slug string, specs []DiscoveredModelSpec, at time.Time) (DiscoveryResult, error) {
	var result DiscoveryResult
	seen := make(map[string]bool, len(specs))
	for _, spec := range specs {
		id := strings.TrimSpace(spec.UpstreamID)
		if id == "" || seen[id] {
			continue
		}
		publicID := slug + "/" + id
		seen[id] = true
		maxOut := spec.MaxOutputTokens
		if maxOut <= 0 {
			maxOut = DefaultModelOutputTokens
		}
		vision := spec.Vision
		if spec.ForceVisionOff {
			vision = false
		}
		var existing string
		err := tx.QueryRowContext(ctx, `SELECT id FROM models WHERE provider_id=? AND upstream_id=?`, providerID, id).Scan(&existing)
		if errors.Is(err, sql.ErrNoRows) {
			modelID := NewID("mdl")
			if _, err := tx.ExecContext(ctx, `INSERT INTO models
				(id,provider_id,upstream_id,public_id,enabled,stale,tools,vision,max_output_tokens,source,created_at,updated_at)
				VALUES(?,?,?,?,0,0,?,?,?,'discovered',?,?)`,
				modelID, providerID, id, publicID, boolInt(spec.Tools), boolInt(vision), maxOut, formatTime(at), formatTime(at)); err != nil {
				if isUniqueError(err) {
					return result, ErrConflict
				}
				return result, err
			}
			result.Added++
			continue
		}
		if err != nil {
			return result, err
		}
		// Discovery refreshes identity and stale state only. It must not
		// overwrite administrator-controlled enabled/tools/vision values, except
		// when a provider site strictly forbids vision on a model family.
		if spec.ForceVisionOff {
			if _, err := tx.ExecContext(ctx, `UPDATE models SET public_id=?,stale=0,vision=0,updated_at=?
				WHERE id=?`, publicID, formatTime(at), existing); err != nil {
				return result, err
			}
		} else {
			if _, err := tx.ExecContext(ctx, `UPDATE models SET public_id=?,stale=0,updated_at=?
				WHERE id=?`, publicID, formatTime(at), existing); err != nil {
				return result, err
			}
		}
		result.Updated++
	}
	if len(seen) == 0 {
		return result, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT upstream_id FROM models WHERE provider_id=? AND stale=0`, providerID)
	if err != nil {
		return result, err
	}
	var missing []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return result, err
		}
		if !seen[id] {
			missing = append(missing, id)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return result, err
	}
	rows.Close()
	for _, id := range missing {
		if _, err := tx.ExecContext(ctx, `UPDATE models SET stale=1,updated_at=? WHERE provider_id=? AND upstream_id=?`,
			formatTime(at), providerID, id); err != nil {
			return result, err
		}
		result.Stale++
	}
	return result, nil
}

func InsertModel(ctx context.Context, tx *sql.Tx, m Model) error {
	if m.MaxOutputTokens <= 0 {
		m.MaxOutputTokens = DefaultModelOutputTokens
	}
	if m.Source == "" {
		m.Source = "manual"
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO models
		(id,provider_id,upstream_id,public_id,enabled,stale,tools,vision,max_output_tokens,source,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		m.ID, m.ProviderID, m.UpstreamID, m.PublicID, boolInt(m.Enabled), boolInt(m.Stale),
		boolInt(m.Tools), boolInt(m.Vision), m.MaxOutputTokens, m.Source,
		formatTime(m.CreatedAt), formatTime(m.UpdatedAt))
	if isUniqueError(err) {
		return ErrConflict
	}
	return err
}

func SetModelState(ctx context.Context, tx *sql.Tx, id string, enabled, tools, vision *bool, maxOutput *int, at time.Time) error {
	var sets []string
	var args []any
	if enabled != nil {
		sets = append(sets, "enabled=?")
		args = append(args, boolInt(*enabled))
	}
	if tools != nil {
		sets = append(sets, "tools=?")
		args = append(args, boolInt(*tools))
	}
	if vision != nil {
		sets = append(sets, "vision=?")
		args = append(args, boolInt(*vision))
	}
	if maxOutput != nil {
		if *maxOutput <= 0 {
			return fmt.Errorf("invalid max_output_tokens")
		}
		sets = append(sets, "max_output_tokens=?")
		args = append(args, *maxOutput)
	}
	if len(sets) == 0 {
		return nil
	}
	sets = append(sets, "updated_at=?")
	args = append(args, formatTime(at), id)
	result, err := tx.ExecContext(ctx, `UPDATE models SET `+strings.Join(sets, ",")+` WHERE id=?`, args...)
	if err != nil {
		return err
	}
	return requireChanged(result)
}

func InsertClientKey(ctx context.Context, tx *sql.Tx, k ClientKey) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO client_keys
		(id,name,prefix,hash,scopes,enabled,rpm,daily_requests,daily_tokens,model_allowlist,tenant_id,created_at,updated_at,last_used_at,expires_at,revoked_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		k.ID, k.Name, k.Prefix, k.Hash, joinList(k.Scopes), boolInt(k.Enabled), k.RPM, k.DailyRequests, k.DailyTokens,
		joinList(k.ModelAllowlist), k.TenantID, formatTime(k.CreatedAt), formatTime(k.UpdatedAt),
		nullableTime(k.LastUsedAt), nullableTime(k.ExpiresAt), nullableTime(k.RevokedAt))
	if isUniqueError(err) {
		return ErrConflict
	}
	return err
}

func UpdateClientKey(ctx context.Context, tx *sql.Tx, id string, enabled *bool, rpm, dailyRequests, dailyTokens *int, allowlist *[]string, expires *time.Time, at time.Time) error {
	var sets []string
	var args []any
	if enabled != nil {
		sets = append(sets, "enabled=?")
		args = append(args, boolInt(*enabled))
	}
	if rpm != nil {
		sets = append(sets, "rpm=?")
		args = append(args, *rpm)
	}
	if dailyRequests != nil {
		sets = append(sets, "daily_requests=?")
		args = append(args, *dailyRequests)
	}
	if dailyTokens != nil {
		sets = append(sets, "daily_tokens=?")
		args = append(args, *dailyTokens)
	}
	if allowlist != nil {
		sets = append(sets, "model_allowlist=?")
		args = append(args, joinList(*allowlist))
	}
	if expires != nil {
		sets = append(sets, "expires_at=?")
		args = append(args, nullableTime(expires))
	}
	if len(sets) == 0 {
		return nil
	}
	sets = append(sets, "updated_at=?")
	args = append(args, formatTime(at), id)
	result, err := tx.ExecContext(ctx, `UPDATE client_keys SET `+strings.Join(sets, ",")+` WHERE id=? AND revoked_at IS NULL`, args...)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed > 0 {
		return nil
	}
	var exists int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM client_keys WHERE id=?`, id).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	return ErrConflict
}

// RevokeClientKey makes a key permanently unusable while retaining its
// audit/usage history. Repeating the operation is idempotent.
func RevokeClientKey(ctx context.Context, tx *sql.Tx, id string, at time.Time) error {
	return revokeClientKey(ctx, tx, id, at, false)
}

// RevokeClientKeyIfActive is the rotation primitive. It fails if another
// caller already revoked the key, preventing concurrent rotations from
// producing two active replacements.
func RevokeClientKeyIfActive(ctx context.Context, tx *sql.Tx, id string, at time.Time) error {
	return revokeClientKey(ctx, tx, id, at, true)
}

func revokeClientKey(ctx context.Context, tx *sql.Tx, id string, at time.Time, requireActive bool) error {
	query := `UPDATE client_keys SET enabled=0,revoked_at=COALESCE(revoked_at,?),updated_at=? WHERE id=?`
	if requireActive {
		query += ` AND revoked_at IS NULL`
	}
	result, err := tx.ExecContext(ctx, query, formatTime(at), formatTime(at), id)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed > 0 {
		return nil
	}
	var exists int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM client_keys WHERE id=?`, id).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if requireActive {
		return ErrConflict
	}
	return nil
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func nullableTime(value *time.Time) any {
	if value == nil {
		return nil
	}
	return formatTime(*value)
}

func requireChanged(result sql.Result) error {
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return ErrNotFound
	}
	return nil
}

func isUniqueError(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "unique") || strings.Contains(text, "constraint failed")
}

func NewID(prefix string) string {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
	}
	return prefix + "_" + hex.EncodeToString(raw[:])
}
