package cmd

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
)

func TestGoldenListStudiosPaged(t *testing.T) {
	db := filepath.Join(t.TempDir(), "golden.db")
	st, err := store.NewSQLite(db)
	if err != nil {
		t.Fatal(err)
	}
	ts := time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC)
	for i, s := range []models.Studio{
		{URL: "https://b.example.com", SiteID: "bsite", Name: "Bee", LastScrapedAt: &ts},
		{URL: "https://a.example.com", SiteID: "asite"},
		{URL: "https://c.example.com", SiteID: "csite", Name: "Cee", LastScrapedAt: &ts},
	} {
		s.AddedAt = ts.Add(time.Duration(i) * time.Hour)
		if err := st.UpsertStudio(store.KeyFor(s.URL), s); err != nil {
			t.Fatal(err)
		}
	}
	_ = st.Close()

	args := []string{"list-studios", "--db=" + db, "--sort", "scraped", "--asc", "--limit", "2", "--offset", "1"}
	out, err := runGolden(t, args...)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "list_studios_paged.text.golden", normalizeOut(out, db))
	out, err = runGolden(t, append(args, "--format", "json")...)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "list_studios_paged.json.golden", normalizeOut(out, db))
}

func TestListStudiosCorePaged(t *testing.T) {
	c := &config.Config{}
	db := t.TempDir() + "/s.db"
	st, err := store.NewSQLite(db)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"one", "two", "three"} {
		if err := st.UpsertStudio(store.KeyFor("https://"+n+".example.com"), models.Studio{URL: "https://" + n + ".example.com", SiteID: n, Name: n, AddedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	_ = st.Close()
	ctx := context.Background()

	res, err := listStudiosCore(ctx, c, listStudiosOpts{db: &db, paged: true, sort: "name", asc: true, limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if res.Count != 2 || *res.Total != 3 || *res.Offset != 0 || *res.Limit != 2 || !*res.HasMore || res.Studios[0].Name != "one" {
		t.Errorf("page 1: %+v", res)
	}
	res, _ = listStudiosCore(ctx, c, listStudiosOpts{db: &db, paged: true, sort: "name", asc: true, limit: 2, offset: 2})
	if res.Count != 1 || *res.HasMore {
		t.Errorf("page 2: %+v", res)
	}
	res, _ = listStudiosCore(ctx, c, listStudiosOpts{db: &db, paged: true, filter: "zzz"})
	if res.Count != 0 || *res.Total != 0 || res.Studios == nil {
		t.Errorf("no match: %+v", res)
	}
	for _, bad := range []listStudiosOpts{
		{db: &db, paged: true, limit: -1}, {db: &db, paged: true, limit: studiosMaxLimit + 1},
		{db: &db, paged: true, offset: -1}, {db: &db, paged: true, sort: "bogus"},
	} {
		if _, err := listStudiosCore(ctx, c, bad); err == nil || exitCodeOfCode(err) != codeInvalidArgs {
			t.Errorf("%+v: err = %v", bad, err)
		}
	}
	res, _ = listStudiosCore(ctx, c, listStudiosOpts{db: &db})
	if res.Total != nil || res.Count != 3 {
		t.Errorf("unpaged must not carry paging fields: %+v", res)
	}
}
