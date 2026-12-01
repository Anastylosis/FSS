package sexover50

import (
	"context"

	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/internal/scrapers/mymemberutil"
	"github.com/Anastylosis/FSS/scraper"
)

var mm = mymemberutil.New(mymemberutil.SiteConfig{
	SiteID:     "sexover50",
	Domain:     "sexover50.com",
	StudioName: "Sex Over 50",
	KnownPerformers: map[string]bool{
		"autumn cooper":     true,
		"camilla creampie":  true,
		"anna lynx":         true,
		"blake duvet":       true,
		"silas stone":       true,
		"anna kovachenko":   true,
		"mr creampie":       true,
		"lily kink":         true,
		"sexy marghot":      true,
		"nicole dupapillon": true,
		"miss sexy saigon":  true,
		"pink infanity":     true,
		"laith larson":      true,
	},
})

type Scraper struct {
	mm *mymemberutil.Scraper
}

func New() *Scraper { return &Scraper{mm: mm} }

var _ scraper.StudioScraper = (*Scraper)(nil)

func init() { scraper.Register(New()) }

func (s *Scraper) ID() string         { return mm.Config().SiteID }
func (s *Scraper) Patterns() []string { return []string{"sexover50.com"} }

var matchRe = lazyre.New(`^https?://(?:www\.)?sexover50\.com(?:/|$)`)

func (s *Scraper) MatchesURL(u string) bool { return matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	go func() {
		defer close(out)
		s.mm.Run(ctx, studioURL, opts, out)
	}()
	return out, nil
}
