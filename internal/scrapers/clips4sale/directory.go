package clips4sale

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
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
	rootRe          = lazyre.New(`(?i)^(?:https?://)?(?:www\.)?clips4sale\.com/?$`)
	studioSitemapRe = lazyre.New(`^/sitemap_studios\d+\.xml$`)
	clipSitemapRe   = lazyre.New(`^/sitemap_clips\d+\.xml$`)
	studioLocRe     = lazyre.New(`^/studio/(\d+)(?:/([^/]*))?$`)
	clipLocRe       = lazyre.New(`^/studio/(\d+)/\d+/`)
)

// clipFileLogPeriod is how many clip sitemaps pass between progress lines.
const clipFileLogPeriod = 50

// MatchesRootURL accepts the site's home page only; MatchesURL never does.
func (s *Scraper) MatchesRootURL(u string) bool { return rootRe.MatchString(strings.TrimSpace(u)) }

// SuggestedDelay implements scraper.CreatorDirectory.
func (s *Scraper) SuggestedDelay() time.Duration { return SuggestedDelay }

// ListCreators lists the union of two sources: the studio sitemaps (about a
// quarter of the studios, with slugs) and the studio IDs named by the clip
// sitemaps (the rest, ID only). At today's size that is 545 requests.
func (s *Scraper) ListCreators(ctx context.Context, opts scraper.DirectoryOpts) (<-chan scraper.CreatorResult, error) {
	out := make(chan scraper.CreatorResult)
	go func() {
		defer close(out)
		defer func() {
			if r := recover(); r != nil {
				sendCreator(ctx, out, scraper.CreatorResult{Err: fmt.Errorf("clips4sale: creator listing panicked: %v", r)})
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
	var studioFiles, inFile int
	var clipFiles []string
	queued := map[string]bool{}
	w := &sitemapwalk.Walker{
		Client:  s.client,
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
		Delay:   opts.Delay,
		Follow: func(loc string) bool {
			u, err := url.Parse(loc)
			if err != nil || !sameHost(u.Host, base.Host) {
				return false
			}
			switch {
			case studioSitemapRe.MatchString(u.Path):
				studioFiles++
				return true
			case clipSitemapRe.MatchString(u.Path) && !queued[loc]:
				queued[loc] = true
				clipFiles = append(clipFiles, loc)
			}
			return false
		},
		// Entries read, not new studios: a clip file may name only known ones.
		ChildDone: func(loc string) error {
			n := inFile
			inFile = 0
			if n == 0 {
				return emptyFile(loc)
			}
			return nil
		},
	}
	// Studio IDs are a few hundred thousand at most; nothing else is kept.
	seen := map[int]struct{}{}
	emit := func(id int, creatorURL string) error {
		if _, dup := seen[id]; dup {
			return nil
		}
		seen[id] = struct{}{}
		if !sendCreator(ctx, out, scraper.CreatorResult{URL: creatorURL}) {
			return ctx.Err()
		}
		return nil
	}

	// The studio sitemaps are read first whatever the index order, so the
	// studios known with a slug are emitted in that form.
	var errs []error
	var skipped int
	if err := w.Walk(ctx, indexURL, func(e sitemapwalk.Entry) error {
		id, creatorURL := s.studioFromLoc(e.Loc, base.Host)
		if creatorURL == "" {
			skipped++
			return nil
		}
		inFile++
		return emit(id, creatorURL)
	}); err != nil {
		errs = append(errs, err)
	}
	fromStudioSitemaps := len(seen)
	if ctx.Err() != nil {
		return
	}

	for i, f := range clipFiles {
		inFile = 0
		err := w.Walk(ctx, f, func(e sitemapwalk.Entry) error {
			id := studioFromClipLoc(e.Loc, base.Host)
			if id < 0 {
				return nil
			}
			inFile++
			return emit(id, bareStudioURL(id))
		})
		if ctx.Err() != nil {
			return
		}
		if err == nil && inFile == 0 {
			err = emptyFile(f)
		}
		if err != nil {
			errs = append(errs, err)
		}
		if (i+1)%clipFileLogPeriod == 0 {
			scraper.Debugf(1, "clips4sale: read %d of %d clip sitemaps, %d studios so far", i+1, len(clipFiles), len(seen))
		}
	}
	scraper.Debugf(1, "clips4sale: %d studios from %d studio sitemaps (%d entries skipped), %d more from %d clip sitemaps",
		fromStudioSitemaps, studioFiles, skipped, len(seen)-fromStudioSitemaps, len(clipFiles))

	switch {
	case len(errs) > 0:
		sendCreator(ctx, out, scraper.CreatorResult{Err: fmt.Errorf("clips4sale: creator list incomplete: %w", errors.Join(errs...))})
	case studioFiles == 0:
		sendCreator(ctx, out, scraper.CreatorResult{Err: scraper.ParseError(indexURL, errors.New("sitemap index lists no sitemap_studios file"))})
	case len(clipFiles) == 0:
		sendCreator(ctx, out, scraper.CreatorResult{Err: scraper.ParseError(indexURL, errors.New("sitemap index lists no sitemap_clips file"))})
	case len(seen) == 0:
		sendCreator(ctx, out, scraper.CreatorResult{Err: scraper.ParseError(indexURL, errors.New("sitemaps list no studios"))})
	}
}

// studioFromLoc reads a studio sitemap <loc>. The locale copies (/de/studio/...)
// do not match. A slug MatchesURL rejects (all digits, or absent) leaves the
// bare form, which the site redirects to the slugged one.
func (s *Scraper) studioFromLoc(loc, host string) (int, string) {
	u, err := url.Parse(loc)
	if err != nil || !sameHost(u.Host, host) {
		return -1, ""
	}
	m := studioLocRe.FindStringSubmatch(u.EscapedPath())
	if m == nil {
		return -1, ""
	}
	id, err := strconv.Atoi(m[1])
	if err != nil {
		return -1, ""
	}
	if m[2] != "" {
		if slugged := bareStudioURL(id) + "/" + m[2]; s.MatchesURL(slugged) {
			return id, slugged
		}
	}
	return id, bareStudioURL(id)
}

// studioFromClipLoc returns the studio ID of a clip URL
// (/studio/{id}/{clipId}/{slug}), or -1.
func studioFromClipLoc(loc, host string) int {
	u, err := url.Parse(loc)
	if err != nil || !sameHost(u.Host, host) {
		return -1
	}
	m := clipLocRe.FindStringSubmatch(u.EscapedPath())
	if m == nil {
		return -1
	}
	id, err := strconv.Atoi(m[1])
	if err != nil {
		return -1
	}
	return id
}

func bareStudioURL(id int) string {
	return "https://www.clips4sale.com/studio/" + strconv.Itoa(id)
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
