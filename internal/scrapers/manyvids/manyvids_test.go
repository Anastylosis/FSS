package manyvids

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/parseutil"
	"github.com/Anastylosis/FSS/scraper"
)

// ---- MatchesURL ----

func TestMatchesURL(t *testing.T) {
	s := New()
	cases := []struct {
		url   string
		match bool
	}{
		{"https://www.manyvids.com/Profile/590705/bettie-bondage/Store/Videos", true},
		{"http://manyvids.com/Profile/123/some-creator/Store/Videos", true},
		{"https://www.manyvids.com/Profile/590705/bettie-bondage/Store/Videos/", true},
		{"https://www.manyvids.com/Profile/590705/bettie-bondage", false},
		{"https://clips4sale.com/studio/123", false},
		{"https://www.manyvids.com/Video/7342578/fostering-the-bully", false},
		{"", false},
	}
	for _, c := range cases {
		got := s.MatchesURL(c.url)
		if got != c.match {
			t.Errorf("MatchesURL(%q) = %v, want %v", c.url, got, c.match)
		}
	}
}

// ---- creatorID ----

func TestCreatorID(t *testing.T) {
	cases := []struct {
		url     string
		want    string
		wantErr bool
	}{
		{"https://www.manyvids.com/Profile/590705/bettie-bondage/Store/Videos", "590705", false},
		{"https://www.manyvids.com/Profile/999/creator/Store/Videos", "999", false},
		{"https://clips4sale.com/studio/123", "", true},
	}
	for _, c := range cases {
		got, err := creatorID(c.url)
		if (err != nil) != c.wantErr {
			t.Errorf("creatorID(%q) error = %v, wantErr %v", c.url, err, c.wantErr)
			continue
		}
		if got != c.want {
			t.Errorf("creatorID(%q) = %q, want %q", c.url, got, c.want)
		}
	}
}

// ---- parseDuration ----

func TestParseDuration(t *testing.T) {
	cases := []struct {
		input string
		want  int
	}{
		{"33:31", 2011},
		{"0:30", 30},
		{"1:00:00", 3600},
		{"1:05:30", 3930},
		{"15:29", 929},
		{"0:00", 0},
		{"", 0},
	}
	for _, c := range cases {
		got := parseutil.ParseDurationColon(c.input)
		if got != c.want {
			t.Errorf("parseutil.ParseDurationColon(%q) = %d, want %d", c.input, got, c.want)
		}
	}
}

// ---- toScene (uses real fixture data from ManyVids API) ----

// fixtureDetail mirrors the real GET /store/video/7342578 response.
var fixtureDetail = detailItem{
	ID:            "7342578",
	Title:         "Fostering the Bully",
	LaunchDate:    "2026-03-07T02:26:19.000Z",
	VideoDuration: "33:31",
	Description:   "You've been bounced around a lot this last year",
	TagList:       []mvTag{{Label: "Bully"}, {Label: "Cougar"}, {Label: "MILF"}, {Label: "POV"}},
	Screenshot:    "https://ods.manyvids.com/590705/58aad4459ab6757ec96dd40457280085-131/screenshots/custom_1_360_69ab8992ea079.jpg",
	Model:         mvModel{DisplayName: "Bettie Bondage"},
	Resolution:    "4K",
	Width:         3840,
	Height:        2160,
	Extension:     "MP4",
	URL:           "/Video/7342578/fostering-the-bully",
	ViewsRaw:      7666,
	LikesRaw:      242,
	Comments:      12,
	Price:         mvPrice{Free: false, OnSale: true, Regular: "29.99", DiscountedPrice: "23.99", PromoRate: 20},
}

const (
	testStudioURL  = "https://www.manyvids.com/Profile/590705/bettie-bondage/Store/Videos"
	testPreviewURL = "https://ods.manyvids.com/590705/preview.mp4"
)

func TestToScene(t *testing.T) {
	now := time.Date(2026, 4, 22, 10, 0, 0, 0, time.UTC)
	scene, err := toScene(testStudioURL, defaultSiteBase, fixtureDetail, testPreviewURL, now)
	if err != nil {
		t.Fatalf("toScene: %v", err)
	}

	str := func(field, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("%s = %q, want %q", field, got, want)
		}
	}
	num := func(field string, got, want int) {
		t.Helper()
		if got != want {
			t.Errorf("%s = %d, want %d", field, got, want)
		}
	}

	str("ID", scene.ID, "7342578")
	str("SiteID", scene.SiteID, "manyvids")
	str("StudioURL", scene.StudioURL, testStudioURL)
	str("Title", scene.Title, "Fostering the Bully")
	str("URL", scene.URL, "https://www.manyvids.com/Video/7342578/fostering-the-bully")
	str("Thumbnail", scene.Thumbnail, fixtureDetail.Screenshot)
	str("Preview", scene.Preview, testPreviewURL)
	str("Studio", scene.Studio, "Bettie Bondage")
	str("Resolution", scene.Resolution, "4K")
	str("Format", scene.Format, "MP4")
	num("Width", scene.Width, 3840)
	num("Height", scene.Height, 2160)
	num("Duration", scene.Duration, 2011)
	num("Views", scene.Views, 7666)
	num("Likes", scene.Likes, 242)
	num("Comments", scene.Comments, 12)

	if len(scene.Performers) != 1 || scene.Performers[0] != "Bettie Bondage" {
		t.Errorf("Performers = %v, want [Bettie Bondage]", scene.Performers)
	}

	wantTags := []string{"Bully", "Cougar", "MILF", "POV"}
	if len(scene.Tags) != len(wantTags) {
		t.Errorf("Tags = %v, want %v", scene.Tags, wantTags)
	} else {
		for i, tag := range wantTags {
			if scene.Tags[i] != tag {
				t.Errorf("Tags[%d] = %q, want %q", i, scene.Tags[i], tag)
			}
		}
	}

	wantDate := time.Date(2026, 3, 7, 2, 26, 19, 0, time.UTC)
	if !scene.Date.Equal(wantDate) {
		t.Errorf("Date = %v, want %v", scene.Date, wantDate)
	}

	if len(scene.PriceHistory) != 1 {
		t.Fatalf("PriceHistory len = %d, want 1", len(scene.PriceHistory))
	}
	p := scene.PriceHistory[0]
	if p.Regular != 29.99 {
		t.Errorf("Price.Regular = %v, want 29.99", p.Regular)
	}
	if p.Discounted != 23.99 {
		t.Errorf("Price.Discounted = %v, want 23.99", p.Discounted)
	}
	if !p.IsOnSale {
		t.Error("Price.IsOnSale = false, want true")
	}
	if p.DiscountPercent != 20 {
		t.Errorf("Price.DiscountPercent = %d, want 20", p.DiscountPercent)
	}
	if scene.LowestPrice != 23.99 {
		t.Errorf("LowestPrice = %v, want 23.99", scene.LowestPrice)
	}
}

// ---- AddPrice lowest-price tracking ----

func TestAddPriceLowestTracking(t *testing.T) {
	now := time.Now().UTC()
	scene, _ := toScene(testStudioURL, defaultSiteBase, fixtureDetail, testPreviewURL, now)
	// Effective price after first scrape is 23.99 (on sale).

	// Second scrape: price goes up, lowest should not change.
	scene.AddPrice(models.PriceSnapshot{Date: now, Regular: 35.00, IsFree: false, IsOnSale: false})
	if scene.LowestPrice != 23.99 {
		t.Errorf("LowestPrice after price increase = %v, want 23.99", scene.LowestPrice)
	}

	// Third scrape: drops to a new low.
	lower := now.Add(time.Hour)
	scene.AddPrice(models.PriceSnapshot{Date: lower, Regular: 29.99, Discounted: 9.99, IsOnSale: true})
	if scene.LowestPrice != 9.99 {
		t.Errorf("LowestPrice after new low = %v, want 9.99", scene.LowestPrice)
	}
	if scene.LowestPriceDate == nil || !scene.LowestPriceDate.Equal(lower) {
		t.Errorf("LowestPriceDate not updated correctly, got %v", scene.LowestPriceDate)
	}
	if len(scene.PriceHistory) != 3 {
		t.Errorf("PriceHistory len = %d, want 3", len(scene.PriceHistory))
	}
}

// ---- fetchPage via httptest ----

func TestFetchPage(t *testing.T) {
	want := listResponse{
		StatusCode: 200,
		Data: []listItem{
			{ID: "111", Preview: struct {
				URL string `json:"url"`
			}{URL: "https://cdn.example.com/111.mp4"}},
			{ID: "222", Preview: struct {
				URL string `json:"url"`
			}{URL: "https://cdn.example.com/222.mp4"}},
		},
		Pagination: pagination{TotalPages: 2, CurrentPage: 1, NextPage: 2},
	}

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(want)
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client(), apiBase: ts.URL, siteBase: defaultSiteBase}
	entries, totalPages, err := s.fetchPage(context.Background(), "590705", 1)
	if err != nil {
		t.Fatalf("fetchPage: %v", err)
	}
	if totalPages != 2 {
		t.Errorf("totalPages = %d, want 2", totalPages)
	}
	if len(entries) != 2 {
		t.Fatalf("entries len = %d, want 2", len(entries))
	}
	if entries[0].id != "111" || entries[1].id != "222" {
		t.Errorf("entry IDs = %q %q", entries[0].id, entries[1].id)
	}
	if entries[0].previewURL != "https://cdn.example.com/111.mp4" {
		t.Errorf("previewURL = %q", entries[0].previewURL)
	}
}

// ---- ListScenes end-to-end via httptest ----

func TestListScenes(t *testing.T) {
	detailFixtures := map[string]detailItem{
		"111": {ID: "111", Title: "Scene One", VideoDuration: "10:00",
			Model: mvModel{DisplayName: "Alice"}, Price: mvPrice{Regular: "9.99"},
			LaunchDate: "2026-01-01T00:00:00Z"},
		"222": {ID: "222", Title: "Scene Two", VideoDuration: "20:00",
			Model: mvModel{DisplayName: "Alice"}, Price: mvPrice{Regular: "14.99"},
			LaunchDate: "2026-01-02T00:00:00Z"},
		"333": {ID: "333", Title: "Scene Three", VideoDuration: "30:00",
			Model: mvModel{DisplayName: "Alice"}, Price: mvPrice{Regular: "19.99"},
			LaunchDate: "2025-12-01T00:00:00Z"},
	}

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		if strings.Contains(r.URL.Path, "/store/videos/") {
			var resp listResponse
			switch r.URL.Query().Get("page") {
			case "", "1":
				resp = listResponse{
					StatusCode: 200,
					Data:       []listItem{{ID: "111"}, {ID: "222"}},
					Pagination: pagination{TotalPages: 2, CurrentPage: 1, NextPage: 2},
				}
			case "2":
				resp = listResponse{
					StatusCode: 200,
					Data:       []listItem{{ID: "333"}},
					Pagination: pagination{TotalPages: 2, CurrentPage: 2},
				}
			default:
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}

		// /store/video/{id}
		parts := strings.Split(strings.TrimSuffix(r.URL.Path, "/"), "/")
		id := parts[len(parts)-1]
		item, ok := detailFixtures[id]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(detailResponse{StatusCode: 200, Data: item})
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client(), apiBase: ts.URL, siteBase: defaultSiteBase}
	ch, err := s.ListScenes(context.Background(), testStudioURL, scraper.ListOpts{Workers: 2})
	if err != nil {
		t.Fatalf("ListScenes: %v", err)
	}

	got := map[string]string{}
	for result := range ch {
		if result.Kind != scraper.KindScene {
			continue
		}
		got[result.Scene.ID] = result.Scene.Title
	}

	if len(got) != 3 {
		t.Fatalf("got %d scenes, want 3: %v", len(got), got)
	}
	want := map[string]string{"111": "Scene One", "222": "Scene Two", "333": "Scene Three"}
	for id, title := range want {
		if got[id] != title {
			t.Errorf("scene %s title = %q, want %q", id, got[id], title)
		}
	}
}

// ---- ListScenes early-stop on KnownIDs ----

func TestListScenesKnownIDs(t *testing.T) {
	detailFixtures := map[string]detailItem{
		"111": {ID: "111", Title: "Fresh", VideoDuration: "10:00",
			Model: mvModel{DisplayName: "Alice"}, Price: mvPrice{Regular: "9.99"},
			LaunchDate: "2026-01-03T00:00:00Z"},
		"222": {ID: "222", Title: "Known", VideoDuration: "20:00",
			Model: mvModel{DisplayName: "Alice"}, Price: mvPrice{Regular: "14.99"},
			LaunchDate: "2026-01-02T00:00:00Z"},
		"333": {ID: "333", Title: "Older known", VideoDuration: "30:00",
			Model: mvModel{DisplayName: "Alice"}, Price: mvPrice{Regular: "19.99"},
			LaunchDate: "2026-01-01T00:00:00Z"},
	}

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "/store/videos/") {
			resp := listResponse{
				StatusCode: 200,
				Data:       []listItem{{ID: "111"}, {ID: "222"}, {ID: "333"}},
				Pagination: pagination{TotalPages: 1, CurrentPage: 1},
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		parts := strings.Split(strings.TrimSuffix(r.URL.Path, "/"), "/")
		id := parts[len(parts)-1]
		item, ok := detailFixtures[id]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(detailResponse{StatusCode: 200, Data: item})
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client(), apiBase: ts.URL, siteBase: defaultSiteBase}
	// Workers: 1 keeps detail-fetch order deterministic so we can verify that
	// only the fresh scene was fetched, not the ones past the known marker.
	ch, err := s.ListScenes(context.Background(), testStudioURL, scraper.ListOpts{
		Workers:  1,
		KnownIDs: map[string]bool{"222": true},
	})
	if err != nil {
		t.Fatalf("ListScenes: %v", err)
	}

	var scenes []scraper.SceneResult
	sawStoppedEarly := false
	for r := range ch {
		switch r.Kind {
		case scraper.KindStoppedEarly:
			sawStoppedEarly = true
		case scraper.KindScene:
			scenes = append(scenes, r)
		case scraper.KindError:
			t.Errorf("unexpected error: %v", r.Err)
		}
	}

	// The page is finished past the known card: 333 is not stored.
	if len(scenes) != 2 {
		t.Fatalf("got %d scenes, want 2 (known 222 skipped, rest of page kept)", len(scenes))
	}
	if scenes[0].Scene.ID != "111" || scenes[1].Scene.ID != "333" {
		t.Errorf("scene IDs = %q, %q, want 111, 333", scenes[0].Scene.ID, scenes[1].Scene.ID)
	}
	if !sawStoppedEarly {
		t.Error("expected StoppedEarly signal, got none")
	}
}

// --- golden fixture ----------------------------------------------------------
//
// The other tests build the API response from Go structs, so encode and decode
// share the struct tag and a renamed tag round-trips unnoticed. This one serves
// a page captured verbatim from api.manyvids.com. Each assertion names the field
// it pins.
//
// The awkward parts, all of which a hand-built fixture gets right by accident:
// `id` is a JSON *string*, `duration` is "34:33" rather than seconds, and `price`
// is a nested object whose `regular` is also a string.
func TestGoldenStoreVideos(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("testdata", "store_videos.json"))
	if err != nil {
		t.Fatal(err)
	}
	// Each scene needs its own detail payload — the listing supplies only the id
	// and preview, and toScene reads everything else from the detail response.
	details := map[string]string{}
	for _, id := range []string{"7600563", "7586301"} {
		b, err := os.ReadFile(filepath.Join("testdata", "store_video_"+id+".json"))
		if err != nil {
			t.Fatal(err)
		}
		details["/store/video/"+id] = string(b)
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if d, ok := details[r.URL.Path]; ok {
			_, _ = fmt.Fprint(w, d)
			return
		}
		if r.URL.Query().Get("page") != "1" {
			_, _ = w.Write([]byte(`{"statusCode":200,"data":[],"pagination":{"totalPages":1,"currentPage":2}}`))
			return
		}
		_, _ = w.Write(body)
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client(), apiBase: ts.URL, siteBase: defaultSiteBase}
	ch, err := s.ListScenes(context.Background(),
		"https://www.manyvids.com/Profile/590705/bettie-bondage/Store/Videos", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	scenes := testutil.CollectScenes(t, ch)
	if len(scenes) != 2 {
		t.Fatalf("got %d scenes from the captured page, want 2", len(scenes))
	}

	var sc *models.Scene
	for i := range scenes {
		if scenes[i].ID == "7600563" {
			sc = &scenes[i]
		}
	}
	if sc == nil {
		t.Fatalf("scene 7600563 missing (data[].id, a JSON string); got %v", scenes)
	}
	if sc.Title != "Tricking Your Best Friend's Wife" {
		t.Errorf("Title = %q (data[].title)", sc.Title)
	}
	// duration is "34:33".
	if sc.Duration != 34*60+33 {
		t.Errorf("Duration = %d (data[].duration \"34:33\"), want %d", sc.Duration, 34*60+33)
	}
	if sc.Date.Format("2006-01-02") != "2026-06-18" {
		t.Errorf("Date = %v (data[].launchDate), want 2026-06-18", sc.Date)
	}
	if !strings.Contains(sc.URL, "tricking-your-best-friends-wife") {
		t.Errorf("URL = %q (data[].slug)", sc.URL)
	}
	if sc.Thumbnail == "" {
		t.Error("Thumbnail is empty (data[].thumbnail.url)")
	}
	// The detail payload sends views as the *string* "6.3K" and likes as "25",
	// with numeric viewsRaw/likesRaw alongside — an easy pair to mix up.
	if sc.Likes != 25 {
		t.Errorf("Likes = %d (detail likes/likesRaw), want 25", sc.Likes)
	}
	if sc.Views == 0 {
		t.Error("Views is 0 (detail views \"6.3K\" / viewsRaw)")
	}
	if sc.Width != 3840 || sc.Height != 2160 {
		t.Errorf("dimensions = %dx%d (detail width/height), want 3840x2160", sc.Width, sc.Height)
	}
	if len(sc.Tags) == 0 {
		t.Error("Tags is empty (detail tagList[].label)")
	}
	if len(sc.Performers) == 0 {
		t.Error("Performers is empty (detail model.displayName)")
	}
	// price.regular is the string "29.99"; free/onSale are both false here.
	if len(sc.PriceHistory) != 1 {
		t.Fatalf("PriceHistory = %+v, want one snapshot (data[].price)", sc.PriceHistory)
	}
	p := sc.PriceHistory[0]
	if p.Regular != 29.99 {
		t.Errorf("Regular = %v (data[].price.regular \"29.99\")", p.Regular)
	}
	if p.IsFree || p.IsOnSale {
		t.Errorf("IsFree/IsOnSale = %v/%v, want both false (data[].price.free/.onSale)", p.IsFree, p.IsOnSale)
	}
}

func TestKnownRoundTrip(t *testing.T) {
	var mu sync.Mutex
	details := map[string]int{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "/store/videos/") {
			resp := listResponse{StatusCode: 200}
			switch r.URL.Query().Get("page") {
			case "", "1":
				resp.Data = []listItem{{ID: "111"}, {ID: "222"}}
				resp.Pagination = pagination{TotalPages: 2, CurrentPage: 1, NextPage: 2}
			default:
				resp.Data = []listItem{{ID: "333"}, {ID: "444"}}
				resp.Pagination = pagination{TotalPages: 2, CurrentPage: 2}
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		parts := strings.Split(strings.TrimSuffix(r.URL.Path, "/"), "/")
		id := parts[len(parts)-1]
		mu.Lock()
		details[id]++
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(detailResponse{StatusCode: 200, Data: detailItem{ID: id, Title: "T " + id,
			Model: mvModel{DisplayName: "Alice"}, Price: mvPrice{Regular: "9.99"}, LaunchDate: "2026-01-01T00:00:00Z"}})
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client(), apiBase: ts.URL, siteBase: defaultSiteBase}
	first := testutil.KnownRoundTrip(t, func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		return s.ListScenes(context.Background(), testStudioURL, o)
	}, scraper.ListOpts{Workers: 1})
	if len(first) != 4 {
		t.Fatalf("first run emitted %d scenes, want 4", len(first))
	}
	total := 0
	for _, n := range details {
		total += n
	}
	// Run 1 fetches all four, run 2 none, run 3 the other card on page 1.
	if total != 5 {
		t.Errorf("detail requests = %d (%v), want 5", total, details)
	}
	if n := details[first[0].ID]; n != 1 {
		t.Errorf("known scene's detail requested %d times, want 1", n)
	}
}

func TestUnreadableDateIsReportedOnce(t *testing.T) {
	details := map[string]detailItem{
		"111": {ID: "111", Title: "Good", Model: mvModel{DisplayName: "A"}, LaunchDate: "2026-01-01T00:00:00Z"},
		"222": {ID: "222", Title: "Bad", Model: mvModel{DisplayName: "A"}, LaunchDate: "soon-ish"},
		"333": {ID: "333", Title: "NoDate", Model: mvModel{DisplayName: "A"}},
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/store/videos/") {
			_ = json.NewEncoder(w).Encode(listResponse{
				Data:       []listItem{{ID: "111"}, {ID: "222"}, {ID: "333"}},
				Pagination: pagination{TotalPages: 1, CurrentPage: 1},
			})
			return
		}
		parts := strings.Split(strings.TrimSuffix(r.URL.Path, "/"), "/")
		_ = json.NewEncoder(w).Encode(detailResponse{StatusCode: 200, Data: details[parts[len(parts)-1]]})
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client(), apiBase: ts.URL, siteBase: defaultSiteBase}
	ch, err := s.ListScenes(context.Background(), testStudioURL, scraper.ListOpts{Workers: 2})
	if err != nil {
		t.Fatal(err)
	}
	scenes, errs := 0, 0
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
			if r.Scene.DetailMissing {
				t.Errorf("scene %s marked DetailMissing", r.Scene.ID)
			}
		case scraper.KindError:
			errs++
			if scraper.Classify(r.Err) != scraper.FailureParse {
				t.Errorf("error %v is not a parse failure", r.Err)
			}
		}
	}
	if scenes != 3 || errs != 1 {
		t.Errorf("scenes=%d errs=%d, want 3/1", scenes, errs)
	}
}
