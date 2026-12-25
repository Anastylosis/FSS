package iwantclips

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/internal/scrapers/sitemapwalk"
	"github.com/Anastylosis/FSS/scraper"
)

// SuggestedDelay is the request spacing suggested for a whole-marketplace run.
const SuggestedDelay = 2 * time.Second

var _ scraper.CreatorDirectory = (*Scraper)(nil)

var (
	rootRe = lazyre.New(`(?i)^(?:https?://)?(?:www\.)?iwantclips\.com/?$`)
	// The artist sitemap is one file and lists live stores only.
	storeLocRe = lazyre.New(`^/store/(\d+)/([^/?#\s]+)$`)
)

const artistSitemapPath = "/sitemap/artist/sitemap_artist.xml"

// MatchesRootURL accepts the site's home page only; MatchesURL never does.
func (s *Scraper) MatchesRootURL(u string) bool { return rootRe.MatchString(strings.TrimSpace(u)) }

// SuggestedDelay implements scraper.CreatorDirectory.
func (s *Scraper) SuggestedDelay() time.Duration { return SuggestedDelay }

// ListCreators reads the stores from the artist sitemap: one request.
func (s *Scraper) ListCreators(ctx context.Context, opts scraper.DirectoryOpts) (<-chan scraper.CreatorResult, error) {
	out := make(chan scraper.CreatorResult)
	go func() {
		defer close(out)
		defer func() {
			if r := recover(); r != nil {
				sendCreator(ctx, out, scraper.CreatorResult{Err: fmt.Errorf("iwantclips: creator listing panicked: %v", r)})
			}
		}()
		s.listCreators(ctx, opts, out)
	}()
	return out, nil
}

func (s *Scraper) listCreators(ctx context.Context, opts scraper.DirectoryOpts, out chan<- scraper.CreatorResult) {
	base, err := url.Parse(s.siteBase)
	if err != nil {
		sendCreator(ctx, out, scraper.CreatorResult{Err: err})
		return
	}
	sitemapURL := s.siteBase + artistSitemapPath
	w := &sitemapwalk.Walker{
		Client:  s.client,
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
		Delay:   opts.Delay,
		// The file is a url set; an index here would be a site change to look at, not follow.
		Follow: func(string) bool { return false },
	}
	seen := map[string]bool{}
	var skipped int
	walkErr := w.Walk(ctx, sitemapURL, func(e sitemapwalk.Entry) error {
		id, creatorURL := creatorFromLoc(e.Loc, base.Host)
		if creatorURL == "" {
			skipped++
			return nil
		}
		if seen[id] {
			return nil
		}
		seen[id] = true
		if !sendCreator(ctx, out, scraper.CreatorResult{URL: creatorURL}) {
			return ctx.Err()
		}
		return nil
	})
	scraper.Debugf(1, "iwantclips: %d creators from the artist sitemap (%d entries skipped)", len(seen), skipped)
	if ctx.Err() != nil {
		return
	}
	switch {
	case walkErr != nil:
		sendCreator(ctx, out, scraper.CreatorResult{Err: fmt.Errorf("iwantclips: creator list incomplete: %w", walkErr)})
	case len(seen) == 0:
		sendCreator(ctx, out, scraper.CreatorResult{Err: scraper.ParseError(sitemapURL, errors.New("artist sitemap lists no creators"))})
	}
}

// creatorFromLoc rebuilds a sitemap <loc> (on www., which redirects to the
// bare host) as the store URL form, or returns "" for anything else. A store
// URL without a username is skipped: ListScenes cannot read it.
func creatorFromLoc(loc, host string) (id, creatorURL string) {
	u, err := url.Parse(loc)
	if err != nil || !sameHost(u.Host, host) {
		return "", ""
	}
	m := storeLocRe.FindStringSubmatch(u.EscapedPath())
	if m == nil {
		return "", ""
	}
	return m[1], "https://iwantclips.com/store/" + m[1] + "/" + m[2]
}

func sameHost(a, b string) bool {
	return strings.EqualFold(strings.TrimPrefix(strings.ToLower(a), "www."), strings.TrimPrefix(strings.ToLower(b), "www."))
}

func sendCreator(ctx context.Context, out chan<- scraper.CreatorResult, r scraper.CreatorResult) bool {
	select {
	case out <- r:
		return true
	case <-ctx.Done():
		return false
	}
}
