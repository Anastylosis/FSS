package yourvids

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/internal/scrapers/sitemapwalk"
	"github.com/Anastylosis/FSS/scraper"
)

var _ scraper.CreatorActivityLister = (*Scraper)(nil)

// videoSitemapRe matches the video sitemap files: sitemap-videos.xml, then
// -1, -2... at 10,000 entries each (13 files, about 42 MB, on 2026-12-08).
var videoSitemapRe = lazyre.New(`^/sitemap-videos(?:-\d+)?\.xml$`)

// activityTimeout covers one video sitemap file, about 17 MB: the scraper's
// 30 s client would cut it short on a slow link.
const activityTimeout = 5 * time.Minute

func (s *Scraper) activityClient() *http.Client {
	if s.sitemapClient != nil {
		return s.sitemapClient
	}
	return s.client
}

// ListCreatorActivity reads every video sitemap file and keeps, per creator
// named by <video:uploader info>, the newest <video:publication_date>.
func (s *Scraper) ListCreatorActivity(ctx context.Context, opts scraper.DirectoryOpts) (scraper.CreatorActivity, error) {
	var act scraper.CreatorActivity
	base, err := url.Parse(s.apiBase)
	if err != nil {
		return act, err
	}
	indexURL := s.apiBase + "/sitemap.xml"
	newest := map[string]time.Time{}
	undated := map[string]bool{}
	var files, inFile int
	w := &sitemapwalk.Walker{
		Client:  s.activityClient(),
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
		Delay:   opts.Delay,
		Follow: func(loc string) bool {
			u, err := url.Parse(loc)
			if err != nil || !sameHost(u.Host, base.Host) || !videoSitemapRe.MatchString(u.Path) {
				return false
			}
			files++
			return true
		},
		ChildDone: func(loc string) error {
			n := inFile
			inFile = 0
			if n == 0 {
				return scraper.ParseError(loc, errors.New("video sitemap file lists no video"))
			}
			return nil
		},
	}
	walkErr := w.Walk(ctx, indexURL, func(e sitemapwalk.Entry) error {
		inFile++
		act.Entries++
		named := false
		for _, v := range e.Videos {
			creator := creatorFromLoc(v.Uploader.Info, base.Host)
			if creator == "" {
				continue
			}
			named = true
			t, err := time.Parse(time.RFC3339, v.PublicationDate)
			if err != nil {
				undated[creator] = true
				continue
			}
			if t = t.UTC(); t.After(newest[creator]) {
				newest[creator] = t
			}
		}
		if !named {
			act.Unattributed++
		}
		return nil
	})
	act.Requests = 1 + files
	scraper.Debugf(1, "yourvids: video sitemap: %d entries in %d files, %d creators, %d without a creator, %d with an unreadable date",
		act.Entries, files, len(newest), act.Unattributed, len(undated))
	switch {
	case ctx.Err() != nil:
		return act, ctx.Err()
	case walkErr != nil:
		return act, fmt.Errorf("yourvids: video sitemap incomplete: %w", walkErr)
	case files == 0:
		return act, scraper.ParseError(indexURL, errors.New("sitemap index lists no sitemap-videos file"))
	case len(newest)+len(undated) == 0:
		return act, scraper.ParseError(indexURL, errors.New("video sitemaps name no creator"))
	}
	for c := range undated {
		delete(newest, c)
		act.Undated = append(act.Undated, c)
	}
	sort.Strings(act.Undated)
	act.Newest = newest
	return act, nil
}
