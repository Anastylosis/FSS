package loyalfans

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
	rootRe          = lazyre.New(`(?i)^(?:https?://)?(?:www\.)?loyalfans\.com/?$`)
	modelSitemapRe  = lazyre.New(`^/sitemap/models/\d+\.xml$`)
	creatorLocPathR = lazyre.New(`^/([^/]+)$`)
)

// MatchesRootURL accepts the site's home page only; MatchesURL never does.
func (s *Scraper) MatchesRootURL(u string) bool { return rootRe.MatchString(strings.TrimSpace(u)) }

// SuggestedDelay implements scraper.CreatorDirectory.
func (s *Scraper) SuggestedDelay() time.Duration { return SuggestedDelay }

// ListCreators reads the creators from the model files of the sitemap index:
// 31 requests at today's size. It never sets Empty: nothing short of the
// scrape itself says whether a creator has videos.
func (s *Scraper) ListCreators(ctx context.Context, opts scraper.DirectoryOpts) (<-chan scraper.CreatorResult, error) {
	out := make(chan scraper.CreatorResult)
	go func() {
		defer close(out)
		defer func() {
			if r := recover(); r != nil {
				sendCreator(ctx, out, scraper.CreatorResult{Err: fmt.Errorf("loyalfans: creator listing panicked: %v", r)})
			}
		}()
		s.listCreators(ctx, opts, out)
	}()
	return out, nil
}

func (s *Scraper) listCreators(ctx context.Context, opts scraper.DirectoryOpts, out chan<- scraper.CreatorResult) {
	base, err := url.Parse(s.base)
	if err != nil {
		sendCreator(ctx, out, scraper.CreatorResult{Err: err})
		return
	}
	indexURL := s.base + "/sitemap/sitemap-index.xml"
	var files, inFile int
	w := &sitemapwalk.Walker{
		Client:  s.client,
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
		Delay:   opts.Delay,
		Follow: func(loc string) bool {
			u, err := url.Parse(loc)
			if err != nil || !sameHost(u.Host, base.Host) || !modelSitemapRe.MatchString(u.Path) {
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
	// Keyed by the URL sent, so the set shares its bytes with the caller's copy.
	seen := map[string]struct{}{}
	var refused int
	walkErr := w.Walk(ctx, indexURL, func(e sitemapwalk.Entry) error {
		creatorURL, ok := s.creatorFromLoc(e.Loc, base.Host)
		if !ok {
			if creatorURL != "" {
				refused++
				scraper.Debugf(2, "loyalfans: skipping %s: not a slug the scraper accepts", e.Loc)
			}
			return nil
		}
		inFile++
		if _, dup := seen[creatorURL]; dup {
			return nil
		}
		seen[creatorURL] = struct{}{}
		if !sendCreator(ctx, out, scraper.CreatorResult{URL: creatorURL}) {
			return ctx.Err()
		}
		return nil
	})
	scraper.Debugf(1, "loyalfans: %d creators from %d sitemap files (%d slugs the scraper does not accept skipped)", len(seen), files, refused)
	if ctx.Err() != nil {
		return
	}
	switch {
	case walkErr != nil:
		sendCreator(ctx, out, scraper.CreatorResult{Err: fmt.Errorf("loyalfans: creator list incomplete: %w", walkErr)})
	case files == 0:
		sendCreator(ctx, out, scraper.CreatorResult{Err: scraper.ParseError(indexURL, errors.New("sitemap index lists no models file"))})
	case len(seen) == 0:
		sendCreator(ctx, out, scraper.CreatorResult{Err: scraper.ParseError(indexURL, errors.New("model sitemaps list no creators"))})
	}
}

// creatorFromLoc turns a creator's profile <loc> into its profile URL. ok is
// false for the /store and /audio-store entries and other hosts (URL ""), and
// for a profile whose slug MatchesURL refuses (URL set, so it is counted).
func (s *Scraper) creatorFromLoc(loc, host string) (creatorURL string, ok bool) {
	u, err := url.Parse(loc)
	if err != nil || !sameHost(u.Host, host) {
		return "", false
	}
	m := creatorLocPathR.FindStringSubmatch(u.Path)
	if m == nil {
		return "", false
	}
	creatorURL = defaultBase + "/" + m[1]
	return creatorURL, s.MatchesURL(creatorURL)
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
