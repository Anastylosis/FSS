package fanseven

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

// SuggestedDelay is the request spacing suggested for a whole-marketplace run:
// each creator costs one request.
const SuggestedDelay = time.Second

var _ scraper.CreatorDirectory = (*Scraper)(nil)

var (
	rootRe           = lazyre.New(`(?i)^(?:https?://)?(?:www\.)?fanseven\.com(?:/(?:de|en))?/?$`)
	creatorSitemapRe = lazyre.New(`^/sitemaps/creators-\d+\.xml$`)
	creatorLocRe     = lazyre.New(`^/(?:[a-z]{2}/)?creator/([A-Za-z0-9_.-]+)/?$`)
)

// MatchesRootURL accepts the site's home page only; MatchesURL never does.
func (s *Scraper) MatchesRootURL(u string) bool { return rootRe.MatchString(strings.TrimSpace(u)) }

// SuggestedDelay implements scraper.CreatorDirectory.
func (s *Scraper) SuggestedDelay() time.Duration { return SuggestedDelay }

// StudioIdentity names the creator behind any URL MatchesURL accepts by its
// lowercased handle, so locale prefixes and www. compare equal. It is not a
// storage key.
func (s *Scraper) StudioIdentity(u string) string {
	if handle, ok := creatorHandle(u); ok {
		return siteID + "/" + handle
	}
	return ""
}

// ListCreators reads the creators-N files of the sitemap index: two requests
// at today's size.
func (s *Scraper) ListCreators(ctx context.Context, opts scraper.DirectoryOpts) (<-chan scraper.CreatorResult, error) {
	out := make(chan scraper.CreatorResult)
	go func() {
		defer close(out)
		defer func() {
			if r := recover(); r != nil {
				sendCreator(ctx, out, scraper.CreatorResult{Err: fmt.Errorf("%s: creator listing panicked: %v", siteID, r)})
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
	indexURL := s.siteBase + "/sitemap.xml"
	var files, inFile int
	w := &sitemapwalk.Walker{
		Client:  s.Client,
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
		Delay:   opts.Delay,
		Follow: func(loc string) bool {
			u, err := url.Parse(loc)
			if err != nil || !sameHost(u.Host, base.Host) || !creatorSitemapRe.MatchString(u.Path) {
				return false
			}
			files++
			return true
		},
		ChildDone: func(loc string) error {
			n := inFile
			inFile = 0
			if n == 0 {
				return scraper.ParseError(loc, errors.New("sitemap file lists no creator"))
			}
			return nil
		},
	}
	seen := map[string]bool{}
	var skipped int
	walkErr := w.Walk(ctx, indexURL, func(e sitemapwalk.Entry) error {
		creatorURL := creatorFromLoc(e.Loc, base.Host)
		if creatorURL == "" {
			skipped++
			return nil
		}
		inFile++
		if seen[creatorURL] {
			return nil
		}
		seen[creatorURL] = true
		if !sendCreator(ctx, out, scraper.CreatorResult{URL: creatorURL}) {
			return ctx.Err()
		}
		return nil
	})
	scraper.Debugf(1, "%s: %d creators from %d sitemap files (%d entries skipped)", siteID, len(seen), files, skipped)
	if ctx.Err() != nil {
		return
	}
	switch {
	case walkErr != nil:
		sendCreator(ctx, out, scraper.CreatorResult{Err: fmt.Errorf("%s: creator list incomplete: %w", siteID, walkErr)})
	case files == 0:
		sendCreator(ctx, out, scraper.CreatorResult{Err: scraper.ParseError(indexURL, errors.New("sitemap index lists no creators file"))})
	case len(seen) == 0:
		sendCreator(ctx, out, scraper.CreatorResult{Err: scraper.ParseError(indexURL, errors.New("creator sitemaps list no creators"))})
	}
}

// creatorFromLoc rebuilds a sitemap <loc> in the form PreferredStudioURL
// stores under, or returns "" for anything else.
func creatorFromLoc(loc, host string) string {
	u, err := url.Parse(loc)
	if err != nil || !sameHost(u.Host, host) {
		return ""
	}
	m := creatorLocRe.FindStringSubmatch(u.Path)
	if m == nil {
		return ""
	}
	return defaultSiteBase + "/en/creator/" + strings.ToLower(m[1])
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
