package kink

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

// Two cards and the paginator, verbatim from the 2026-12-08 recording of
// /shoots?sort=published&page=1 (cards now carry a data-testid before class).
const listingHTMLTestID = `<html><body>
<div class="row">
					<div class="col">
						<div data-testid="components-presentedthumbnailmacros-element-shoot-thumbnail" class="card shoot-thumbnail ">
		
		
		
		
		
		
		
		
		
		
		
                <div class="card-img-top position-relative rounded-0">
                    <div class="favorite-button icon mx-2 "
		data-id="108649"
		data-type="shoot"
		data-title=""
		title="Favorite "
		tabindex="0"><span class="heart">&#xe800;</span>
	</div>
                    <a data-testid="components-presentedthumbnailmacros-link-5" href="/shoot/108649" class="d-block position-relative overflow-hidden" aria-label="Willing to Go the Distance">
                        <span class="kink-tag kink-tag__is-new"></span>
                            <img class="watermark-multisite-logo" loading="lazy" src="https://imgopt02.kink.com/assets/k-mini.png" alt="Kink Logo"/>
                        
                        
                        
                        <span class="d-block ratio ratio-thumbnail">
                            <img fetchpriority="high" data-src="https://imgopt02.kink.com/v2/imagedb/shoots/108649/public/indexImage/108649_index_03_thumb.png?w=400&amp;s=5e13279898f5cc80e79e342eca1804375810eb63db2e59d21e505033841a87ef" alt="Willing to Go the Distance" data-sfw="false"   data-trailer-url="https://cdnp.kink.com/v2/imagedb/shoots/108649/public/trailer/108649_trailer_high.mp4" data-trailer-start="6"  class="has-kink-spinner"/>
                        </span>
                    </a>
                </div>
            
            <div class="card-body px-0 pb-1 pt-0 d-block text-start">
                <span class="card-body-title mt-2">
                    <a data-testid="components-presentedthumbnailmacros-link-6" href="/shoot/108649" title="Willing to Go the Distance" class="d-block overflow-hidden text-elipsis h5">
                        Willing to Go the Distance
                    </a>
                    
	
		<span class="icon-quality"> 4K </span>
	

                </span>
                <small class="col-12 mt-2 fs-6 h2 text-truncate d-block text-primary no-blur">
                        <a data-testid="components-presentedthumbnailmacros-link-7-1" href="/model/50939/Daisy-Ducati" title="Daisy Ducati, Peter Fox">Daisy Ducati</a>
                                , <a data-testid="components-presentedthumbnailmacros-link-7-2" href="/model/101943/Peter-Fox" title="Daisy Ducati, Peter Fox">Peter Fox</a>
                                
                    </small>
                <div class="shoot-thumbnail-footer fs-6 d-flex flex-wrap gap-3 mt-2 no-blur"><a data-testid="components-presentedthumbnailmacros-link-8" href="/channel/edgedandbound" class="channel-tag">
                            <small>
                                Edged and Bound</small>
                        </a><span class="small text-muted d-flex gap-3 no-blur">
                            
                                <span class="no-blur">Dec 7, 2026</span>
                            <span class="d-block thumb-ratings no-blur">
                                    <span class="thumb-up no-blur">
                                        72%
                                    </span>
                                </span></span></div>
            </div>
        </div>
    
					</div>
					<div class="col">
						<div data-testid="components-presentedthumbnailmacros-element-shoot-thumbnail" class="card shoot-thumbnail ">
		
		
		
		
		
		
		
		
		
		
		
                <div class="card-img-top position-relative rounded-0">
                    <div class="favorite-button icon mx-2 "
		data-id="108615"
		data-type="shoot"
		data-title=""
		title="Favorite "
		tabindex="0"><span class="heart">&#xe800;</span>
	</div>
                    <a data-testid="components-presentedthumbnailmacros-link-5" href="/shoot/108615" class="d-block position-relative overflow-hidden" aria-label="Rebel Without a Cause">
                        <span class="kink-tag kink-tag__is-new"></span>
                            <img class="watermark-multisite-logo" loading="lazy" src="https://imgopt02.kink.com/assets/k-mini.png" alt="Kink Logo"/>
                        
                        
                        
                        <span class="d-block ratio ratio-thumbnail">
                            <img fetchpriority="high" data-src="https://imgopt02.kink.com/v2/imagedb/shoots/108615/public/indexImage/108615_index_03_thumb.png?w=400&amp;s=1fc1114aa06ee89bf528134bbb12efb0614f5b1b60c3bffbdbe037a7bfde9fd5" alt="Rebel Without a Cause" data-sfw="false"   data-trailer-url="https://cdnp.kink.com/v2/imagedb/shoots/108615/public/trailer/108615_trailer_high.mp4" data-trailer-start="6"  class="has-kink-spinner"/>
                        </span>
                    </a>
                </div>
            
            <div class="card-body px-0 pb-1 pt-0 d-block text-start">
                <span class="card-body-title mt-2">
                    <a data-testid="components-presentedthumbnailmacros-link-6" href="/shoot/108615" title="Rebel Without a Cause" class="d-block overflow-hidden text-elipsis h5">
                        Rebel Without a Cause
                    </a>
                    
	
		<span class="icon-quality"> 4K </span>
	

                </span>
                <small class="col-12 mt-2 fs-6 h2 text-truncate d-block text-primary no-blur">
                        <a data-testid="components-presentedthumbnailmacros-link-7-1" href="/model/100476/Rebel-Rhyder" title="Rebel Rhyder , Xander Corvus">Rebel Rhyder</a>
                                , <a data-testid="components-presentedthumbnailmacros-link-7-2" href="/model/46000/Xander-Corvus" title="Rebel Rhyder , Xander Corvus">Xander Corvus</a>
                                
                    </small>
                <div class="shoot-thumbnail-footer fs-6 d-flex flex-wrap gap-3 mt-2 no-blur"><a data-testid="components-presentedthumbnailmacros-link-8" href="/channel/sexandsubmission" class="channel-tag">
                            <small>
                                Sex And Submission</small>
                        </a><span class="small text-muted d-flex gap-3 no-blur">
                            
                                <span class="no-blur">Dec 4, 2026</span>
                            <span class="d-block thumb-ratings no-blur">
                                    <span class="thumb-up no-blur">
                                        97%
                                    </span>
                                </span></span></div>
            </div>
        </div>
    
					</div>
</div>
    <div role="navigation" class="paginator d-flex justify-content-center align-items-center my-4  " aria-label="pagination">
        <ul class="pagination justify-content-center mb-0">
			<li class="page-item disabled">
				<div class="page-link cursor-pointer " data-page="1"><<</div>
			</li>
            
            
                <li class="page-item disabled active">
                    <div class="page-link cursor-pointer " data-page="1">1</div>
                </li>
            
                <li class="page-item ">
                    <div class="page-link cursor-pointer " data-page="2">2</div>
                </li>
            
                <li class="page-item ">
                    <div class="page-link cursor-pointer " data-page="3">3</div>
                </li>
            
                <li class="page-item ">
                    <div class="page-link cursor-pointer " data-page="4">4</div>
                </li>
            
            
                
                    <li class="page-item">
                        <span class="page-link page-link-more">...</span>
                    </li>
                
                <li class="page-item">
                    <div class="page-link cursor-pointer " data-page="582">582</div>
                </li>
            
			<li class="page-item">
				<div class="page-link cursor-pointer " data-page="2">>></div>
			</li>
        </ul>
    </div>
</body></html>`

func TestFetchListingTestIDCards(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, listingHTMLTestID)
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client()}
	listBase := ts.URL + "/shoots?sort=published"
	entries, totalPages, err := s.fetchListing(context.Background(), listBase+"&page=1", listBase)
	if err != nil {
		t.Fatal(err)
	}
	if totalPages != 582 {
		t.Errorf("totalPages = %d, want 582", totalPages)
	}
	if len(entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(entries))
	}
	e := entries[0]
	if e.id != "108649" || e.title != "Willing to Go the Distance" {
		t.Errorf("id/title = %q/%q", e.id, e.title)
	}
	if want := "https://imgopt02.kink.com/v2/imagedb/shoots/108649/public/indexImage/108649_index_03_thumb.png?w=400&s=5e13279898f5cc80e79e342eca1804375810eb63db2e59d21e505033841a87ef"; e.thumbnail != want {
		t.Errorf("thumbnail = %q", e.thumbnail)
	}
	if e.preview != "https://cdnp.kink.com/v2/imagedb/shoots/108649/public/trailer/108649_trailer_high.mp4" {
		t.Errorf("preview = %q", e.preview)
	}
	if len(e.performers) != 2 || e.performers[0] != "Daisy Ducati" || e.performers[1] != "Peter Fox" {
		t.Errorf("performers = %v", e.performers)
	}
	if e.channel != "Edged and Bound" || e.date != "Dec 7, 2026" {
		t.Errorf("channel/date = %q/%q", e.channel, e.date)
	}
	if entries[1].id != "108615" || entries[1].channel != "Sex And Submission" {
		t.Errorf("second entry = %+v", entries[1])
	}
}

func TestFetchListingLinksWithoutCards(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `<html><body><a href="/shoot/108649">x</a></body></html>`)
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client()}
	_, _, err := s.fetchListing(context.Background(), ts.URL+"/tag/x?page=3", ts.URL+"/tag/x")
	var se *scraper.ScrapeError
	if !errors.As(err, &se) || se.Kind != scraper.FailureParse {
		t.Fatalf("err = %v, want a ParseError", err)
	}
}

func collectResults(t *testing.T, ch <-chan scraper.SceneResult) (scenes int, errs []error) {
	t.Helper()
	for r := range ch {
		switch {
		case r.Err != nil:
			errs = append(errs, r.Err)
		case r.Scene.ID != "":
			scenes++
		}
	}
	return scenes, errs
}

func TestEmptyPageOne(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `<html><body>No results</body></html>`)
	}))
	defer ts.Close()
	s := &Scraper{client: ts.Client()}

	for _, tc := range []struct {
		path    string
		wantErr bool
	}{
		{"", true},
		{"/shoots", true},
		{"/channel/some-channel", false},
		{"/tag/some-tag", false},
		{"/model/1/Some-One", false},
		{"/shoots?channelIds=x", false},
	} {
		t.Run(strings.TrimPrefix(tc.path, "/"), func(t *testing.T) {
			ch, err := s.ListScenes(context.Background(), ts.URL+tc.path, scraper.ListOpts{Workers: 1})
			if err != nil {
				t.Fatal(err)
			}
			n, errs := collectResults(t, ch)
			if n != 0 {
				t.Errorf("scenes = %d", n)
			}
			if tc.wantErr {
				var se *scraper.ScrapeError
				if len(errs) != 1 || !errors.As(errs[0], &se) || se.Kind != scraper.FailureParse {
					t.Errorf("errs = %v, want one ParseError", errs)
				}
			} else if len(errs) != 0 {
				t.Errorf("errs = %v, want none", errs)
			}
		})
	}
}

func TestListScenesTestIDCards(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/shoot/"):
			_, _ = fmt.Fprint(w, detailHTML)
		case r.URL.Query().Get("page") == "1":
			_, _ = fmt.Fprint(w, strings.Replace(listingHTMLTestID, `data-page="2">>>`, `data-page="1">>>`, 1))
		default:
			_, _ = fmt.Fprint(w, `<html><body></body></html>`)
		}
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client()}
	ch, err := s.ListScenes(context.Background(), ts.URL, scraper.ListOpts{Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	scenes := testutil.CollectScenes(t, ch)
	if len(scenes) != 2 {
		t.Fatalf("got %d scenes, want 2", len(scenes))
	}
	for _, sc := range scenes {
		if sc.ID != "108649" && sc.ID != "108615" {
			t.Errorf("ID = %q", sc.ID)
		}
	}
}
