package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

type MiddlewareSettings struct {
	Enabled       bool              `json:"enabled"`
	ModelMappings map[string]string `json:"model_mappings"`
	SystemPrompt  string            `json:"system_prompt"`
	UpdatedAt     time.Time         `json:"updated_at,omitempty"`
}

func GetMiddlewareSettings(ctx context.Context, q Queryer) (MiddlewareSettings, error) {
	var settings MiddlewareSettings
	var enabled int
	var mappings, updated string
	err := q.QueryRowContext(ctx, `SELECT enabled,mappings,system_prompt,updated_at
		FROM middleware_settings WHERE id=1`).Scan(
		&enabled, &mappings, &settings.SystemPrompt, &updated,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return MiddlewareSettings{}, nil
	}
	if err != nil {
		return settings, err
	}
	settings.Enabled = enabled != 0
	if mappings == "" {
		settings.ModelMappings = map[string]string{}
		return settings, nil
	}
	if err := json.Unmarshal([]byte(mappings), &settings.ModelMappings); err != nil {
		return settings, err
	}
	settings.UpdatedAt = parseTime(updated)
	return settings, nil
}

func SaveMiddlewareSettings(ctx context.Context, db *sql.DB, settings MiddlewareSettings) error {
	mappings, err := json.Marshal(settings.ModelMappings)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `INSERT INTO middleware_settings
		(id,enabled,mappings,system_prompt,updated_at)
		VALUES(1,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
			enabled=excluded.enabled,
			mappings=excluded.mappings,
			system_prompt=excluded.system_prompt,
			updated_at=excluded.updated_at`,
		boolInt(settings.Enabled), string(mappings), settings.SystemPrompt, formatTime(settings.UpdatedAt))
	return err
}
