package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/models"
)

// Each fixture was written by a released build; testdata/migrations/README.md
// says which and how.
var releasedSchemas = []int{0, 1, 2, 9, 11}

func fxTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func fxTimePtr(s string) *time.Time {
	t := fxTime(s)
	return &t
}

type fixtureStudio struct {
	Studio models.Studio
	Scenes []models.Scene
}

// wantAfterMigration is the seed (testdata/migrations/seed) as it must read
// once a database written by a build at schema `from` is migrated.
func wantAfterMigration(from int) []fixtureStudio {
	const site = "examplesite"
	a, b, c := "https://www.example.com/studio-a", "https://example.com/studio-b", "https://www.example.com/studio-c"

	// first_seen_at did not exist before migration 4, which backfills it from
	// scraped_at; external IDs before migration 5 were never stored; currency
	// arrived with migration 11.
	firstSeen := func(seed, scraped string) time.Time {
		if from < 4 {
			return fxTime(scraped)
		}
		return fxTime(seed)
	}
	ext := func(id string) map[string]string {
		if from < 5 {
			return nil
		}
		return map[string]string{"stashdb": id}
	}
	cur := ""
	if from >= 11 {
		cur = "USD"
	}

	a1 := models.Scene{
		ID: "a1", SiteID: site, StudioURL: a, Title: "Scene A1", URL: "https://www.example.com/studio-a/a1",
		Date: fxTime("2024-01-15T00:00:00Z"), Description: "First scene.",
		Thumbnail: "https://cdn.example.com/a1.jpg", Preview: "https://cdn.example.com/a1.mp4",
		Performers: []string{"Alice", "Bob"}, Director: "Dee", Studio: "Studio A",
		Tags: []string{"tag-one", "tag-two"}, Categories: []string{"cat-one"},
		Series: "Series A", SeriesPart: 2,
		Duration: 1800, Resolution: "1080p", Width: 1920, Height: 1080, Format: "mp4",
		Views: 100, Likes: 10, Comments: 1,
		ExternalIDs: ext("uuid-a1"),
		PriceHistory: []models.PriceSnapshot{
			{Date: fxTime("2024-02-01T10:00:00Z"), Regular: 9.99, Currency: cur},
			{Date: fxTime("2024-03-01T10:00:00Z"), Regular: 9.99, Discounted: 4.99, IsOnSale: true, DiscountPercent: 50, Currency: cur},
		},
		LowestPrice: 4.99, LowestPriceDate: fxTimePtr("2024-03-01T10:00:00Z"),
		FirstSeenAt: firstSeen("2024-02-01T10:00:00Z", "2024-03-01T10:00:00Z"),
		ScrapedAt:   fxTime("2024-03-01T10:00:00Z"),
	}
	a2 := models.Scene{
		ID: "a2", SiteID: site, StudioURL: a, Title: "Scene A2", URL: "https://www.example.com/studio-a/a2",
		Date: fxTime("2024-01-20T00:00:00Z"), Performers: []string{"Bob"}, Studio: "Studio A",
		Tags:        []string{"tag-two"},
		FirstSeenAt: firstSeen("2024-02-01T10:00:00Z", "2024-02-15T10:00:00Z"),
		ScrapedAt:   fxTime("2024-02-15T10:00:00Z"), DeletedAt: fxTimePtr("2024-03-01T10:00:00Z"),
	}
	b1 := models.Scene{
		ID: "b1", SiteID: site, StudioURL: b, Title: "Scene B1", URL: "https://example.com/studio-b/b1",
		Date: fxTime("2024-02-10T00:00:00Z"), Performers: []string{"Carol"}, Studio: "Studio B",
		Tags: []string{"tag-three"}, Categories: []string{"cat-two"},
		PriceHistory: []models.PriceSnapshot{{Date: fxTime("2024-03-02T10:00:00Z"), IsFree: true}},
		FirstSeenAt:  fxTime("2024-03-02T10:00:00Z"), ScrapedAt: fxTime("2024-03-02T10:00:00Z"),
	}
	// c1 is stored under two spellings of studio C (schema 2 and later; before
	// that the scene key had no studio URL, so only the newer file is in those
	// fixtures). The newer row wins outright, relations included; price history
	// is the union of both.
	c1 := models.Scene{
		ID: "c1", SiteID: site, StudioURL: c, Title: "Scene C1", URL: "https://www.example.com/studio-c/c1",
		Date: fxTime("2023-12-01T00:00:00Z"), Performers: []string{"Alice"}, Studio: "Studio C",
		Tags: []string{"good"}, ExternalIDs: ext("uuid-new"),
		PriceHistory: []models.PriceSnapshot{{Date: fxTime("2024-03-03T10:00:00Z"), Regular: 10}},
		LowestPrice:  10, LowestPriceDate: fxTimePtr("2024-03-03T10:00:00Z"),
		FirstSeenAt: fxTime("2024-03-03T10:00:00Z"), ScrapedAt: fxTime("2024-03-03T10:00:00Z"),
	}
	cStudio := models.Studio{URL: c, SiteID: site, Name: "Studio C", AddedAt: fxTime("2024-03-03T10:00:00Z"), LastScrapedAt: fxTimePtr("2024-03-03T10:00:00Z")}
	if from >= 2 {
		c1.PriceHistory = append([]models.PriceSnapshot{{Date: fxTime("2024-01-01T10:00:00Z"), Regular: 12.5}}, c1.PriceHistory...)
		cStudio.AddedAt = fxTime("2024-01-01T10:00:00Z")
	}
	if from >= 11 {
		// fss 1.35 merged the two spellings at import time; the store keeps the
		// earliest first sighting.
		c1.FirstSeenAt = fxTime("2024-01-01T10:00:00Z")
	}

	return []fixtureStudio{
		{models.Studio{URL: b, SiteID: site, Name: "Studio B", AddedAt: fxTime("2024-03-02T10:00:00Z"), LastScrapedAt: fxTimePtr("2024-03-02T10:00:00Z")}, []models.Scene{b1}},
		{models.Studio{URL: a, SiteID: site, Name: "Studio A", AddedAt: fxTime("2024-02-01T10:00:00Z"), LastScrapedAt: fxTimePtr("2024-03-01T10:00:00Z")}, []models.Scene{a1, a2}},
		{cStudio, []models.Scene{c1}},
	}
}

func copyFixture(t *testing.T, schema int) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "migrations", fmt.Sprintf("schema%d.db", schema)))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "fss.db")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func dumpStudios(t *testing.T, s *SQLite) []fixtureStudio {
	t.Helper()
	studios, err := s.ListStudios()
	if err != nil {
		t.Fatal(err)
	}
	sort.Slice(studios, func(i, j int) bool { return studios[i].URL < studios[j].URL })
	var out []fixtureStudio
	for _, st := range studios {
		scenes, err := s.Load(KeyFor(st.URL))
		if err != nil {
			t.Fatal(err)
		}
		sort.Slice(scenes, func(i, j int) bool { return scenes[i].ID < scenes[j].ID })
		out = append(out, fixtureStudio{st, scenes})
	}
	return out
}

// dumpTables renders every row of every table, and the schema, as sorted text.
func dumpTables(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT type, name, COALESCE(sql, '') FROM sqlite_master ORDER BY type, name`)
	if err != nil {
		t.Fatal(err)
	}
	var out, tables []string
	for rows.Next() {
		var typ, name, ddl string
		if err := rows.Scan(&typ, &name, &ddl); err != nil {
			t.Fatal(err)
		}
		out = append(out, typ+" "+name+": "+ddl)
		if typ == "table" {
			tables = append(tables, name)
		}
	}
	_ = rows.Close()
	for _, table := range tables {
		r, err := db.Query(`SELECT * FROM "` + table + `"`)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := r.Columns()
		var lines []string
		for r.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := r.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			var parts []string
			for i, c := range cols {
				parts = append(parts, fmt.Sprintf("%s=%v", c, vals[i]))
			}
			lines = append(lines, table+" "+strings.Join(parts, " "))
		}
		_ = r.Close()
		sort.Strings(lines)
		out = append(out, lines...)
	}
	return out
}

func fxContains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func diffDump(t *testing.T, what string, got, want []string) {
	t.Helper()
	if reflect.DeepEqual(got, want) {
		return
	}
	g := map[string]bool{}
	for _, l := range got {
		g[l] = true
	}
	w := map[string]bool{}
	for _, l := range want {
		w[l] = true
	}
	for _, l := range want {
		if !g[l] {
			t.Errorf("%s: lost   %s", what, l)
		}
	}
	for _, l := range got {
		if !w[l] {
			t.Errorf("%s: gained %s", what, l)
		}
	}
}

func checkDump(t *testing.T, what string, got, want []fixtureStudio) {
	t.Helper()
	if reflect.DeepEqual(got, want) {
		return
	}
	g, _ := json.MarshalIndent(got, "", "  ")
	w, _ := json.MarshalIndent(want, "", "  ")
	t.Errorf("%s:\n got %s\nwant %s", what, g, w)
}

func TestMigrationFromReleasedSchemas(t *testing.T) {
	for _, from := range releasedSchemas {
		t.Run(fmt.Sprintf("schema%d", from), func(t *testing.T) {
			path := copyFixture(t, from)
			if _, err := OpenSQLiteExisting(path); !errors.Is(err, ErrSchemaOlder) {
				t.Fatalf("read-only open before migrating: err = %v, want ErrSchemaOlder", err)
			}

			s, err := NewSQLite(path)
			if err != nil {
				t.Fatalf("migrating open: %v", err)
			}
			if v, err := s.schemaVersion(); err != nil || v != 13 {
				t.Fatalf("schema version = %d (%v), want 13", v, err)
			}
			if missing, err := s.JunctionTablesMissingCascade(); err != nil || len(missing) > 0 {
				t.Errorf("junction tables without cascade: %v (%v)", missing, err)
			}
			want := wantAfterMigration(from)
			checkDump(t, "after migration", dumpStudios(t, s), want)
			migrated := dumpTables(t, s.db)
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}

			s, err = NewSQLite(path)
			if err != nil {
				t.Fatalf("second open: %v", err)
			}
			diffDump(t, "second open", dumpTables(t, s.db), migrated)

			// Saving what was loaded may re-stamp content_hash and junction
			// positions, but must leave every scene reading the same.
			for _, st := range want {
				scenes, err := s.Load(KeyFor(st.Studio.URL))
				if err != nil {
					t.Fatal(err)
				}
				if err := s.Save(KeyFor(st.Studio.URL), scenes); err != nil {
					t.Fatalf("save %s: %v", st.Studio.URL, err)
				}
			}
			checkDump(t, "after save", dumpStudios(t, s), want)
			// The legacy JSON columns were superseded by the junction tables in
			// migration 1 and are written empty; junction positions backfilled
			// to 0 by migration 3 get their real values.
			rewritten := map[string][]string{
				"scenes":           {"content_hash", "performers", "tags", "categories"},
				"scene_performers": {"position"},
				"scene_tags":       {"position"},
				"scene_categories": {"position"},
			}
			diffDump(t, "save", dumpSkipping(dumpTables(t, s.db), rewritten), dumpSkipping(migrated, rewritten))
			saved := dumpTables(t, s.db)
			for _, st := range want {
				scenes, _ := s.Load(KeyFor(st.Studio.URL))
				if err := s.Save(KeyFor(st.Studio.URL), scenes); err != nil {
					t.Fatal(err)
				}
			}
			diffDump(t, "second save", dumpTables(t, s.db), saved)
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}

			ro, err := OpenSQLiteExisting(path)
			if err != nil {
				t.Fatalf("read-only open after migrating: %v", err)
			}
			defer func() { _ = ro.Close() }()
			checkDump(t, "read-only", dumpStudios(t, ro), want)
		})
	}
}

// dumpSkipping drops the named columns from a dump made by dumpTables.
func dumpSkipping(lines []string, cols map[string][]string) []string {
	var out []string
	for _, l := range lines {
		table, _, _ := strings.Cut(l, " ")
		if skip := cols[table]; len(skip) > 0 {
			var kept []string
			for _, f := range strings.Split(l, " ") {
				name, _, _ := strings.Cut(f, "=")
				if !fxContains(skip, name) {
					kept = append(kept, f)
				}
			}
			l = strings.Join(kept, " ")
		}
		out = append(out, l)
	}
	return out
}

// Schemas 5-8 were never released, but they are the only ones whose collisions
// can carry external IDs.
func TestMigration9KeepsOnlyTheWinnersRelations(t *testing.T) {
	s := newTestDB(t)
	older, newer := "http://x.com/a", "https://x.com/a"
	save := func(sc models.Scene) {
		t.Helper()
		if err := s.Save(KeyFor(newer), []models.Scene{sc}); err != nil {
			t.Fatal(err)
		}
	}
	save(models.Scene{ID: "1", SiteID: "x", StudioURL: newer, Title: "old", URL: "u", ScrapedAt: fxTime("2024-01-01T00:00:00Z"),
		Tags: []string{"stale", "good"}, Performers: []string{"Mangled Alice"}, Categories: []string{"c-old"},
		ExternalIDs: map[string]string{"stashdb": "OLD", "tpdb": "only-old"}})
	if _, err := s.db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"scene_performers", "scene_tags", "scene_categories", "scene_external_ids", "price_history"} {
		if _, err := s.db.Exec(`UPDATE `+table+` SET studio_url = ?`, older); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(`UPDATE scenes SET studio_url = ?`, older); err != nil {
		t.Fatal(err)
	}
	if err := s.enableForeignKeys(); err != nil {
		t.Fatal(err)
	}
	save(models.Scene{ID: "1", SiteID: "x", StudioURL: newer, Title: "new", URL: "u", ScrapedAt: fxTime("2024-02-01T00:00:00Z"),
		Tags: []string{"good"}, Performers: []string{"Alice"}, Categories: []string{"c-new"},
		ExternalIDs: map[string]string{"stashdb": "NEW"}})
	setVersion(t, s, 8)
	if err := s.migrate(); err != nil {
		t.Fatal(err)
	}

	got, err := s.Load(KeyFor(newer))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d scenes, want 1", len(got))
	}
	sc := got[0]
	if sc.Title != "new" ||
		!reflect.DeepEqual(sc.Tags, []string{"good"}) ||
		!reflect.DeepEqual(sc.Performers, []string{"Alice"}) ||
		!reflect.DeepEqual(sc.Categories, []string{"c-new"}) ||
		!reflect.DeepEqual(sc.ExternalIDs, map[string]string{"stashdb": "NEW"}) {
		t.Errorf("merged scene = title %q tags %v performers %v categories %v ext %v; want only the newer row's",
			sc.Title, sc.Tags, sc.Performers, sc.Categories, sc.ExternalIDs)
	}
}
