package cmd

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

func TestMarketplaceAdoptsTheStoredSpelling(t *testing.T) {
	db := filepath.Join(t.TempDir(), "m.db")
	st, err := store.NewSQLite(db)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-90 * 24 * time.Hour).UTC()
	for _, u := range []string{"https://clips4sale.com/studio/159363/miss-whip", "https://www.loyalfans.com/goddexxdaphne/store"} {
		if err := st.UpsertStudio(store.KeyFor(u), models.Studio{URL: u, SiteID: "x", AddedAt: old, LastScrapedAt: &old}); err != nil {
			t.Fatal(err)
		}
	}
	_ = st.Close()
	for root, listed := range map[string][]string{
		"https://www.clips4sale.com/": {"https://www.clips4sale.com/studio/159363", "https://www.clips4sale.com/studio/1/new"},
		"https://www.loyalfans.com/":  {"https://www.loyalfans.com/goddexxdaphne", "https://www.loyalfans.com/other"},
	} {
		d, err := scraper.DirectoryForURL(root)
		if err != nil {
			t.Fatal(err)
		}
		m := &marketplace{dir: d, dbPath: db, window: 30 * 24 * time.Hour}
		var ts []scrapeTarget
		for _, u := range listed {
			ts = append(ts, scrapeTarget{url: u})
		}
		dq, err := m.dueFrom(context.Background(), ts)
		due, upToDate := dq.due, dq.upToDate
		if err != nil || upToDate != 0 || len(due) != 2 {
			t.Fatalf("%s: %v %d %v", root, due, upToDate, err)
		}
		t.Logf("%s: %s, %s", root, due[0].url, due[1].url)
	}
}

// The marketplace's own preferred-URL lookup gives what the registry scan
// gives, for every creator each directory's fixture lists.
func TestMarketplacePreferredURLMatchesTheRegistry(t *testing.T) {
	for _, s := range scraper.All() {
		dir, ok := s.(scraper.CreatorDirectory)
		if !ok || dir.ID() == mdSc.ID() || dir.ID() == mdActSc.ID() {
			continue
		}
		t.Run(dir.ID(), func(t *testing.T) {
			httpx.ReplayFixtures(t, filepath.Join("..", "internal", "scrapers", dir.ID(), "testdata", "directory"))
			m := &marketplace{root: "https://x.test", dir: dir}
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			urls, _, err := m.listCreators(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, u := range urls {
				for _, v := range []string{u, strings.Replace(u, "/creators/", "/", 1)} {
					v = normalizeInputURL(v)
					if got, want := m.preferredURL(v), scraper.PreferredStudioURL(v); got != want {
						t.Errorf("preferredURL(%q) = %q, registry says %q", v, got, want)
					}
				}
			}
		})
	}
}
