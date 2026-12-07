package memory

import (
	"agentmesh/internal/catalog"
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestPersistentCRUDAndFilters(t *testing.T) {
	ctx := context.Background()
	p := filepath.Join(t.TempDir(), "catalog.db")
	db, e := catalog.Open(p)
	if e != nil {
		t.Fatal(e)
	}
	s, e := New(ctx, db.DB)
	if e != nil {
		t.Fatal(e)
	}
	m, e := s.Save(ctx, Memory{Project: "p", Agent: "a", Content: "hello 100% world", Tags: []string{"shared"}})
	if e != nil {
		t.Fatal(e)
	}
	original := m.CreatedAt
	m.Content = "updated shared"
	m, e = s.Save(ctx, m)
	if e != nil || m.CreatedAt != original {
		t.Fatalf("%+v %v", m, e)
	}
	got, e := s.Search(ctx, Filter{Query: "shared", Project: "p", Agent: "a"})
	if e != nil || len(got) != 1 {
		t.Fatalf("%+v %v", got, e)
	}
	got, _ = s.Search(ctx, Filter{Query: "%"})
	if len(got) != 0 {
		t.Fatal("LIKE wildcard interpreted")
	}
	got, _ = s.Search(ctx, Filter{Project: "other"})
	if len(got) != 0 {
		t.Fatal(got)
	}
	db.Close()
	db, e = catalog.Open(p)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	s, e = New(ctx, db.DB)
	if e != nil {
		t.Fatal(e)
	}
	got, e = s.List(ctx, Filter{})
	if e != nil || len(got) != 1 {
		t.Fatalf("%+v %v", got, e)
	}
	if e = s.Delete(ctx, m.ID); e != nil {
		t.Fatal(e)
	}
	if e = s.Delete(ctx, m.ID); !errors.Is(e, ErrNotFound) {
		t.Fatal(e)
	}
}
