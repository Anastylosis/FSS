package store

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/models"
)

func seedPageStudios(t *testing.T, s *SQLite) {
	t.Helper()
	base := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	at := func(d int) *time.Time { v := base.AddDate(0, 0, d); return &v }
	for i, st := range []models.Studio{
		{URL: "https://a.example.com/one", SiteID: "s", Name: "alpha", LastScrapedAt: at(5)},
		{URL: "https://b.example.com/two", SiteID: "s", Name: "Bravo", LastScrapedAt: at(9)},
		{URL: "https://c.example.com/three", SiteID: "s", Name: "", LastScrapedAt: nil},
		{URL: "https://d.example.com/four", SiteID: "s", Name: "100% pure_milk", LastScrapedAt: at(5)},
		{URL: "https://e.example.com/five", SiteID: "s", Name: "Echo", LastScrapedAt: nil},
	} {
		st.AddedAt = base.AddDate(0, 0, i)
		if err := s.UpsertStudio(KeyFor(st.URL), st); err != nil {
			t.Fatal(err)
		}
	}
}

// pageURLs returns the first letter of each URL's host, which is unique per
// seeded studio.
func pageURLs(t *testing.T, s *SQLite, q StudioQuery) ([]string, int) {
	t.Helper()
	got, total, err := s.ListStudiosPage(q)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, st := range got {
		ids = append(ids, st.URL[len("https://"):len("https://")+1])
	}
	return ids, total
}

func TestListStudiosPageSortOrders(t *testing.T) {
	s := newTestDB(t)
	seedPageStudios(t, s)
	cases := []struct {
		name string
		q    StudioQuery
		want []string
	}{
		{"default added desc", StudioQuery{}, []string{"e", "d", "c", "b", "a"}},
		{"added asc", StudioQuery{Sort: "added", Asc: true}, []string{"a", "b", "c", "d", "e"}},
		// "100%..." sorts before letters; the unnamed studio is last either way.
		{"name asc", StudioQuery{Sort: "name", Asc: true}, []string{"d", "a", "b", "e", "c"}},
		{"name desc", StudioQuery{Sort: "name"}, []string{"e", "b", "a", "d", "c"}},
		// NULL last-scraped is last in both directions; ties break on url asc.
		{"scraped asc", StudioQuery{Sort: "scraped", Asc: true}, []string{"a", "d", "b", "c", "e"}},
		{"scraped desc", StudioQuery{Sort: "scraped"}, []string{"b", "a", "d", "c", "e"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, total := pageURLs(t, s, c.q)
			if !slices.Equal(got, c.want) || total != 5 {
				t.Errorf("got %v total %d, want %v total 5", got, total, c.want)
			}
		})
	}
	if _, _, err := s.ListStudiosPage(StudioQuery{Sort: "bogus"}); err == nil {
		t.Error("unknown sort must error")
	}
}

func TestListStudiosPageBoundaries(t *testing.T) {
	s := newTestDB(t)
	seedPageStudios(t, s)
	q := StudioQuery{Sort: "added", Asc: true}
	cases := []struct {
		limit, offset int
		want          []string
	}{
		{2, 0, []string{"a", "b"}},
		{2, 2, []string{"c", "d"}},
		{2, 4, []string{"e"}},
		{2, 5, nil},
		{2, 99, nil},
		{5, 0, []string{"a", "b", "c", "d", "e"}},
		{0, 3, []string{"d", "e"}},
		{0, 0, []string{"a", "b", "c", "d", "e"}},
	}
	for _, c := range cases {
		q.Limit, q.Offset = c.limit, c.offset
		got, total := pageURLs(t, s, q)
		if !slices.Equal(got, c.want) || total != 5 {
			t.Errorf("limit %d offset %d: got %v total %d, want %v", c.limit, c.offset, got, total, c.want)
		}
	}
}

func TestListStudiosPageFilter(t *testing.T) {
	s := newTestDB(t)
	seedPageStudios(t, s)
	cases := []struct {
		filter string
		want   []string
		total  int
	}{
		{"BRAVO", []string{"b"}, 1},
		{"c.example.com", []string{"c"}, 1}, // URL match, empty name
		{"%", []string{"d"}, 1},             // literal percent, not a wildcard
		{"_", []string{"d"}, 1},             // literal underscore
		{"0% p", []string{"d"}, 1},
		{"a_p", nil, 0}, // would match "alpha" if _ were a wildcard
		{`\`, nil, 0},
		{"example.com", []string{"e", "d", "c", "b", "a"}, 5},
		{"nomatch", nil, 0},
	}
	for _, c := range cases {
		got, total := pageURLs(t, s, StudioQuery{Filter: c.filter})
		if !slices.Equal(got, c.want) || total != c.total {
			t.Errorf("filter %q: got %v total %d, want %v total %d", c.filter, got, total, c.want, c.total)
		}
	}
	got, total := pageURLs(t, s, StudioQuery{Filter: "example", Limit: 2})
	if len(got) != 2 || total != 5 {
		t.Errorf("paged filter: %v total %d, want 2 rows of 5", got, total)
	}
}

func TestFlatListStudiosPageNoop(t *testing.T) {
	f := NewFlat(t.TempDir(), nil)
	got, total, err := f.ListStudiosPage(StudioQuery{Filter: "x", Limit: 5})
	if err != nil || got != nil || total != 0 {
		t.Errorf("flat: %v %d %v", got, total, err)
	}
}

// BenchmarkListStudiosPage measures one Library page over 135k studios.
func BenchmarkListStudiosPage(b *testing.B) {
	s, err := NewSQLite(b.TempDir() + "/bench.db")
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	tx, err := s.db.Begin()
	if err != nil {
		b.Fatal(err)
	}
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range 135000 {
		var last any
		if i%4 != 0 {
			last = base.Add(time.Duration(i) * time.Minute).Format(time.RFC3339)
		}
		if _, err := tx.Exec(`INSERT INTO studios (url, site_id, name, added_at, last_scraped_at) VALUES (?,?,?,?,?)`,
			fmt.Sprintf("https://www.clips4sale.com/studio/%d/studio-%d", i, i), "clips4sale",
			fmt.Sprintf("Studio Number %d", (i*7919)%135000),
			base.Add(time.Duration(i)*time.Second).Format(time.RFC3339), last); err != nil {
			b.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	for _, q := range []StudioQuery{
		{Sort: "added", Limit: 50},
		{Sort: "name", Asc: true, Limit: 50},
		{Sort: "name", Asc: true, Limit: 50, Offset: 100000},
		{Sort: "scraped", Limit: 50},
		{Sort: "name", Asc: true, Limit: 50, Filter: "number 12"},
		{Sort: "name", Asc: true, Limit: 50, Filter: "zzz-none"},
	} {
		b.Run(fmt.Sprintf("%s_asc%v_off%d_f%q", q.Sort, q.Asc, q.Offset, q.Filter), func(b *testing.B) {
			for b.Loop() {
				if _, _, err := s.ListStudiosPage(q); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
