package clips4sale

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/scraper"
)

const testStudioURL = "https://www.clips4sale.com/studio/27897/bettie-bondage"

// pageHTML wraps clips in a minimal window.__remixContext page so the scraper
// can parse it the same way it parses a real C4S page.
func pageHTML(clips []c4sClip) []byte {
	ld := loaderData{Clips: clips, ClipsCount: len(clips), Page: 1}
	ldJSON, _ := json.Marshal(ld)
	ctx := map[string]interface{}{
		"state": map[string]interface{}{
			"loaderData": map[string]json.RawMessage{
				routeKey: ldJSON,
			},
		},
	}
	ctxJSON, _ := json.Marshal(ctx)
	return fmt.Appendf(nil, "<html><body><script>window.__remixContext = %s</script></body></html>", ctxJSON)
}

// ---- MatchesURL ----

func TestMatchesURL(t *testing.T) {
	s := New()
	cases := []struct {
		url   string
		match bool
	}{
		{"https://www.clips4sale.com/studio/27897/bettie-bondage", true},
		{"http://clips4sale.com/studio/123/some-studio", true},
		{"https://www.clips4sale.com/studio/27897/bettie-bondage/", true},
		// clip URLs must not match (second segment is numeric)
		{"https://www.clips4sale.com/studio/27897/31405019/rumor-has-it", false},
		// other sites
		{"https://www.manyvids.com/Profile/590705/bettie-bondage/Store/Videos", false},
		{"", false},
	}
	for _, c := range cases {
		got := s.MatchesURL(c.url)
		if got != c.match {
			t.Errorf("MatchesURL(%q) = %v, want %v", c.url, got, c.match)
		}
	}
}

// ---- studioParams ----

func TestStudioParams(t *testing.T) {
	cases := []struct {
		url      string
		wantID   string
		wantSlug string
		wantErr  bool
	}{
		{"https://www.clips4sale.com/studio/27897/bettie-bondage", "27897", "bettie-bondage", false},
		{"https://clips4sale.com/studio/999/my-studio", "999", "my-studio", false},
		{"https://www.manyvids.com/Profile/123", "", "", true},
	}
	for _, c := range cases {
		id, slug, err := studioParams(c.url)
		if (err != nil) != c.wantErr {
			t.Errorf("studioParams(%q) error = %v, wantErr %v", c.url, err, c.wantErr)
			continue
		}
		if id != c.wantID {
			t.Errorf("studioParams(%q) id = %q, want %q", c.url, id, c.wantID)
		}
		if slug != c.wantSlug {
			t.Errorf("studioParams(%q) slug = %q, want %q", c.url, slug, c.wantSlug)
		}
	}
}

// ---- parseDate ----

func TestParseDate(t *testing.T) {
	cases := []struct {
		input string
		want  time.Time
	}{
		{"1/24/25 10:22 PM", time.Date(2025, 1, 24, 22, 22, 0, 0, time.UTC)},
		{"6/29/25 2:05 PM", time.Date(2025, 6, 29, 14, 5, 0, 0, time.UTC)},
		{"12/1/24 12:00 AM", time.Date(2024, 12, 1, 0, 0, 0, 0, time.UTC)},
		{"", time.Time{}},
		{"bad", time.Time{}},
	}
	for _, c := range cases {
		got := parseDate(c.input)
		if !got.Equal(c.want) {
			t.Errorf("parseDate(%q) = %v, want %v", c.input, got, c.want)
		}
	}
}

// ---- parseScreenSize ----

func TestParseScreenSize(t *testing.T) {
	cases := []struct {
		input  string
		width  int
		height int
	}{
		{"3840x2160", 3840, 2160},
		{"1920x1080", 1920, 1080},
		{"1280x720", 1280, 720},
		{"", 0, 0},
		{"bad", 0, 0},
	}
	for _, c := range cases {
		w, h := parseScreenSize(c.input)
		if w != c.width || h != c.height {
			t.Errorf("parseScreenSize(%q) = %d×%d, want %d×%d", c.input, w, h, c.width, c.height)
		}
	}
}

// ---- stripHTML ----

func TestStripHTML(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"<p>Hello world</p>", "Hello world"},
		{"<p>You weren&#39;t planning on entering this</p>", "You weren't planning on entering this"},
		{"plain text", "plain text"},
		{"", ""},
	}
	for _, c := range cases {
		got := stripHTML(c.input)
		if got != c.want {
			t.Errorf("stripHTML(%q) = %q, want %q", c.input, got, c.want)
		}
	}
}

// ---- extractClips ----

func TestExtractClips(t *testing.T) {
	clips := []c4sClip{
		{ClipID: "111", Title: "Clip One"},
		{ClipID: "222", Title: "Clip Two"},
	}
	got, count, err := extractClips(pageHTML(clips))
	if err != nil {
		t.Fatalf("extractClips: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2", len(got))
	}
	if got[0].ClipID != "111" || got[1].ClipID != "222" {
		t.Errorf("IDs = %q %q", got[0].ClipID, got[1].ClipID)
	}
	if count != 2 {
		t.Errorf("count = %d, want 2", count)
	}
}

func TestExtractClipsNoMarker(t *testing.T) {
	_, _, err := extractClips([]byte("<html>no remix here</html>"))
	if err == nil {
		t.Error("expected error for missing remixContext")
	}
}

// ---- toScene (real fixture data) ----

var fixtureClip = c4sClip{
	ClipID:           "30455757",
	Title:            "Stepmom Helps You Win 4K",
	Link:             "/studio/27897/30455757/stepmom-helps-you-win-4k",
	DateDisplay:      "1/24/25 10:22 PM",
	Description:      "<p>You weren&#39;t planning on entering this</p>",
	CDNPreviewLgLink: "https://imagecdn.clips4sale.com/accounts99/27897/clip_images/previewlg_30455757.jpg",
	CustomPreviewURL: "https://imagecdn.clips4sale.com/accounts99/27897/clips_previews/prev_30455757.mp4",
	Performers:       []c4sPerformer{{StageName: "Bettie Bondage"}},
	StudioTitle:      "Bettie Bondage",
	CategoryName:     "taboo",
	RelatedCategoryLinks: []c4sRelatedCat{
		{Category: "Confessions"},
		{Category: "Jerk Off Instruction"},
		{Category: "Milf"},
		{Category: "POV"},
	},
	KeywordLinks: []c4sKeyword{
		{Keyword: "Milf"}, // duplicate — should be deduped
	},
	TimeMinutes:    50,
	ResolutionText: "4k",
	ScreenSize:     "3840x2160",
	Format:         "mp4",
	Price:          32.99,
}

func TestToScene(t *testing.T) {
	now := time.Date(2026, 4, 22, 10, 0, 0, 0, time.UTC)
	scene, err := toScene(testStudioURL, defaultSiteBase, fixtureClip, now)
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

	str("ID", scene.ID, "30455757")
	str("SiteID", scene.SiteID, "clips4sale")
	str("StudioURL", scene.StudioURL, testStudioURL)
	str("Title", scene.Title, "Stepmom Helps You Win 4K")
	str("URL", scene.URL, "https://www.clips4sale.com/studio/27897/30455757/stepmom-helps-you-win-4k")
	str("Description", scene.Description, "You weren't planning on entering this")
	str("Thumbnail", scene.Thumbnail, fixtureClip.CDNPreviewLgLink)
	str("Preview", scene.Preview, fixtureClip.CustomPreviewURL)
	str("Studio", scene.Studio, "Bettie Bondage")
	str("Resolution", scene.Resolution, "4K")
	str("Format", scene.Format, "MP4")
	num("Width", scene.Width, 3840)
	num("Height", scene.Height, 2160)
	num("Duration", scene.Duration, 3000) // 50 min × 60

	wantDate := time.Date(2025, 1, 24, 22, 22, 0, 0, time.UTC)
	if !scene.Date.Equal(wantDate) {
		t.Errorf("Date = %v, want %v", scene.Date, wantDate)
	}

	if len(scene.Performers) != 1 || scene.Performers[0] != "Bettie Bondage" {
		t.Errorf("Performers = %v, want [Bettie Bondage]", scene.Performers)
	}

	if len(scene.Categories) != 1 || scene.Categories[0] != "taboo" {
		t.Errorf("Categories = %v, want [taboo]", scene.Categories)
	}

	// 4 from related_category_links; "Milf" from keyword_links is a dupe → 4 unique.
	if len(scene.Tags) != 4 {
		t.Errorf("Tags = %v (len %d), want 4 unique tags", scene.Tags, len(scene.Tags))
	}

	if len(scene.PriceHistory) != 1 {
		t.Fatalf("PriceHistory len = %d, want 1", len(scene.PriceHistory))
	}
	p := scene.PriceHistory[0]
	if p.Regular != 32.99 {
		t.Errorf("Price.Regular = %v, want 32.99", p.Regular)
	}
	if p.IsOnSale {
		t.Error("Price.IsOnSale = true, want false")
	}
	if scene.LowestPrice != 32.99 {
		t.Errorf("LowestPrice = %v, want 32.99", scene.LowestPrice)
	}
}

// ---- fetchPage via httptest ----

func TestFetchPage(t *testing.T) {
	clips := []c4sClip{
		{ClipID: "111", Title: "Clip One", Price: 9.99},
		{ClipID: "222", Title: "Clip Two", Price: 14.99},
	}

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(pageHTML(clips))
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client(), siteBase: ts.URL, pageLimit: defaultPageLimit}
	lp, err := s.fetchPage(context.Background(), "27897", "bettie-bondage", 1)
	if err != nil {
		t.Fatalf("fetchPage: %v", err)
	}
	got := lp.clips
	if len(got) != 2 {
		t.Fatalf("clips len = %d, want 2", len(got))
	}
	if got[0].ClipID != "111" || got[1].ClipID != "222" {
		t.Errorf("clip IDs = %q %q", got[0].ClipID, got[1].ClipID)
	}
}

// ---- ListScenes end-to-end via httptest ----

func TestListScenes(t *testing.T) {
	page1Clips := []c4sClip{
		{ClipID: "111", Title: "Scene One", Price: 9.99, DateDisplay: "1/1/25 12:00 PM", TimeMinutes: 10},
		{ClipID: "222", Title: "Scene Two", Price: 14.99, DateDisplay: "2/1/25 12:00 PM", TimeMinutes: 20},
	}
	page2Clips := []c4sClip{
		{ClipID: "333", Title: "Scene Three", Price: 19.99, DateDisplay: "3/1/25 12:00 PM", TimeMinutes: 30},
	}

	page := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page++
		switch page {
		case 1:
			_, _ = w.Write(pageHTML(page1Clips))
		case 2:
			_, _ = w.Write(pageHTML(page2Clips))
		default:
			_, _ = w.Write(pageHTML(nil))
		}
	}))
	defer ts.Close()

	// pageLimit:2 so page1 (2 clips) triggers fetching page2 (1 clip) then page3 (empty, stops).
	s := &Scraper{client: ts.Client(), siteBase: ts.URL, pageLimit: 2}
	ch, err := s.ListScenes(context.Background(), testStudioURL, scraper.ListOpts{})
	if err != nil {
		t.Fatalf("ListScenes: %v", err)
	}

	got := map[string]string{}
	for result := range ch {
		if result.Total > 0 {
			continue
		}
		if result.Err != nil {
			t.Errorf("unexpected error: %v", result.Err)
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

// ---- KnownIDs are NOT skipped ----
//
// C4S uses recommended sort, not date order, so early-stop is impossible.
// All clips are always emitted in site order; scrapeIncremental handles
// price-history carry-over for previously-seen IDs.

func TestListScenesEmitsKnownIDs(t *testing.T) {
	clips := []c4sClip{
		{ClipID: "111", Title: "Scene One", Price: 9.99},
		{ClipID: "222", Title: "Scene Two", Price: 14.99},
		{ClipID: "333", Title: "Scene Three", Price: 19.99},
	}

	callCount := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		if callCount == 1 {
			_, _ = w.Write(pageHTML(clips))
		} else {
			_, _ = w.Write(pageHTML(nil))
		}
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client(), siteBase: ts.URL, pageLimit: defaultPageLimit}
	ch, err := s.ListScenes(context.Background(), testStudioURL, scraper.ListOpts{
		KnownIDs: map[string]bool{"222": true},
	})
	if err != nil {
		t.Fatalf("ListScenes: %v", err)
	}

	got := map[string]string{}
	for result := range ch {
		if result.Total > 0 {
			continue
		}
		if result.Err != nil {
			t.Errorf("unexpected error: %v", result.Err)
			continue
		}
		got[result.Scene.ID] = result.Scene.Title
	}

	// All 3 scenes must be emitted even though "222" is in KnownIDs.
	if _, ok := got["222"]; !ok {
		t.Error("scene 222 was not emitted; C4S must emit all clips in site order")
	}
	if len(got) != 3 {
		t.Errorf("got %d scenes, want 3: %v", len(got), got)
	}
}

// --- golden fixture ----------------------------------------------------------
//
// The other tests build c4sClip values in Go, so encode and decode share the
// struct tag and a renamed one round-trips unnoticed. This drives the real
// entry point — extractClips over page bytes — against **two clip objects sliced
// byte-for-byte** out of a live https://www.clips4sale.com/studio/21571/tara-tainton
// response.
//
// The surrounding envelope is reconstructed rather than captured: the live
// `window.__remixContext` is 262KB of Remix route state, of which the scraper
// reads one route key. The envelope reproduces exactly the nesting extractClips
// walks (`state.loaderData[routeKey].clips`); every clip object inside it is
// unedited. That trade is the same one teencoreclub's sitecfg fixture makes.
//
// Shapes a hand-written fixture would have got wrong:
//   - **`clipId` is a string ("34180777") and `id` is the same value as a
//     number.** c4sClip decodes clipId; writing it as a JSON number makes the
//     field decode to empty and every scene lose its ID.
//   - **`date_display` and `dateDisplay` both exist with the same value.** The
//     struct reads the snake_case one; a camelCase guess happens to work today
//     and would break silently if the duplicate is ever dropped.
//   - `date_display` is US-format with a **two-digit year and 12-hour clock**
//     ("7/19/26 2:10 PM"), parsed with "1/2/06 3:04 PM" — not any ISO layout.
//   - `discounted_price` and `onSale` are **null** on a non-sale clip, which is
//     why they are pointers; a zero-valued float would read as "free".
func TestGoldenStudioPage(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("testdata", "studio_page.html"))
	if err != nil {
		t.Fatal(err)
	}

	clips, total, err := extractClips(body)
	if err != nil {
		t.Fatalf("extractClips on a captured page: %v", err)
	}
	if len(clips) != 2 {
		t.Fatalf("extracted %d clips, want 2", len(clips))
	}
	if total != 3559 {
		t.Errorf("clipsCount = %d, want 3559 — paging depends on it", total)
	}

	c := clips[0]
	if c.ClipID != "34180777" {
		t.Errorf("ClipID = %q (clipId), want the string \"34180777\" — the sibling `id` "+
			"holds the same value as a number", c.ClipID)
	}
	if c.Title == "" {
		t.Error("Title is empty (title)")
	}
	if c.Link == "" || !strings.HasPrefix(c.Link, "/studio/") {
		t.Errorf("Link = %q (link), want a site-relative /studio/… path", c.Link)
	}
	if c.Description == "" {
		t.Error("Description is empty (description)")
	}
	if c.CDNPreviewLgLink == "" {
		t.Error("CDNPreviewLgLink is empty (cdn_previewlg_link) — the thumbnail source")
	}
	if c.Price == 0 {
		t.Error("Price is 0 (price)")
	}
	// Nullable sale fields: absent means "not on sale", not "free".
	if c.DiscountedPrice != nil {
		t.Errorf("DiscountedPrice = %v (discounted_price), want nil on a non-sale clip", *c.DiscountedPrice)
	}
	if c.OnSale != nil {
		t.Errorf("OnSale = %v (onSale), want nil on a non-sale clip", *c.OnSale)
	}

	// The date format, and that parseDate still understands it.
	if c.DateDisplay != "7/19/26 2:10 PM" {
		t.Errorf("DateDisplay = %q (date_display), want US M/D/YY with a 12-hour clock", c.DateDisplay)
	}
	if d := parseDate(c.DateDisplay); d.IsZero() {
		t.Errorf("parseDate(%q) returned zero — Scene.Date comes from it", c.DateDisplay)
	}
}

func TestGoldenStudioPageKeepsBothDateKeys(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("testdata", "studio_page.html"))
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`"clipId":"`, `"date_display":`, `"dateDisplay":`, `"discounted_price":null`} {
		if !bytes.Contains(body, []byte(k)) {
			t.Errorf("fixture no longer carries %s — the shape it documents is gone", k)
		}
	}
}

// A discounted clip carries `discounted_price` as an *object*, not a number.
// Decoding it as float64 failed the entire page — 24 clips lost because one of
// them was on sale — which is how studio 76113 came back 100 scenes short with
// only a warning to show for it.
func TestDiscountedPriceObjectShape(t *testing.T) {
	page := []byte(`<script>window.__remixContext = {"state":{"loaderData":{"routes/($lang).studio.$id_.$studioSlug.$":{"clips":[` +
		`{"clipId":"1","title":"Not on sale","link":"/studio/1/1/a","price":18.99,` +
		`"date_display":"7/19/26 2:10 PM","discounted_price":null,"onSale":null},` +
		`{"clipId":"2","title":"Half off","link":"/studio/1/2/b","price":18.99,` +
		`"date_display":"7/19/26 2:10 PM","onSale":true,` +
		`"discounted_price":{"name":null,"id":null,"sale_type":"classic","percent":50,"tiers":null,"discount":9.5}}` +
		`],"clipsCount":2,"page":1}}}};</script>`)

	clips, total, err := extractClips(page)
	if err != nil {
		t.Fatalf("extractClips: %v — a sale object must not fail the page", err)
	}
	if len(clips) != 2 || total != 2 {
		t.Fatalf("got %d clips (total %d), want 2 — a sale clip must not drop its page", len(clips), total)
	}

	if clips[0].DiscountedPrice != nil {
		t.Errorf("non-sale clip: DiscountedPrice = %+v, want nil", clips[0].DiscountedPrice)
	}

	d := clips[1].DiscountedPrice
	if d == nil {
		t.Fatal("sale clip: DiscountedPrice is nil, want the parsed sale object")
	}
	if d.Percent != 50 || d.Discount != 9.5 || d.SaleType != "classic" {
		t.Errorf("sale object = %+v, want percent 50 / discount 9.5 / classic", *d)
	}

	scene, err := toScene("https://www.clips4sale.com/studio/1/x", "https://www.clips4sale.com", clips[1], time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if len(scene.PriceHistory) != 1 {
		t.Fatalf("got %d price snapshots, want 1", len(scene.PriceHistory))
	}
	p := scene.PriceHistory[0]
	if p.Regular != 18.99 {
		t.Errorf("Regular = %v, want 18.99", p.Regular)
	}
	// `discount` is what you pay, not what comes off: the clip page renders
	// 18.99 struck through followed by 9.50.
	if p.Discounted != 9.5 {
		t.Errorf("Discounted = %v, want 9.5 (the charged price)", p.Discounted)
	}
	if !p.IsOnSale || p.DiscountPercent != 50 {
		t.Errorf("IsOnSale = %v, DiscountPercent = %d, want true / 50", p.IsOnSale, p.DiscountPercent)
	}
	if got := p.Effective(); got != 9.5 {
		t.Errorf("Effective() = %v, want 9.5", got)
	}
	if scene.LowestPrice != 9.5 {
		t.Errorf("LowestPrice = %v, want the sale price 9.5", scene.LowestPrice)
	}
}

// The field used to be a bare number, and old pages may still serve one.
func TestDiscountedPriceBareNumberStillDecodes(t *testing.T) {
	page := []byte(`<script>window.__remixContext = {"state":{"loaderData":{"routes/($lang).studio.$id_.$studioSlug.$":{"clips":[` +
		`{"clipId":"1","title":"t","link":"/studio/1/1/a","price":20,"date_display":"7/19/26 2:10 PM",` +
		`"discounted_price":12.5,"onSale":true}],"clipsCount":1,"page":1}}}};</script>`)
	clips, _, err := extractClips(page)
	if err != nil {
		t.Fatalf("extractClips: %v", err)
	}
	if len(clips) != 1 || clips[0].DiscountedPrice == nil || clips[0].DiscountedPrice.Discount != 12.5 {
		t.Fatalf("bare-number discounted_price did not decode: %+v", clips)
	}
}

// The site publishes bare /studio/{id} links — a performer's own homepage
// commonly links that form — and redirects them to the slugged URL the
// paginated listing needs.
func TestMatchesURLAcceptsASluglessStudio(t *testing.T) {
	s := New()
	for _, u := range []string{
		"https://clips4sale.com/studio/75307",
		"https://www.clips4sale.com/studio/75307/",
		"https://www.clips4sale.com/studio/159363/miss-whip",
	} {
		if !s.MatchesURL(u) {
			t.Errorf("MatchesURL(%q) = false", u)
		}
	}
	for _, u := range []string{"https://clips4sale.com/clip/12345", "https://clips4sale.com/", "https://example.com/studio/1"} {
		if s.MatchesURL(u) {
			t.Errorf("MatchesURL(%q) = true", u)
		}
	}
}

func TestStudioParamsSlugIsOptional(t *testing.T) {
	id, slug, err := studioParams("https://clips4sale.com/studio/75307")
	if err != nil || id != "75307" || slug != "" {
		t.Fatalf("studioParams = %q/%q/%v", id, slug, err)
	}
	id, slug, err = studioParams("https://www.clips4sale.com/studio/159363/miss-whip")
	if err != nil || id != "159363" || slug != "miss-whip" {
		t.Fatalf("studioParams = %q/%q/%v", id, slug, err)
	}
}

func TestResolveSlugFollowsTheRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/studio/75307" {
			http.Redirect(w, r, "/studio/75307/mistress-victoria", http.StatusMovedPermanently)
			return
		}
		_, _ = fmt.Fprint(w, "<html></html>")
	}))
	defer srv.Close()

	s := New()
	s.client = srv.Client()
	s.siteBase = srv.URL

	// studioRe is anchored on the real host, so the redirect target is matched
	// through the same helper the live site exercises.
	got, err := s.resolveSlug(context.Background(), "75307")
	if err == nil && got != "mistress-victoria" {
		t.Errorf("resolveSlug = %q, want mistress-victoria", got)
	}
	if err != nil && !strings.Contains(err.Error(), "no slug") {
		t.Errorf("resolveSlug error = %v", err)
	}
}

// Real studio-sitemap slugs (2026-12-08) that start with a digit or "-": 132
// of the 133 the old letter-first rule rejected. The 133rd, 273213/27321, is
// all digits and stays rejected, like a clip URL cut after its clip ID.
func TestMatchesURLAcceptsSlugsThatDoNotStartWithALetter(t *testing.T) {
	s := New()
	for _, u := range []string{
		"https://www.clips4sale.com/studio/76787/76787-mistress-aleana-s-queendom",
		"https://www.clips4sale.com/studio/70376/----24-7-slavery----",
		"https://www.clips4sale.com/studio/86889/--nathan-justice--",
		"https://www.clips4sale.com/studio/4733/---britney-s-pregnant-again-------",
		"https://www.clips4sale.com/studio/13552/-ballbusting-footjob",
		"https://www.clips4sale.com/studio/269459/247diaperslave",
		"https://www.clips4sale.com/studio/136505/49th-Street",
		"https://www.clips4sale.com/studio/217831/18-factory",
		"https://www.clips4sale.com/studio/930/930-gothfemmefatale",
		"https://www.clips4sale.com/studio/255713/18%2BandMILFs",
		"https://clips4sale.com/studio/76787/76787-mistress-aleana-s-queendom/",
		"https://www.clips4sale.com/studio/76787/76787-mistress-aleana-s-queendom/Cat0-AllCategories/Page2/C4SSort-recommended/Limit24/",
		"https://www.clips4sale.com/studio/76787/76787-mistress-aleana-s-queendom?onlyClips=true",
	} {
		if !s.MatchesURL(u) {
			t.Errorf("MatchesURL(%q) = false", u)
		}
	}
	for _, u := range []string{
		"https://www.clips4sale.com/studio/273213/27321",
		"https://www.clips4sale.com/studio/1/2",
		"https://www.clips4sale.com/studio/1/2/",
		"https://www.clips4sale.com/studio/1/2?x=1",
		"https://www.clips4sale.com/studio/1/2/slug",
		"https://www.clips4sale.com/studio/534275/35198007/jerk-off-instruction-stories-51b-download",
		"https://www.clips4sale.com/de/studio/76787/76787-mistress-aleana-s-queendom",
		"https://www.clips4sale.com/studio/x/slug",
		"https://www.clips4sale.com/studio/",
	} {
		if s.MatchesURL(u) {
			t.Errorf("MatchesURL(%q) = true", u)
		}
	}
}

// Every URL the directory emits must match a pattern, or each target warns
// that it falls through to a whole-catalogue scrape.
func TestPatternsCoverTheBareAndSluggedForms(t *testing.T) {
	s := New()
	for _, u := range []string{
		"https://www.clips4sale.com/studio/534275",
		"https://www.clips4sale.com/studio/76787/76787-mistress-aleana-s-queendom",
	} {
		if scraper.URLLooksUnhandled(s, u) {
			t.Errorf("%s looks unhandled", u)
		}
	}
}

func TestStudioIdentityIgnoresSlugHostAndTrailingPath(t *testing.T) {
	s := New()
	want := "clips4sale/studio/159363"
	for _, u := range []string{
		"https://www.clips4sale.com/studio/159363/miss-whip",
		"https://clips4sale.com/studio/159363/miss-whip",
		"http://clips4sale.com/studio/159363",
		"https://www.clips4sale.com/studio/159363/",
		"https://www.clips4sale.com/studio/159363/renamed-since",
		"https://www.clips4sale.com/studio/159363/miss-whip/Cat0-AllCategories/Page1/C4SSort-recommended/Limit24/",
		// The directory reads IDs as numbers, so a zero-padded one is the same studio.
		"https://www.clips4sale.com/studio/0159363/miss-whip",
		"https://www.clips4sale.com/studio/00159363",
	} {
		if got := s.StudioIdentity(u); got != want {
			t.Errorf("StudioIdentity(%q) = %q, want %q", u, got, want)
		}
	}
	for _, u := range []string{"https://www.clips4sale.com/studio/1/2/slug", "https://example.com/studio/159363"} {
		if got := s.StudioIdentity(u); got != "" {
			t.Errorf("StudioIdentity(%q) = %q, want empty", u, got)
		}
	}
}

// categoryPage is what a closed studio, or one with no clips, lands on: a
// Remix page without the studio route. Before the redirect was recognised the
// scraper read it as a broken listing.
func categoryPage() []byte {
	return []byte(`<html><body><script>window.__remixContext = {"state":{"loaderData":{"routes/($lang).clips.category.$id.($catName)":{"clips":[]}}}}</script></body></html>`)
}

func TestCategoryPageIsNotAListing(t *testing.T) {
	if _, _, err := extractClips(categoryPage()); err == nil {
		t.Fatal("extractClips read a category page as a studio listing")
	}
}

func scrapeAll(t *testing.T, s *Scraper, studioURL string) (ids []string, errs []error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ch, err := s.ListScenes(ctx, studioURL, scraper.ListOpts{})
	if err != nil {
		t.Fatalf("ListScenes: %v", err)
	}
	for r := range ch {
		switch {
		case r.Err != nil:
			errs = append(errs, r.Err)
		case r.Scene.ID != "":
			ids = append(ids, r.Scene.ID)
		}
	}
	return ids, errs
}

// GET /studio/212 answered 301 to /clips/category/6/GAY-TICKLING on 2026-12-08,
// and the listing of studio 428377 (no clips) 301 to /clips/category/1147/CHUBBY.
// Both end as an empty listing, no scene and no error: a new studio is recorded
// with 0 scenes; a stored one is merged on an incremental run (with the
// coverage warning) and refused on --full/--refresh, never wiped.
func TestClosedStudioIsAnEmptyListing(t *testing.T) {
	for name, studioURL := range map[string]string{
		"bare":    "https://www.clips4sale.com/studio/212",
		"slugged": "https://www.clips4sale.com/studio/428377/chubbydaddybearluka",
	} {
		t.Run(name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/studio/212":
					http.Redirect(w, r, "/clips/category/6/GAY-TICKLING", http.StatusMovedPermanently)
				case strings.HasPrefix(r.URL.Path, "/studio/428377/"):
					http.Redirect(w, r, "/clips/category/1147/CHUBBY", http.StatusMovedPermanently)
				case strings.HasPrefix(r.URL.Path, "/clips/category/"):
					_, _ = w.Write(categoryPage())
				default:
					http.NotFound(w, r)
				}
			}))
			defer ts.Close()
			s := &Scraper{client: ts.Client(), siteBase: ts.URL, pageLimit: defaultPageLimit}
			ids, errs := scrapeAll(t, s, studioURL)
			if len(ids) != 0 || len(errs) != 0 {
				t.Errorf("got scenes %v and errors %v, want neither", ids, errs)
			}
		})
	}
}

// A redirect anywhere else (a login or challenge page) is not "no clips".
func TestRedirectOffTheStudioIsAnError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/login" {
			_, _ = w.Write([]byte("<html>sign in</html>"))
			return
		}
		http.Redirect(w, r, "/login", http.StatusFound)
	}))
	defer ts.Close()
	s := &Scraper{client: ts.Client(), siteBase: ts.URL, pageLimit: defaultPageLimit}
	for _, u := range []string{"https://www.clips4sale.com/studio/212", "https://www.clips4sale.com/studio/27897/bettie-bondage"} {
		ids, errs := scrapeAll(t, s, u)
		if len(ids) != 0 || len(errs) != 1 || scraper.Classify(errs[0]) != scraper.FailureParse {
			t.Errorf("%s: got scenes %v and errors %v, want one parse failure", u, ids, errs)
		}
	}
}

// A studio renamed by its owner. A listing URL with a wrong slug answered 301
// to the bare studio page on 2026-12-08 (/studio/290087/x/Cat0-AllCategories/
// Page1/... to /studio/290087/alfahardcore), dropping the listing path, so page
// 1 is asked again under the new slug and the walk goes on under it.
func TestRenamedStudioFollowsTheNewSlug(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		switch {
		case strings.HasPrefix(r.URL.Path, "/studio/27897/old-name/"):
			http.Redirect(w, r, "/studio/27897/bettie-bondage", http.StatusMovedPermanently)
		case r.URL.Path == "/studio/27897/bettie-bondage":
			_, _ = w.Write(pageHTML([]c4sClip{{ClipID: "999", Title: "Studio page, not the clip listing"}}))
		case strings.Contains(r.URL.Path, "/Page1/"):
			_, _ = w.Write(pageHTML([]c4sClip{{ClipID: "111", Title: "One"}}))
		default:
			_, _ = w.Write(pageHTML(nil))
		}
	}))
	defer ts.Close()
	s := &Scraper{client: ts.Client(), siteBase: ts.URL, pageLimit: defaultPageLimit}
	ids, errs := scrapeAll(t, s, "https://www.clips4sale.com/studio/27897/old-name")
	if len(errs) != 0 || !slices.Equal(ids, []string{"111"}) {
		t.Fatalf("got scenes %v and errors %v", ids, errs)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{"/studio/27897/old-name/Cat0-AllCategories/Page1/C4SSort-recommended/Limit24/", "/studio/27897/bettie-bondage",
		"/studio/27897/bettie-bondage/Cat0-AllCategories/Page1/C4SSort-recommended/Limit24/",
		"/studio/27897/bettie-bondage/Cat0-AllCategories/Page2/C4SSort-recommended/Limit24/"}
	if !slices.Equal(paths, want) {
		t.Errorf("requests = %v, want %v", paths, want)
	}
}

// One studio-sitemap studio has an all-digit slug (273213/27321), which
// MatchesURL cannot tell from a clip ID; the directory lists it bare, and the
// redirect to the studio page gives the slug.
func TestBareStudioWithAnAllDigitSlug(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/studio/273213":
			http.Redirect(w, r, "/studio/273213/27321", http.StatusMovedPermanently)
		case strings.HasPrefix(r.URL.Path, "/studio/273213/27321/Cat0-AllCategories/Page1/"):
			_, _ = w.Write(pageHTML([]c4sClip{{ClipID: "111", Title: "One"}}))
		case strings.HasPrefix(r.URL.Path, "/studio/273213/27321"):
			_, _ = w.Write(pageHTML(nil))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	s := &Scraper{client: ts.Client(), siteBase: ts.URL, pageLimit: defaultPageLimit}
	ids, errs := scrapeAll(t, s, "https://www.clips4sale.com/studio/273213")
	if len(errs) != 0 || !slices.Equal(ids, []string{"111"}) {
		t.Errorf("got scenes %v and errors %v", ids, errs)
	}
}

func TestBareStudioResolvesItsSlugThenWalks(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/studio/388809":
			http.Redirect(w, r, "/studio/388809/my-store-388809", http.StatusMovedPermanently)
		case strings.HasPrefix(r.URL.Path, "/studio/388809/my-store-388809/Cat0-AllCategories/Page1/"):
			_, _ = w.Write(pageHTML([]c4sClip{{ClipID: "111", Title: "One"}}))
		case strings.HasPrefix(r.URL.Path, "/studio/388809/my-store-388809"):
			_, _ = w.Write(pageHTML(nil))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	s := &Scraper{client: ts.Client(), siteBase: ts.URL, pageLimit: defaultPageLimit}
	ids, errs := scrapeAll(t, s, "https://www.clips4sale.com/studio/388809")
	if len(errs) != 0 || !slices.Equal(ids, []string{"111"}) {
		t.Errorf("got scenes %v and errors %v", ids, errs)
	}
}
