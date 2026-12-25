package yourvids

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
	rootRe = lazyre.New(`(?i)^(?:https?://)?(?:www\.)?yourvids\.com/?$`)
	// The creator list is one file today; the video sitemap splits at 10,000
	// entries per file, so a second creators file is expected to be -1, -2...
	creatorSitemapRe = lazyre.New(`^/sitemap-creators(?:-\d+)?\.xml$`)
	creatorLocRe     = lazyre.New(`^/creators/([\w-]+)/?$`)
)

// MatchesRootURL accepts the site's home page only; MatchesURL never does.
func (s *Scraper) MatchesRootURL(u string) bool { return rootRe.MatchString(strings.TrimSpace(u)) }

// SuggestedDelay implements scraper.CreatorDirectory.
func (s *Scraper) SuggestedDelay() time.Duration { return SuggestedDelay }

// ListCreators reads the creators from the sitemap index's
// sitemap-creators files: two requests at today's size.
func (s *Scraper) ListCreators(ctx context.Context, opts scraper.DirectoryOpts) (<-chan scraper.CreatorResult, error) {
	out := make(chan scraper.CreatorResult)
	go func() {
		defer close(out)
		defer func() {
			if r := recover(); r != nil {
				sendCreator(ctx, out, scraper.CreatorResult{Err: fmt.Errorf("yourvids: creator listing panicked: %v", r)})
			}
		}()
		s.listCreators(ctx, opts, out)
	}()
	return out, nil
}

func (s *Scraper) listCreators(ctx context.Context, opts scraper.DirectoryOpts, out chan<- scraper.CreatorResult) {
	base, err := url.Parse(s.apiBase)
	if err != nil {
		sendCreator(ctx, out, scraper.CreatorResult{Err: err})
		return
	}
	indexURL := s.apiBase + "/sitemap.xml"
	var files, inFile int
	w := &sitemapwalk.Walker{
		Client:  s.client,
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
				return emptyFile(loc)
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
	scraper.Debugf(1, "yourvids: %d creators from %d sitemap files (%d entries skipped)", len(seen), files, skipped)
	if ctx.Err() != nil {
		return
	}
	switch {
	case walkErr != nil:
		sendCreator(ctx, out, scraper.CreatorResult{Err: fmt.Errorf("yourvids: creator list incomplete: %w", walkErr)})
	case files == 0:
		sendCreator(ctx, out, scraper.CreatorResult{Err: scraper.ParseError(indexURL, errors.New("sitemap index lists no sitemap-creators file"))})
	case len(seen) == 0:
		sendCreator(ctx, out, scraper.CreatorResult{Err: scraper.ParseError(indexURL, errors.New("creator sitemaps list no creators"))})
	}
}

// creatorFromLoc rebuilds a sitemap <loc> as the canonical creator URL, the
// form PreferredStudioURL stores under, or returns "" for anything else.
func creatorFromLoc(loc, host string) string {
	u, err := url.Parse(loc)
	if err != nil || !sameHost(u.Host, host) {
		return ""
	}
	m := creatorLocRe.FindStringSubmatch(u.Path)
	if m == nil {
		return ""
	}
	return "https://yourvids.com/creators/" + m[1]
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
