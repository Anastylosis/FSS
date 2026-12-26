package pinko

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

func tgScraper() *Scraper {
	return New(SiteConfig{SiteID: "pinkotgirls", Domain: "pinkotgirls.com", Base: "https://www.pinkotgirls.com", StudioName: "Pinko TGirls"})
}

func pcScraper() *Scraper {
	return New(SiteConfig{SiteID: "pinkoclub", Domain: "pinkoclub.com", Base: "https://www.pinkoclub.com", StudioName: "Pinko Club"})
}

// Real markup captured from https://www.pinkotgirls.com/new-video.php?page=1
const tgListingFixture = `
<article class="card">
  <a href="/videotrans/7919-lu-vienne-prima-col-dildo-e-poi-si-fa-sfondare-da-pedro.php">
    <div class="card__media">
      <span class="card__tag">HD</span>
      <img src="https://img.pinkocdn.com/image/JAZZ056/16_9.jpg" alt="Lu Vienne" loading="lazy" decoding="async">
    </div>
    <h3 class="card__title">Lu Vienne &amp; Pedro</h3>
    <p class="card__meta"><b>HD</b> &middot; 37 min</p>
  </a>
</article>
<article class="card">
  <a href="/videotrans/7906-paulo-e-juliana-passeggiata-e-inculata.php">
    <div class="card__media"><img src="https://img.pinkocdn.com/image/MHM008/16_9.jpg" alt="x"></div>
    <h3 class="card__title">Paulo e Juliana</h3>
  </a>
</article>
`

// Real markup captured from https://www.pinkoclub.com/new-video.php?page=1 (modern template).
// One card uses the /video-porno-italiani/ line, one uses /frameleaks/ — both
// must resolve to the same generic ID extraction.
const pcListingFixture = `
<div class="results-grid" id="results">
                <article class="card">
  <a href="/video-porno-italiani/7836-the-last-dance--inculata-nella-realta-virtuale.php">
    <div class="card__media">
              <span class="card__tag card__tag--icon"><img src="https://www.pinkoclub.com/image/icon-opera-left.png" alt="Opera" loading="lazy"></span>
            <img src="https://img.pinkocdn.com/image/SC570/903-16_9.jpg" alt="The Last Dance – Ass Fucked in Virtual Reality" loading="lazy">
      <span class="card__play" aria-hidden="true">
        <svg viewBox="0 0 24 24" fill="currentColor"><path d="M8 5v14l11-7L8 5Z"/></svg>
      </span>
    </div>
    <h3 class="card__title">The Last Dance – Ass Fucked in Virtual Reality</h3>
    <p class="card__meta"><b>HD</b> &middot; 42 min</p>
  </a>
</article>
<article class="card">
  <a href="/frameleaks/7819-che-inculata-per-silvia-soprano.php">
    <div class="card__media">
              <span class="card__tag card__tag--icon"><img src="https://www.pinkoclub.com/image/fl-icon.png" alt="Frameleaks" loading="lazy"></span>
            <img src="https://img.pinkocdn.com/image/SC577S/16_9.jpg" alt="What an Ass-Fucking for Silvia Soprano" loading="lazy">
      <span class="card__play" aria-hidden="true">
        <svg viewBox="0 0 24 24" fill="currentColor"><path d="M8 5v14l11-7L8 5Z"/></svg>
      </span>
    </div>
    <h3 class="card__title">What an Ass-Fucking for Silvia Soprano</h3>
    <p class="card__meta"><b>HD</b> &middot; 35 min</p>
  </a>
</article>
</div>
`

// Real markup captured from a /videotrans/ detail page.
const tgDetailFixture = `
<h1 class="video-title">Lu Vienne prima col dildo</h1>
<div class="video-meta">
  <span><svg viewBox="0 0 24 24"></svg> 1.877 visualizzazioni</span>
  <span><svg viewBox="0 0 24 24"></svg> 26/11/2026</span>
  <span><svg viewBox="0 0 24 24"></svg> 37 min</span>
</div>
<p class="video-desc" id="video-desc">
    La bellissima Lu Vienne ha un appuntamento.
    Alla fine ingoia.
</p>
<div class="performers" aria-label="Performer">
  <a class="performer-chip" href="/trans-star/lu-vienne.php" title="Vai al profilo">
    <img src="/pinkotgirls/image/avatar.svg" alt="" width="40">
    <span>Lu Vienne</span>
  </a>
  <a class="performer-chip" href="/trans-star/pedro.php" title="Vai al profilo">
    <img src="/pinkotgirls/image/avatar.svg" alt="" width="40">
    <span>Pedro</span>
  </a>
</div>
`

const pcDetailFixture = `
<meta property="og:title" content="The Last Dance – Ass Fucked in Virtual Reality | Pinko Club">
<meta property="og:description" content="Watch &quot;The Last Dance – Ass Fucked in Virtual Reality&quot; streaming on Pinko Club: 4K player, details, performers and related content.">
<meta property="og:image" content="https://img.pinkocdn.com/image/SC570/903-16_9.jpg">
<h1 class="video-title">The Last Dance – Ass Fucked in Virtual Reality</h1>
<div class="video-meta">
  <span>6.434 views</span>
  <span>09/07/2026</span>
  <span>42 min</span>
  <span>20 likes</span>
</div>
<p class="video-desc" id="video-desc">
  <span class="video-desc__clip">Deep in a secret underground military bunker…</span>
  <span class="video-desc__full">Deep in a secret underground military bunker, Christian Clay wakes up on a medical table for one final extreme experiment.</span>
</p>
<aside>
  <div class="side-card side-card--performer">
    <h3>Performers</h3>
    <div class="performer">
      <img src="/image/star/thumb/729.jpg" alt="Giulia Diamond" loading="lazy">
      <div>
        <strong>Giulia Diamond</strong>
        <a href="/pornostar/giulia-diamond.php">View profile &rarr;</a>
      </div>
    </div>
    <div class="performer">
      <img src="/pinkoclub/image/avatar.svg" alt="Christian Clay" loading="lazy">
      <div>
        <strong>Christian Clay</strong>
        <a href="/pornostar/christian-clay.php">View profile &rarr;</a>
      </div>
    </div>
  </div>
</aside>
`

func TestListURL(t *testing.T) {
	s := tgScraper()
	if got, want := s.listURL(1), "https://www.pinkotgirls.com/new-video.php?page=1"; got != want {
		t.Errorf("listURL(1) = %q, want %q", got, want)
	}
	if got, want := s.listURL(7), "https://www.pinkotgirls.com/new-video.php?page=7"; got != want {
		t.Errorf("listURL(7) = %q, want %q", got, want)
	}
	if got, want := pcScraper().listURL(2), "https://www.pinkoclub.com/new-video.php?page=2"; got != want {
		t.Errorf("pc listURL(2) = %q, want %q", got, want)
	}
}

func TestParseListingTGirls(t *testing.T) {
	cards := tgScraper().parseListing([]byte(tgListingFixture))
	if len(cards) != 2 {
		t.Fatalf("got %d cards, want 2: %+v", len(cards), cards)
	}
	c0 := cards[0]
	if c0.id != "7919" {
		t.Errorf("id = %q, want 7919", c0.id)
	}
	if c0.url != "https://www.pinkotgirls.com/videotrans/7919-lu-vienne-prima-col-dildo-e-poi-si-fa-sfondare-da-pedro.php" {
		t.Errorf("url = %q", c0.url)
	}
	if c0.title != "Lu Vienne & Pedro" {
		t.Errorf("title = %q", c0.title)
	}
	if c0.thumb != "https://img.pinkocdn.com/image/JAZZ056/16_9.jpg" {
		t.Errorf("thumb = %q", c0.thumb)
	}
	if cards[1].id != "7906" || cards[1].title != "Paulo e Juliana" {
		t.Errorf("card[1] = %+v", cards[1])
	}
}

func TestParseListingClub(t *testing.T) {
	cards := pcScraper().parseListing([]byte(pcListingFixture))
	if len(cards) != 2 {
		t.Fatalf("got %d cards, want 2: %+v", len(cards), cards)
	}
	// First card is on the /video-porno-italiani/ line.
	c0 := cards[0]
	if c0.id != "7836" {
		t.Errorf("id = %q, want 7836", c0.id)
	}
	if c0.url != "https://www.pinkoclub.com/video-porno-italiani/7836-the-last-dance--inculata-nella-realta-virtuale.php" {
		t.Errorf("url = %q", c0.url)
	}
	if c0.title != "The Last Dance – Ass Fucked in Virtual Reality" {
		t.Errorf("title = %q", c0.title)
	}
	if c0.thumb != "https://img.pinkocdn.com/image/SC570/903-16_9.jpg" {
		t.Errorf("thumb = %q", c0.thumb)
	}
	// Second card is on the /frameleaks/ line — the generic ID regex must
	// still match it.
	c1 := cards[1]
	if c1.id != "7819" {
		t.Errorf("id = %q, want 7819", c1.id)
	}
	if c1.url != "https://www.pinkoclub.com/frameleaks/7819-che-inculata-per-silvia-soprano.php" {
		t.Errorf("url = %q", c1.url)
	}
	if c1.title != "What an Ass-Fucking for Silvia Soprano" {
		t.Errorf("title = %q", c1.title)
	}
}

func TestParseListingClubLocalePrefix(t *testing.T) {
	cards := pcScraper().parseListing([]byte(`<article class="card"><a href="/en/video-porno-italiani/7914-the-best-man.php"><img src="https://img.pinkocdn.com/image/SC598/912-16_9.jpg"><h3 class="card__title">The Best Man</h3></a></article>`))
	if len(cards) != 1 || cards[0].id != "7914" {
		t.Fatalf("got %+v", cards)
	}
}

func TestParseDetailTGirls(t *testing.T) {
	d := parseDetail([]byte(tgDetailFixture))
	if d.title != "Lu Vienne prima col dildo" {
		t.Errorf("title = %q", d.title)
	}
	if d.description != "La bellissima Lu Vienne ha un appuntamento. Alla fine ingoia." {
		t.Errorf("description = %q", d.description)
	}
	if len(d.performers) != 2 || d.performers[0] != "Lu Vienne" || d.performers[1] != "Pedro" {
		t.Errorf("performers = %v", d.performers)
	}
	if !d.date.Equal(time.Date(2026, time.November, 26, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("date = %v", d.date)
	}
	if d.duration != 37*60 {
		t.Errorf("duration = %v", d.duration)
	}
}

func TestParseDetailClub(t *testing.T) {
	d := parseDetail([]byte(pcDetailFixture))
	if d.title != "The Last Dance – Ass Fucked in Virtual Reality" {
		t.Errorf("title = %q", d.title)
	}
	if d.description != "Deep in a secret underground military bunker, Christian Clay wakes up on a medical table for one final extreme experiment." {
		t.Errorf("description = %q", d.description)
	}
	if d.image != "https://img.pinkocdn.com/image/SC570/903-16_9.jpg" {
		t.Errorf("image = %q", d.image)
	}
	if len(d.performers) != 2 || d.performers[0] != "Giulia Diamond" || d.performers[1] != "Christian Clay" {
		t.Errorf("performers = %v", d.performers)
	}
	wantDate := time.Date(2026, time.July, 9, 0, 0, 0, 0, time.UTC)
	if !d.date.Equal(wantDate) {
		t.Errorf("date = %v, want %v", d.date, wantDate)
	}
	if d.duration != 42*60 {
		t.Errorf("duration = %v, want %v", d.duration, 42*60)
	}
}

func TestParseDetailClubTitleFallsBackToOGTitle(t *testing.T) {
	body := []byte(`
<meta property="og:title" content="Some Scene Title | Pinko Club">
<meta property="og:image" content="https://img.pinkocdn.com/image/x.jpg">
`)
	d := parseDetail(body)
	if d.title != "Some Scene Title" {
		t.Errorf("title = %q, want %q", d.title, "Some Scene Title")
	}
}

func TestMatchesURL(t *testing.T) {
	tg := tgScraper()
	pc := pcScraper()
	cases := []struct {
		s    *Scraper
		url  string
		want bool
	}{
		{tg, "https://www.pinkotgirls.com/new-video.php", true},
		{tg, "https://pinkotgirls.com/", true},
		{tg, "https://www.pinkoclub.com/new-video.php", false},
		{pc, "https://www.pinkoclub.com/new-video.php?page=1", true},
		{pc, "https://www.pinkotgirls.com/", false},
		{tg, "https://example.com/", false},
	}
	for _, c := range cases {
		if got := c.s.MatchesURL(c.url); got != c.want {
			t.Errorf("%s MatchesURL(%q) = %v, want %v", c.s.ID(), c.url, got, c.want)
		}
	}
}

func TestEmptyFirstListingIsParseError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, "<html>no cards</html>")
	}))
	defer srv.Close()
	s := tgScraper()
	s.cfg.Base = srv.URL
	ch, err := s.ListScenes(context.Background(), srv.URL, scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var errs, scenes int
	for r := range ch {
		switch r.Kind {
		case scraper.KindError:
			errs++
		case scraper.KindScene:
			scenes++
		}
	}
	if errs != 1 || scenes != 0 {
		t.Errorf("errors=%d scenes=%d, want 1 and 0", errs, scenes)
	}
}

func TestKnownScenesRoundTrip(t *testing.T) {
	card := func(id int) string {
		return fmt.Sprintf(`<article class="card"><a href="/videotrans/%d-scene-%d.php"><img src="https://img.pinkocdn.com/image/x%d.jpg"><h3 class="card__title">Scene %d</h3></a></article>`, id, id, id, id)
	}
	var mu sync.Mutex
	details := map[string]int{}
	pages := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/new-video.php" {
			p := r.URL.Query().Get("page")
			mu.Lock()
			pages[p]++
			mu.Unlock()
			switch p {
			case "1":
				_, _ = fmt.Fprint(w, card(9001)+card(9002))
			case "2":
				_, _ = fmt.Fprint(w, card(9003)+card(9004))
			default:
				_, _ = fmt.Fprint(w, "<html></html>")
			}
			return
		}
		id, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/videotrans/"), "-")
		mu.Lock()
		details[id]++
		mu.Unlock()
		_, _ = fmt.Fprint(w, tgDetailFixture)
	}))
	defer srv.Close()

	s := tgScraper()
	s.cfg.Base = srv.URL
	s.Client = srv.Client()
	run := func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		o.Workers = 1
		mu.Lock()
		clear(details)
		clear(pages)
		mu.Unlock()
		return s.ListScenes(context.Background(), srv.URL, o)
	}
	if got := testutil.KnownRoundTrip(t, run, scraper.ListOpts{}); len(got) != 4 {
		t.Fatalf("first run: %d scenes, want 4", len(got))
	}

	// A stored card first on page 1: its neighbour is still emitted, page 2 is
	// not requested, and the stored card gets no detail request.
	ch, err := run(scraper.ListOpts{KnownScenes: map[scraper.SceneKey]bool{{SiteID: "pinkotgirls", ID: "9001"}: true}})
	if err != nil {
		t.Fatal(err)
	}
	scenes, stopped := testutil.CollectScenesWithStop(t, ch)
	if !stopped || len(scenes) != 1 || scenes[0].ID != "9002" {
		t.Fatalf("stopped=%v scenes=%d, want true and [9002]", stopped, len(scenes))
	}
	mu.Lock()
	defer mu.Unlock()
	if details["9001"] != 0 {
		t.Error("detail requested for a stored scene")
	}
	if pages["2"] != 0 {
		t.Error("page 2 walked after a stored card")
	}
}

// A site that serves its last page again for every page past the end must not
// be walked forever.
func TestRepeatedPageEndsTheWalk(t *testing.T) {
	card := func(id int) string {
		return fmt.Sprintf(`<article class="card"><a href="/videotrans/%d-scene-%d.php"><img src="https://img.pinkocdn.com/image/x%d.jpg"><h3 class="card__title">Scene %d</h3></a></article>`, id, id, id, id)
	}
	var pages atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/new-video.php" {
			pages.Add(1)
			_, _ = fmt.Fprint(w, card(9001)+card(9002))
			return
		}
		_, _ = fmt.Fprint(w, tgDetailFixture)
	}))
	defer srv.Close()

	s := tgScraper()
	s.cfg.Base = srv.URL
	s.Client = srv.Client()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ch, err := s.ListScenes(ctx, srv.URL, scraper.ListOpts{Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	if got := len(testutil.CollectScenes(t, ch)); got != 2 {
		t.Errorf("got %d scenes, want 2", got)
	}
	if n := pages.Load(); n != 2 {
		t.Errorf("listing requested %d times, want 2 (page 1, then the repeat)", n)
	}
}
