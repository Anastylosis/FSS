package manyvids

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
	rootRe = lazyre.New(`(?i)^(?:https?://)?(?:www\.)?manyvids\.com/?$`)
	// The child URLs carry a UUID that is not in robots.txt or the index's own
	// URL, so the files are picked by their shape, never by that UUID.
	profileSitemapRe = lazyre.New(`^/sitemaps/profile/[^/]+/\d+\.xml$`)
	// Each profile lists five URLs; only the one MatchesURL accepts is a creator.
	creatorLocRe = lazyre.New(`^/Profile/(\d+)/([^/?#\s]+)/Store/Videos$`)
)

// MatchesRootURL accepts the site's home page only; MatchesURL never does.
func (s *Scraper) MatchesRootURL(u string) bool { return rootRe.MatchString(strings.TrimSpace(u)) }

// SuggestedDelay implements scraper.CreatorDirectory.
func (s *Scraper) SuggestedDelay() time.Duration { return SuggestedDelay }

// ListCreators reads the creators from the profile files of the sitemap
// index: 28 requests at today's size.
func (s *Scraper) ListCreators(ctx context.Context, opts scraper.DirectoryOpts) (<-chan scraper.CreatorResult, error) {
	out := make(chan scraper.CreatorResult)
	go func() {
		defer close(out)
		defer func() {
			if r := recover(); r != nil {
				sendCreator(ctx, out, scraper.CreatorResult{Err: fmt.Errorf("manyvids: creator listing panicked: %v", r)})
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
	indexURL := s.siteBase + "/sitemaps/sitemap.xml"
	var files, inFile int
	w := &sitemapwalk.Walker{
		Client:  s.client,
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
		Delay:   opts.Delay,
		Follow: func(loc string) bool {
			u, err := url.Parse(loc)
			if err != nil || !sameHost(u.Host, base.Host) || !profileSitemapRe.MatchString(u.Path) {
				return false
			}
			files++
			return true
		},
		ChildDone: func(loc string) error {
			n := inFile
			inFile = 0
			if n == 0 {
				return emptyFile(loc)
			}
			return nil
		},
	}
	seen := map[string]bool{}
	var skipped int
	walkErr := w.Walk(ctx, indexURL, func(e sitemapwalk.Entry) error {
		id, creatorURL := creatorFromLoc(e.Loc, base.Host)
		if creatorURL == "" {
			skipped++
			return nil
		}
		inFile++
		if seen[id] {
			return nil
		}
		seen[id] = true
		if !sendCreator(ctx, out, scraper.CreatorResult{URL: creatorURL}) {
			return ctx.Err()
		}
		return nil
	})
	scraper.Debugf(1, "manyvids: %d creators from %d sitemap files (%d other entries skipped)", len(seen), files, skipped)
	if ctx.Err() != nil {
		return
	}
	switch {
	case walkErr != nil:
		sendCreator(ctx, out, scraper.CreatorResult{Err: fmt.Errorf("manyvids: creator list incomplete: %w", walkErr)})
	case files == 0:
		sendCreator(ctx, out, scraper.CreatorResult{Err: scraper.ParseError(indexURL, errors.New("sitemap index lists no profile file"))})
	case len(seen) == 0:
		sendCreator(ctx, out, scraper.CreatorResult{Err: scraper.ParseError(indexURL, errors.New("profile sitemaps list no creators"))})
	}
}

// creatorFromLoc returns the creator ID and the profile URL as the sitemap
// spells it, or "" for any of a profile's other four entries.
func creatorFromLoc(loc, host string) (id, creatorURL string) {
	u, err := url.Parse(loc)
	if err != nil || !sameHost(u.Host, host) {
		return "", ""
	}
	m := creatorLocRe.FindStringSubmatch(u.EscapedPath())
	if m == nil {
		return "", ""
	}
	return m[1], "https://www.manyvids.com/Profile/" + m[1] + "/" + m[2] + "/Store/Videos"
}

// emptyFile is the error for a well-formed sitemap file that held no creator:
// a site losing a file must not read as a shorter list.
func emptyFile(loc string) error {
	return scraper.ParseError(loc, errors.New("sitemap file lists no creator"))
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
