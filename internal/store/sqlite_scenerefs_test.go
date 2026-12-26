package store

import (
	"path/filepath"
	"testing"

	"github.com/Anastylosis/FSS/models"
)

func TestLiveSceneRefs(t *testing.T) {
	s, err := NewSQLite(filepath.Join(t.TempDir(), "r.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	n := 0
	if err := s.LiveSceneRefs(func(string, string, string) error { n++; return nil }); err != nil || n != 0 {
		t.Fatalf("empty database: %d rows, %v", n, err)
	}
	key := KeyFor("https://a.example.com/s")
	if err := s.Save(key, []models.Scene{{ID: "1", SiteID: "x", Title: "t"}, {ID: "2", SiteID: "x", Title: "t"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkDeleted(key, "x", []string{"2"}); err != nil {
		t.Fatal(err)
	}
	var got []string
	if err := s.LiveSceneRefs(func(u, site, id string) error { got = append(got, u+" "+site+" "+id); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "https://a.example.com/s x 1" {
		t.Errorf("rows = %q", got)
	}
}
