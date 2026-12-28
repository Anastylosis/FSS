package powershotz

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

// starRows mirrors what gsd_p.php returns for the fixture clips.
var starRows = []star{
	{ModelName: "Chrystyne", VidID: "19779401"},
	{ModelName: "Emily", VidID: "19779401"},
	{ModelName: "Aubry & Tatum", VidID: "12166033"},
	{ModelName: "Aubry & Tatum", VidID: "17195888"},
	{ModelName: "Ally2", VidID: "17195888"},
}

type fakeSite struct {
	srv        *httptest.Server
	starCalls  atomic.Int32
	streamHits atomic.Int32
	// failStars makes the stars endpoint answer 404 for this path value.
	failStars string
	failAlso  string
	// emptyPhotos serves an empty model list.
	emptyPhotos bool
	mu          sync.Mutex
	times       []time.Time
}

func newFakeSite(t *testing.T) *fakeSite {
	t.Helper()
	clips, err := os.ReadFile("testdata/clips.ndjson")
	if err != nil {
		t.Fatal(err)
	}
	photos, err := os.ReadFile("testdata/photos.ndjson")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSite{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Referer") == "" || r.Method != http.MethodPost {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		f.mu.Lock()
		f.times = append(f.times, time.Now())
		f.mu.Unlock()
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch r.URL.Path {
		case "/php/stream/gvop.php":
			f.streamHits.Add(1)
			switch body["st"] {
			case "clip":
				_, _ = w.Write(clips)
			case "photos":
				if !f.emptyPhotos {
					_, _ = w.Write(photos)
				}
			}
		case "/php/gsd_p.php":
			f.starCalls.Add(1)
			if f.failStars != "" && body["p"] == f.failStars || f.failAlso != "" && body["p"] == f.failAlso {
				http.NotFound(w, r)
				return
			}
			var rows []star
			for _, s := range starRows {
				if s.VidID == body["p"] || s.ModelName == body["p"] {
					rows = append(rows, s)
				}
			}
			if rows == nil {
				rows = []star{}
			}
			_ = json.NewEncoder(w).Encode(rows)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeSite) scraper() *Scraper {
	s := New()
	s.client = f.srv.Client()
	s.siteBase = f.srv.URL
	s.dataBase = f.srv.URL
	return s
}

func collect(t *testing.T, s *Scraper, studioURL string, opts scraper.ListOpts) ([]models.Scene, []error, bool) {
	t.Helper()
	ch, err := s.ListScenes(context.Background(), studioURL, opts)
	if err != nil {
		t.Fatal(err)
	}
	var scenes []models.Scene
	var errs []error
	stopped := false
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes = append(scenes, r.Scene)
		case scraper.KindError:
			errs = append(errs, r.Err)
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	return scenes, errs, stopped
}

func byID(scenes []models.Scene) map[string]models.Scene {
	m := map[string]models.Scene{}
	for _, s := range scenes {
		m[s.ID] = s
	}
	return m
}

func TestMatchesURL(t *testing.T) {
	s := New()
	for _, u := range []string{
		"https://powershotz.com/",
		"https://powershotz.com",
		"https://www.powershotz.com/videos",
		"https://powershotz.com/Abbey",
		"https://powershotz.com/Aubry%20&%20Tatum",
	} {
		if !s.MatchesURL(u) {
			t.Errorf("MatchesURL(%q) = false", u)
		}
	}
	for _, u := range []string{
		"https://powershopz.com/Powershotz/x",
		"https://example.com/powershotz.com",
		"https://powershotz.com/a/b",
	} {
		if s.MatchesURL(u) {
			t.Errorf("MatchesURL(%q) = true", u)
		}
	}
}

func TestCatalogue(t *testing.T) {
	f := newFakeSite(t)
	s := f.scraper()
	studioURL := "https://powershotz.com/"
	scenes, errs, stopped := collect(t, s, studioURL, scraper.ListOpts{})
	if len(errs) > 0 {
		t.Fatalf("errors: %v", errs)
	}
	if stopped {
		t.Error("unexpected StoppedEarly without KnownIDs")
	}
	if len(scenes) != 5 {
		t.Fatalf("got %d scenes, want 5", len(scenes))
	}
	m := byID(scenes)

	sc := m["2646655"]
	if sc.Title != "18 in Stock" || sc.StudioURL != studioURL || sc.SiteID != siteID {
		t.Errorf("identity: %+v", sc)
	}
	if sc.URL != f.srv.URL+"/2646655" {
		t.Errorf("URL = %q", sc.URL)
	}
	if sc.Duration != 11*60 || sc.Format != "wmv" || sc.Studio != "Powershotz" {
		t.Errorf("duration/format/studio: %d %q %q", sc.Duration, sc.Format, sc.Studio)
	}
	if sc.Thumbnail != f.srv.URL+"/c4sImages/laynestockm.jpg" {
		t.Errorf("Thumbnail = %q", sc.Thumbnail)
	}
	if sc.LowestPrice != 11.99 {
		t.Errorf("LowestPrice = %v", sc.LowestPrice)
	}
	if slices.Contains(sc.Tags, "18 in Stock") || !slices.Contains(sc.Tags, "BONDAGE") {
		t.Errorf("Tags = %v", sc.Tags)
	}
	if len(sc.Performers) != 0 {
		t.Errorf("Performers = %v, want none", sc.Performers)
	}

	if got := m["19779401"].Performers; !slices.Equal(got, []string{"Chrystyne", "Emily"}) {
		t.Errorf("19779401 performers = %v", got)
	}
	if got := m["17195888"].Performers; !slices.Equal(got, []string{"Ally", "Aubry", "Tatum"}) {
		t.Errorf("17195888 performers = %v", got)
	}
	if d := m["22952847"].Description; !slices.Contains([]rune(d), '’') {
		t.Errorf("mojibake not repaired: %q", d)
	}
}

func TestCatalogueUsesModelLookupsForLargeBatches(t *testing.T) {
	f := newFakeSite(t)
	s := f.scraper()
	// Five new clips, four models: per-model lookups are cheaper.
	_, errs, _ := collect(t, s, "https://powershotz.com/", scraper.ListOpts{})
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	if got := f.starCalls.Load(); got != 4 {
		t.Errorf("star lookups = %d, want 4 (one per model)", got)
	}
}

func TestKnownIDsSkipsStoredClips(t *testing.T) {
	f := newFakeSite(t)
	s := f.scraper()
	known := map[string]bool{"2646655": true, "12166033": true, "17195888": true, "22952847": true}
	scenes, errs, stopped := collect(t, s, "https://powershotz.com/", scraper.ListOpts{KnownIDs: known})
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	if len(scenes) != 1 || scenes[0].ID != "19779401" {
		t.Fatalf("scenes = %v", scenes)
	}
	if !stopped {
		t.Error("want StoppedEarly when stored clips were skipped")
	}
	if got := f.starCalls.Load(); got != 1 {
		t.Errorf("star lookups = %d, want 1 (per clip)", got)
	}

	// Nothing new: no performer lookups at all.
	f.starCalls.Store(0)
	known["19779401"] = true
	scenes, _, _ = collect(t, s, "https://powershotz.com/", scraper.ListOpts{KnownIDs: known})
	if len(scenes) != 0 || f.starCalls.Load() != 0 {
		t.Errorf("scenes=%d lookups=%d, want 0/0", len(scenes), f.starCalls.Load())
	}
}

func TestKnownScenesAreKeyedOnTheSiteID(t *testing.T) {
	f := newFakeSite(t)
	s := f.scraper()
	known := map[scraper.SceneKey]bool{{SiteID: siteID, ID: "2646655"}: true}
	scenes, _, stopped := collect(t, s, "https://powershotz.com/", scraper.ListOpts{KnownScenes: known})
	if !stopped || len(scenes) != 4 {
		t.Fatalf("stopped=%v scenes=%d, want a stop and 4 scenes", stopped, len(scenes))
	}
}

// A clip whose performer lookup failed is one scene marked as missing its
// detail, carrying the error; not an error plus an unmarked scene.
func TestFailedPerformerLookupMarksTheScene(t *testing.T) {
	f := newFakeSite(t)
	f.failStars = "19779401"
	s := f.scraper()
	// Three new clips against four models: the per-clip lookup is used.
	known := map[string]bool{"2646655": true, "12166033": true}
	ch, err := s.ListScenes(context.Background(), "https://powershotz.com/", scraper.ListOpts{KnownIDs: known})
	if err != nil {
		t.Fatal(err)
	}
	marked, plain, errsOnly := map[string]bool{}, 0, 0
	for r := range ch {
		switch {
		case r.Kind == scraper.KindScene && r.Scene.DetailMissing:
			if r.Err == nil {
				t.Error("marked scene carries no error")
			}
			marked[r.Scene.ID] = true
		case r.Kind == scraper.KindScene:
			plain++
		case r.Kind == scraper.KindError:
			errsOnly++
		}
	}
	if len(marked) != 1 || !marked["19779401"] || plain != 2 || errsOnly != 0 {
		t.Errorf("marked=%v plain=%d errors=%d, want only 19779401 marked", marked, plain, errsOnly)
	}
}

// A failed per-model lookup falls back to per-clip lookups, so the clips
// whose own lookup works are complete and unmarked.
func TestFailedModelLookupFallsBackToPerClip(t *testing.T) {
	f := newFakeSite(t)
	f.failStars = "Emily"
	f.failAlso = "19779401"
	s := f.scraper()
	ch, err := s.ListScenes(context.Background(), "https://powershotz.com/", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	marked, plain, errsOnly := map[string]bool{}, 0, 0
	for r := range ch {
		switch {
		case r.Kind == scraper.KindScene && r.Scene.DetailMissing:
			marked[r.Scene.ID] = true
		case r.Kind == scraper.KindScene:
			plain++
		case r.Kind == scraper.KindError:
			errsOnly++
		}
	}
	if len(marked) != 1 || !marked["19779401"] || plain != 4 || errsOnly != 0 {
		t.Errorf("marked=%v plain=%d errors=%d, want only 19779401 marked", marked, plain, errsOnly)
	}
}

func TestEmptyModelListIsNotAFailure(t *testing.T) {
	f := newFakeSite(t)
	f.emptyPhotos = true
	s := f.scraper()
	ch, _ := s.ListScenes(context.Background(), "https://powershotz.com/", scraper.ListOpts{})
	scenes, bad := 0, 0
	for r := range ch {
		switch {
		case r.Kind == scraper.KindScene && r.Scene.DetailMissing:
			bad++
		case r.Kind == scraper.KindScene:
			scenes++
		case r.Kind == scraper.KindError:
			bad++
		}
	}
	if scenes != 5 || bad != 0 {
		t.Errorf("scenes=%d bad=%d, want 5 and 0", scenes, bad)
	}
}

func TestRoundTripKnownScenesOnly(t *testing.T) {
	for _, u := range []string{"https://powershotz.com/", "https://powershotz.com/Aubry%20&%20Tatum"} {
		t.Run(u, func(t *testing.T) {
			f := newFakeSite(t)
			s := f.scraper()
			first, errs, _ := collect(t, s, u, scraper.ListOpts{})
			if len(errs) > 0 || len(first) == 0 {
				t.Fatalf("first run: %d scenes, errors %v", len(first), errs)
			}
			known := map[scraper.SceneKey]bool{}
			for _, sc := range first {
				known[scraper.SceneKey{SiteID: sc.SiteID, ID: sc.ID}] = true
			}
			f.starCalls.Store(0)
			f.streamHits.Store(0)
			scenes, errs, stopped := collect(t, s, u, scraper.ListOpts{KnownScenes: known})
			wantStars := int32(0)
			if len(scenes) != 0 || len(errs) != 0 || !stopped || f.starCalls.Load() != wantStars+modelPageStarCalls(u) {
				t.Errorf("second run: %d scenes, %d errors, stopped=%v, star lookups=%d", len(scenes), len(errs), stopped, f.starCalls.Load())
			}
		})
	}
}

// modelPageStarCalls is the one lookup a model page needs to learn which clips
// are the model's.
func modelPageStarCalls(u string) int32 {
	if u == "https://powershotz.com/" {
		return 0
	}
	return 1
}

func TestModelPage(t *testing.T) {
	f := newFakeSite(t)
	s := f.scraper()
	studioURL := "https://powershotz.com/Aubry%20&%20Tatum"
	scenes, errs, _ := collect(t, s, studioURL, scraper.ListOpts{})
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	m := byID(scenes)
	if len(m) != 2 || m["12166033"].ID == "" || m["17195888"].ID == "" {
		t.Fatalf("scenes = %v", scenes)
	}
	if m["12166033"].StudioURL != studioURL {
		t.Errorf("StudioURL = %q", m["12166033"].StudioURL)
	}
	if got := m["17195888"].Performers; !slices.Equal(got, []string{"Ally", "Aubry", "Tatum"}) {
		t.Errorf("performers = %v", got)
	}
}

func TestUnknownModelAndClipURL(t *testing.T) {
	f := newFakeSite(t)
	s := f.scraper()
	for _, u := range []string{"https://powershotz.com/Nobody", "https://powershotz.com/2646655", "https://powershotz.com/pzv046"} {
		scenes, errs, _ := collect(t, s, u, scraper.ListOpts{})
		if len(scenes) != 0 || len(errs) != 1 {
			t.Errorf("%s: scenes=%d errs=%v", u, len(scenes), errs)
		}
	}
}

func TestNormalizePerformers(t *testing.T) {
	got := normalizePerformers([]string{"Ally2", "Ally", "Sindee & Suzi", "Nikki T", "Alex Del Monaco"})
	want := []string{"Ally", "Sindee", "Suzi", "Nikki T", "Alex Del Monaco"}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// Every request of a run takes one pacer slot and the first goes out at once,
// whether the stars come per model (large batch) or the run is a model page.
func TestEveryRequestTakesOnePacerSlot(t *testing.T) {
	const delay = 40 * time.Millisecond
	for name, url := range map[string]string{
		"catalogue": "https://powershotz.com/",
		"model":     "https://powershotz.com/Aubry%20&%20Tatum",
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeSite(t)
			ctx := scraper.WithPacer(context.Background(), scraper.NewPacer(delay))
			start := time.Now()
			ch, _ := f.scraper().ListScenes(ctx, url, scraper.ListOpts{Delay: delay, Workers: 1})
			for range ch {
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if len(f.times) < 3 {
				t.Fatalf("%d requests", len(f.times))
			}
			if d := f.times[0].Sub(start); d >= delay {
				t.Errorf("first request waited %v", d)
			}
			for i := 1; i < len(f.times); i++ {
				if at := f.times[i].Sub(start); at < time.Duration(i)*delay-delay/10 {
					t.Errorf("request %d came %v after the start, want at least %v", i+1, at, time.Duration(i)*delay)
				}
			}
		})
	}
}

// A full run looks up hundreds of models, so the first clips must not wait for
// them: they are sent before the first per-model lookup is answered.
func TestLargeCatalogueSendsTheFirstBatchBeforeTheModels(t *testing.T) {
	const clips = clipBatch + 5
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		enc := json.NewEncoder(w)
		switch {
		case body["st"] == "clip":
			for i := range clips {
				_ = enc.Encode(map[string]string{"id": strconv.Itoa(100 + i), "title": "Clip " + strconv.Itoa(i)})
			}
		case body["st"] == "photos":
			_ = enc.Encode(map[string]string{"id": "1", "title": "Ally"})
		case body["p"] == "Ally":
			select {
			case <-release:
			case <-r.Context().Done():
			}
			rows := []star{}
			for i := range clips {
				rows = append(rows, star{ModelName: "Ally", VidID: strconv.Itoa(100 + i)})
			}
			_ = enc.Encode(rows)
		default:
			_ = enc.Encode([]star{{ModelName: "Ally", VidID: body["p"]}})
		}
	}))
	defer srv.Close()
	s := New()
	s.client, s.siteBase, s.dataBase = srv.Client(), srv.URL, srv.URL

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ch, err := s.ListScenes(ctx, "https://powershotz.com/", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for r := range ch {
		if r.Kind == scraper.KindError {
			t.Fatal(r.Err)
		}
		if r.Kind != scraper.KindScene {
			continue
		}
		seen[r.Scene.ID] = true
		if !slices.Equal(r.Scene.Performers, []string{"Ally"}) {
			t.Errorf("%s: performers = %v", r.Scene.ID, r.Scene.Performers)
		}
		if len(seen) == clipBatch {
			close(release)
		}
	}
	if len(seen) != clips {
		t.Errorf("got %d clips, want %d", len(seen), clips)
	}
}
