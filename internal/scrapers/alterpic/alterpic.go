package alterpic

import (
	"context"

	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/internal/scrapers/mymemberutil"
	"github.com/Anastylosis/FSS/scraper"
)

var mm = mymemberutil.New(mymemberutil.SiteConfig{
	SiteID:     "alterpic",
	Domain:     "alterpic.com",
	StudioName: "Alterpic",
	KnownPerformers: map[string]bool{
		"anna rose":             true,
		"amarantha lablanche":   true,
		"maddix":                true,
		"elise graves":          true,
		"zara durose":           true,
		"mistress sandra":       true,
		"valentina fetish doll": true,
		"adreena winters":       true,
		"dirty mary":            true,
		"lady arrakis":          true,
	},
})

type Scraper struct {
	mm *mymemberutil.Scraper
}

func New() *Scraper { return &Scraper{mm: mm} }

var _ scraper.StudioScraper = (*Scraper)(nil)

func init() { scraper.Register(New()) }

func (s *Scraper) ID() string         { return mm.Config().SiteID }
func (s *Scraper) Patterns() []string { return []string{"alterpic.com", "fetishclinic.com"} }

var matchRe = lazyre.New(`^https?://(?:www\.)?(?:alterpic|fetishclinic)\.com(?:/|$)`)

func (s *Scraper) MatchesURL(u string) bool { return matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	go func() {
		defer close(out)
		s.mm.Run(ctx, studioURL, opts, out)
	}()
	return out, nil
}
