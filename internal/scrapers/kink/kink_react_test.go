package kink

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

// Two cards and the pager, trimmed from /shoots?sort=published on 2026-12-28
// (utility classes, lazy-loaded images, <button> pager).
const listingHTMLReact = `<html><body>
<div class="tw:-mx-3 tw:flex" data-search-id="x"><div class="tw:mt-6"><div data-testid="components-presentedthumbnailmacros-element-shoot-thumbnail" class="tw:relative tw:flex"><div class="tw:relative tw:w-full tw:rounded-none"><button type="button" class="tw:absolute" data-id="108614" data-type="shoot" data-title="Anal Domination" title="Favorite Anal Domination"><span aria-hidden="true"></span></button><a data-testid="components-presentedthumbnailmacros-link-5" href="/shoot/108614" class="tw:relative tw:block"><span class="tw:kink-tag"></span><img class="tw:absolute" loading="lazy" src="https://imgopt02.kink.com/assets/k-mini.png" alt="Kink Logo" aria-hidden="true"/><div class="tw:relative"><img data-trailer-url="https://cdnp.kink.com/v2/imagedb/shoots/108614/public/trailer/108614_trailer_high.mp4" data-trailer-start="6" alt="Anal Domination" data-loaded="true" src="https://imgopt02.kink.com/v2/imagedb/shoots/108614/public/indexImage/108614_09_thumb.png?w=400&amp;s=43cd"/></div></a></div><div class="tw:block"><span class="tw:mt-2"><a data-testid="components-presentedthumbnailmacros-link-6" href="/shoot/108614" title="Anal Domination" class="tw:text-h5">Anal Domination</a><span class="tw:flex"> 4K </span></span><small class="tw:mt-2"><a data-testid="components-presentedthumbnailmacros-link-7-1" href="/model/59499/Small-Hands" title="Small Hands, Luna Lovely ">Small Hands</a> , <a data-testid="components-presentedthumbnailmacros-link-7-2" href="/model/62161/Luna-Lovely" title="Small Hands, Luna Lovely ">Luna Lovely</a></small><div class="tw:mt-2"><a data-testid="components-presentedthumbnailmacros-link-8" href="/channel/brutalsessions" class="tw:basis-auto"><small>Dungeon Sex</small></a><span class="tw:flex"><span>Dec 25, 2026</span><span class="tw:block"><span class="tw:thumb-up">98<!-- -->%</span></span></span></div></div></div></div><div class="tw:mt-6"><div data-testid="components-presentedthumbnailmacros-element-shoot-thumbnail" class="tw:relative tw:flex"><div class="tw:relative tw:w-full tw:rounded-none"><a data-testid="components-presentedthumbnailmacros-link-5" href="/shoot/39099" class="tw:relative tw:block"><img class="tw:absolute" src="https://imgopt02.kink.com/assets/k-mini.png" alt="Kink Logo"/><div class="tw:relative"><img alt="Older &amp; Lazy" data-sfw="false" data-src="https://imgopt02.kink.com/imagedb/39099/indexImage/39099_index_thumb.png"/></div></a></div><div class="tw:block"><span class="tw:mt-2"><a data-testid="components-presentedthumbnailmacros-link-6" href="/shoot/39099" title="Older &amp; Lazy" class="tw:text-h5">Older &amp; Lazy</a></span><small class="tw:mt-2"><a data-testid="components-presentedthumbnailmacros-link-7-1" href="/model/1/Lorelei-Lee" title="Lorelei Lee">Lorelei Lee</a></small><div class="tw:mt-2"><a data-testid="components-presentedthumbnailmacros-link-8" href="/channel/hogtied" class="tw:basis-auto"><small>Hogtied</small></a><span class="tw:flex"><span>Oct 29, 2015</span><span class="tw:block"></span></span></div></div></div></div></div>
<ul><li><button type="button" class="tw:relative" data-page="1" aria-disabled="true" tabindex="-1">&lt;&lt;</button></li><li><button type="button" data-page="1" aria-current="page">1</button></li><li><button type="button" data-page="2">2</button></li><li><button type="button" data-page="2">&gt;&gt;</button></li></ul>
<footer><a href="/model/9/Not-Cast">Not Cast</a></footer>
</body></html>`

// Trimmed from /shoot/108614 on 2026-12-28: no data-setup, and the JSON-LD
// duration is the trailer's.
const detailHTMLReact = `<html><head>
<script type="application/ld+json">{"@context":"https://schema.org/","@type":"VideoObject","name":"Anal Domination","thumbnailUrl":"https://imgopt02.kink.com/v2/imagedb/shoots/108614/public/indexImage/108614_09_thumb.png","uploadDate":"2026-12-25T08:00:00.000Z","description":"A description.","duration":"PT1M13S","actor":[{"@type":"Person","name":"Small Hands"},{"@type":"Person","name":"Luna Lovely"}]}</script>
</head><body>
<a data-testid="layouts-navbar-navbar-search-menu-link-featured-category-1" class="featured-category" href="/tag/cbt-bdsm">CBT</a>
<span class="tw:text-text-muted">Dec 25, 2026</span><span class="tw:text-text-muted"><span class="tw:clock"> 58:23</span></span><span class="tw:flex"> 4K </span></div><div class="tw:pt-2"><h1 class="tw:relative">Anal Domination</h1>
<a data-testid="index-macros-link-1-1" class="tw:font-bold" href="/tag/anal-bdsm">Anal, </a><a data-testid="index-macros-link-1-2" class="tw:font-bold" href="/tag/rope-bondage">Rope Bondage, </a><a data-testid="index-macros-link-1-3" class="tw:font-bold" href="/tag/leather">Leather</a>
</body></html>`

func reactServer(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	pages := &[]string{}
	page2 := strings.NewReplacer("108614", "208614", "39099", "49099").Replace(listingHTMLReact)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/shoot/") {
			_, _ = fmt.Fprint(w, detailHTMLReact)
			return
		}
		p := r.URL.Query().Get("page")
		*pages = append(*pages, p)
		if p == "2" {
			_, _ = fmt.Fprint(w, page2)
			return
		}
		// Past its last page the site redirects to page 1.
		_, _ = fmt.Fprint(w, listingHTMLReact)
	}))
	t.Cleanup(ts.Close)
	return ts, pages
}

func TestFetchListingReactCards(t *testing.T) {
	ts, _ := reactServer(t)
	s := &Scraper{client: ts.Client()}
	base := ts.URL + "/shoots?sort=published"
	entries, total, err := s.fetchListing(context.Background(), base+"&page=1", base)
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(entries) != 2 {
		t.Fatalf("pages = %d, entries = %d, want 2 and 2", total, len(entries))
	}
	e := entries[0]
	if e.id != "108614" || e.title != "Anal Domination" || e.channel != "Dungeon Sex" || e.date != "Dec 25, 2026" {
		t.Errorf("entry = %+v", e)
	}
	if e.thumbnail != "https://imgopt02.kink.com/v2/imagedb/shoots/108614/public/indexImage/108614_09_thumb.png?w=400&s=43cd" {
		t.Errorf("thumbnail = %q", e.thumbnail)
	}
	if e.preview != "https://cdnp.kink.com/v2/imagedb/shoots/108614/public/trailer/108614_trailer_high.mp4" {
		t.Errorf("preview = %q", e.preview)
	}
	if !slices.Equal(e.performers, []string{"Small Hands", "Luna Lovely"}) {
		t.Errorf("performers = %v", e.performers)
	}
	e = entries[1]
	if e.title != "Older & Lazy" || e.thumbnail != "https://imgopt02.kink.com/imagedb/39099/indexImage/39099_index_thumb.png" {
		t.Errorf("lazy-loaded entry = %+v", e)
	}
	if !slices.Equal(e.performers, []string{"Lorelei Lee"}) {
		t.Errorf("last card's performers = %v, must not reach past the card", e.performers)
	}
}

func TestListScenesReactEndsWithPager(t *testing.T) {
	ts, pages := reactServer(t)
	s := &Scraper{client: ts.Client()}
	ch, err := s.ListScenes(context.Background(), ts.URL, scraper.ListOpts{Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	scenes := testutil.CollectScenes(t, ch)
	if len(scenes) != 4 || !slices.Equal(*pages, []string{"1", "2"}) {
		t.Fatalf("got %d scenes from pages %v, want 4 from 1 and 2", len(scenes), *pages)
	}
	sc := scenes[0]
	if sc.Duration != 58*60+23 {
		t.Errorf("Duration = %d, want 3503", sc.Duration)
	}
	if !slices.Equal(sc.Tags, []string{"anal", "rope bondage", "leather", "4K"}) {
		t.Errorf("Tags = %v", sc.Tags)
	}
	if sc.Studio != "Dungeon Sex" || sc.Date.Format("2006-01-02") != "2026-12-25" {
		t.Errorf("Studio/Date = %q/%v", sc.Studio, sc.Date)
	}
}

func TestEmptySeriesIsAnError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `<html><body></body></html>`)
	}))
	defer ts.Close()
	s := &Scraper{client: ts.Client()}
	ch, err := s.ListScenes(context.Background(), ts.URL+"/series/x", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	n, errs := collectResults(t, ch)
	var se *scraper.ScrapeError
	if n != 0 || len(errs) != 1 || !errors.As(errs[0], &se) || se.Kind != scraper.FailureParse {
		t.Errorf("scenes = %d, errs = %v, want one ParseError", n, errs)
	}
}
