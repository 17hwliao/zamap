package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

func GetPrivacySettings(ctx context.Context, q Queryer) (PrivacySettings, error) {
	var settings PrivacySettings
	var enabled int
	var categories, customWords, neverMask, keyProfiles, updated string
	err := q.QueryRowContext(ctx, `SELECT enabled,action,categories,custom_words,never_mask,key_profiles,updated_at
		FROM privacy_settings WHERE id=1`).Scan(
		&enabled, &settings.Action, &categories, &customWords, &neverMask, &keyProfiles, &updated,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return PrivacySettings{}, nil
	}
	if err != nil {
		return settings, err
	}
	settings.Enabled = enabled != 0
	if err := json.Unmarshal([]byte(categories), &settings.Categories); err != nil {
		return settings, err
	}
	if err := json.Unmarshal([]byte(customWords), &settings.CustomWords); err != nil {
		return settings, err
	}
	if strings.TrimSpace(neverMask) != "" {
		if err := json.Unmarshal([]byte(neverMask), &settings.NeverMask); err != nil {
			return settings, err
		}
	}
	if strings.TrimSpace(keyProfiles) != "" {
		if err := json.Unmarshal([]byte(keyProfiles), &settings.KeyProfiles); err != nil {
			return settings, err
		}
	}
	settings.UpdatedAt = parseTime(updated)
	return settings, nil
}

func SavePrivacySettings(ctx context.Context, db *sql.DB, settings PrivacySettings) error {
	categories, err := json.Marshal(settings.Categories)
	if err != nil {
		return err
	}
	customWords, err := json.Marshal(settings.CustomWords)
	if err != nil {
		return err
	}
	neverMask, err := json.Marshal(settings.NeverMask)
	if err != nil {
		return err
	}
	keyProfiles, err := json.Marshal(settings.KeyProfiles)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `INSERT INTO privacy_settings
		(id,enabled,action,categories,custom_words,never_mask,key_profiles,updated_at)
		VALUES(1,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
			enabled=excluded.enabled,
			action=excluded.action,
			categories=excluded.categories,
			custom_words=excluded.custom_words,
			never_mask=excluded.never_mask,
			key_profiles=excluded.key_profiles,
			updated_at=excluded.updated_at`,
		boolInt(settings.Enabled), settings.Action, string(categories), string(customWords),
		string(neverMask), string(keyProfiles),
		formatTime(settings.UpdatedAt))
	return err
}

func InsertPrivacyEvent(ctx context.Context, db *sql.DB, keyID, action string, categories []string, matches int) error {
	encoded, err := json.Marshal(categories)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `INSERT INTO privacy_events(at,key_id,action,categories,matches)
		VALUES(?,?,?,?,?)`, formatTime(time.Now().UTC()), keyID, action, string(encoded), matches)
	return err
}

func ListPrivacyEvents(ctx context.Context, q Queryer, limit int) ([]PrivacyEvent, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := q.QueryContext(ctx, `SELECT id,at,key_id,action,categories,matches
		FROM privacy_events ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]PrivacyEvent, 0)
	for rows.Next() {
		var event PrivacyEvent
		var at, categories string
		if err := rows.Scan(&event.ID, &at, &event.KeyID, &event.Action, &categories, &event.Matches); err != nil {
			return nil, err
		}
		event.At = parseTime(at)
		if err := json.Unmarshal([]byte(categories), &event.Categories); err != nil {
			return nil, err
		}
		out = append(out, event)
	}
	return out, rows.Err()
}
