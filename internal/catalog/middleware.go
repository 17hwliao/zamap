package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

type MiddlewareSettings struct {
	Enabled        bool                `json:"enabled"`
	ModelMappings  map[string]string   `json:"model_mappings"`
	SystemPrompt   string              `json:"system_prompt"`
	ParamOverrides []ParamOverrideRule `json:"param_overrides,omitempty"`
	WordGuard      WordGuardSettings   `json:"word_guard,omitempty"`
	ThinkTags      ThinkTagsSettings   `json:"think_tags,omitempty"`
	UpdatedAt      time.Time           `json:"updated_at,omitempty"`
}

type ParamOverrideRule struct {
	MatchModel string          `json:"match_model,omitempty"`
	MatchAgent string          `json:"match_agent,omitempty"`
	Action     string          `json:"action"`
	Path       string          `json:"path"`
	Value      json.RawMessage `json:"value,omitempty"`
}

type WordGuardSettings struct {
	Enabled     bool     `json:"enabled"`
	Action      string   `json:"action"`
	Words       []string `json:"words,omitempty"`
	Replacement string   `json:"replacement,omitempty"`
}

type ThinkTagsSettings struct {
	Enabled bool   `json:"enabled"`
	Mode    string `json:"mode"`
}

func GetMiddlewareSettings(ctx context.Context, q Queryer) (MiddlewareSettings, error) {
	var settings MiddlewareSettings
	var enabled int
	var mappings, paramOverrides, wordGuard, thinkTags, updated string
	err := q.QueryRowContext(ctx, `SELECT enabled,mappings,system_prompt,param_overrides,word_guard,think_tags,updated_at
		FROM middleware_settings WHERE id=1`).Scan(
		&enabled, &mappings, &settings.SystemPrompt, &paramOverrides, &wordGuard, &thinkTags, &updated,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return MiddlewareSettings{}, nil
	}
	if err != nil {
		return settings, err
	}
	settings.Enabled = enabled != 0
	if strings.TrimSpace(mappings) == "" {
		settings.ModelMappings = map[string]string{}
	} else if err := json.Unmarshal([]byte(mappings), &settings.ModelMappings); err != nil {
		return settings, err
	}
	if strings.TrimSpace(paramOverrides) != "" {
		if err := json.Unmarshal([]byte(paramOverrides), &settings.ParamOverrides); err != nil {
			return settings, err
		}
	}
	if strings.TrimSpace(wordGuard) != "" {
		if err := json.Unmarshal([]byte(wordGuard), &settings.WordGuard); err != nil {
			return settings, err
		}
	}
	if strings.TrimSpace(thinkTags) != "" {
		if err := json.Unmarshal([]byte(thinkTags), &settings.ThinkTags); err != nil {
			return settings, err
		}
	}
	settings.UpdatedAt = parseTime(updated)
	return settings, nil
}

func SaveMiddlewareSettings(ctx context.Context, db *sql.DB, settings MiddlewareSettings) error {
	mappings, err := json.Marshal(settings.ModelMappings)
	if err != nil {
		return err
	}
	paramOverrides, err := json.Marshal(settings.ParamOverrides)
	if err != nil {
		return err
	}
	wordGuard, err := json.Marshal(settings.WordGuard)
	if err != nil {
		return err
	}
	thinkTags, err := json.Marshal(settings.ThinkTags)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `INSERT INTO middleware_settings
		(id,enabled,mappings,system_prompt,param_overrides,word_guard,think_tags,updated_at)
		VALUES(1,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
			enabled=excluded.enabled,
			mappings=excluded.mappings,
			system_prompt=excluded.system_prompt,
			param_overrides=excluded.param_overrides,
			word_guard=excluded.word_guard,
			think_tags=excluded.think_tags,
			updated_at=excluded.updated_at`,
		boolInt(settings.Enabled), string(mappings), settings.SystemPrompt,
		string(paramOverrides), string(wordGuard), string(thinkTags), formatTime(settings.UpdatedAt))
	return err
}
