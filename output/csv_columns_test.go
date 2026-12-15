package output

import (
	"encoding/csv"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/models"
)

// Readers index CSV columns by position, so this list may only grow at the end.
func TestCSVHeadersAreAppendOnly(t *testing.T) {
	pinned := []string{
		"id", "siteId", "studioUrl",
		"title", "url", "date", "description",
		"thumbnail", "preview",
		"performers", "director", "studio",
		"tags", "categories",
		"series", "seriesPart",
		"duration", "resolution", "width", "height", "format",
		"views", "likes", "comments",
		"lowestPrice", "lowestPriceDate", "priceHistory",
		"scrapedAt", "deletedAt",
		"firstSeenAt", "externalIds", "detailMissing",
	}
	if len(CSVHeaders) < len(pinned) || !slices.Equal(CSVHeaders[:len(pinned)], pinned) {
		t.Fatalf("CSVHeaders = %q\nwant it to start with %q; append new columns, never insert or reorder", CSVHeaders, pinned)
	}
}

func TestCSVRowMatchesHeaderByValue(t *testing.T) {
	at := func(day int) time.Time { return time.Date(2024, 1, day, 0, 0, 0, 0, time.UTC) }
	lowest, deleted := at(2), at(3)
	sc := models.Scene{
		ID: "id-1", SiteID: "site-2", StudioURL: "https://studio.example/3",
		ExternalIDs: map[string]string{"ext": "e4"},
		Title:       "title-5", URL: "https://scene.example/6", Date: at(7), Description: "desc-8",
		Thumbnail: "https://thumb.example/9", Preview: "https://preview.example/10",
		Performers: []string{"perf-a", "perf-b"}, Director: "dir-11", Studio: "studio-12",
		Tags: []string{"tag-a", "tag-b"}, Categories: []string{"cat-a", "cat-b"},
		Series: "series-13", SeriesPart: 14,
		Duration: 15, Resolution: "res-16", Width: 17, Height: 18, Format: "fmt-19",
		Views: 20, Likes: 21, Comments: 22,
		PriceHistory:    []models.PriceSnapshot{{Date: at(23), Regular: 24}},
		LowestPrice:     25.5,
		LowestPriceDate: &lowest,
		FirstSeenAt:     at(26),
		ScrapedAt:       at(27),
		DeletedAt:       &deleted,
		DetailMissing:   true,
	}
	want := map[string]string{
		"id": "id-1", "siteId": "site-2", "studioUrl": "https://studio.example/3",
		"title": "title-5", "url": "https://scene.example/6", "date": "2024-01-07T00:00:00Z", "description": "desc-8",
		"thumbnail": "https://thumb.example/9", "preview": "https://preview.example/10",
		"performers": "perf-a|perf-b", "director": "dir-11", "studio": "studio-12",
		"tags": "tag-a|tag-b", "categories": "cat-a|cat-b",
		"series": "series-13", "seriesPart": "14",
		"duration": "15", "resolution": "res-16", "width": "17", "height": "18", "format": "fmt-19",
		"views": "20", "likes": "21", "comments": "22",
		"lowestPrice": "25.50", "lowestPriceDate": "2024-01-02T00:00:00Z",
		"priceHistory": `[{"date":"2024-01-23T00:00:00Z","regular":24,"isFree":false,"isOnSale":false}]`,
		"scrapedAt":    "2024-01-27T00:00:00Z", "deletedAt": "2024-01-03T00:00:00Z",
		"firstSeenAt": "2024-01-26T00:00:00Z", "externalIds": `{"ext":"e4"}`, "detailMissing": "true",
	}

	path := filepath.Join(t.TempDir(), "s.csv")
	if err := WriteCSV([]models.Scene{sc}, path); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	records, err := csv.NewReader(f).ReadAll()
	if err != nil || len(records) != 2 {
		t.Fatalf("read %d records, %v; want header and one row", len(records), err)
	}
	header, row := records[0], records[1]
	if len(header) != len(want) || len(row) != len(header) {
		t.Fatalf("%d header columns, %d row values, %d expected; give every new column a distinct value here", len(header), len(row), len(want))
	}
	for i, name := range header {
		if row[i] != want[name] {
			t.Errorf("column %d %q = %q, want %q", i, name, row[i], want[name])
		}
	}
}
