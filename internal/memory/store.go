// Package memory provides a local, cross-agent memory store. Content is only
// returned through authenticated surfaces; it is never sent to telemetry.
package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"agentmesh/internal/catalog"
)

type Memory struct {
	ID        string   `json:"id"`
	Project   string   `json:"project"`
	Agent     string   `json:"agent"`
	Content   string   `json:"content"`
	Tags      []string `json:"tags"`
	CreatedAt string   `json:"created_at"`
	UpdatedAt string   `json:"updated_at"`
}
type Filter struct {
	Query, Project, Agent string
	Limit                 int
}
type Store struct{ DB *sql.DB }

var ErrNotFound = errors.New("memory_not_found")

func New(ctx context.Context, db *sql.DB) (*Store, error) {
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS memories (id TEXT PRIMARY KEY, project TEXT NOT NULL, agent TEXT NOT NULL, content TEXT NOT NULL, tags TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`)
	return &Store{DB: db}, err
}
func (s *Store) Save(ctx context.Context, m Memory) (Memory, error) {
	if strings.TrimSpace(m.Content) == "" || len(m.Content) > 65536 || len(m.Project) > 1024 || len(m.Agent) > 256 || len(m.Tags) > 64 {
		return m, errors.New("memory_invalid")
	}
	tags, err := json.Marshal(m.Tags)
	if err != nil || len(tags) > 8192 {
		return m, errors.New("memory_tags_invalid")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if m.ID == "" {
		m.ID = catalog.NewID("mem")
	}
	_, err = s.DB.ExecContext(ctx, `INSERT INTO memories(id,project,agent,content,tags,created_at,updated_at) VALUES(?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET project=excluded.project, agent=excluded.agent, content=excluded.content,tags=excluded.tags,updated_at=excluded.updated_at`, m.ID, m.Project, m.Agent, m.Content, string(tags), now, now)
	if err != nil {
		return m, err
	}
	err = s.DB.QueryRowContext(ctx, `SELECT created_at,updated_at FROM memories WHERE id=?`, m.ID).Scan(&m.CreatedAt, &m.UpdatedAt)
	return m, err
}
func (s *Store) Search(ctx context.Context, f Filter) ([]Memory, error) {
	if f.Limit <= 0 || f.Limit > 500 {
		f.Limit = 100
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT id,project,agent,content,tags,created_at,updated_at FROM memories WHERE (?='' OR project=?) AND (?='' OR agent=?) AND (?='' OR instr(lower(content||' '||tags),lower(?))>0) ORDER BY updated_at DESC,id LIMIT ?`, f.Project, f.Project, f.Agent, f.Agent, f.Query, f.Query, f.Limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Memory{}
	for rows.Next() {
		var m Memory
		var tags string
		if err = rows.Scan(&m.ID, &m.Project, &m.Agent, &m.Content, &tags, &m.CreatedAt, &m.UpdatedAt); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(tags), &m.Tags); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
func (s *Store) List(ctx context.Context, f Filter) ([]Memory, error) { return s.Search(ctx, f) }
func (s *Store) Delete(ctx context.Context, id string) error {
	r, e := s.DB.ExecContext(ctx, `DELETE FROM memories WHERE id=?`, id)
	if e != nil {
		return e
	}
	n, e := r.RowsAffected()
	if e == nil && n == 0 {
		return ErrNotFound
	}
	return e
}
