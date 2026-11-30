package isinxxx

import (
	"context"

	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/internal/scrapers/mymemberutil"
	"github.com/Anastylosis/FSS/scraper"
)

var mm = mymemberutil.New(mymemberutil.SiteConfig{
	SiteID:     "isinxxx",
	Domain:     "isinxxx.com",
	StudioName: "iSinXXX",
	KnownPerformers: map[string]bool{
		"isin":            true,
		"kitty j":         true,
		"avery jane":      true,
		"richard mann":    true,
		"eddy jay":        true,
		"dillon cox":      true,
		"cali caleinte":   true,
		"vile vixen":      true,
		"penny archer":    true,
		"randy denmark":   true,
		"jovan jordan":    true,
		"leah lee":        true,
		"jackie ohh":      true,
		"rome major":      true,
		"aj fresh":        true,
		"rico rayes":      true,
		"indiana bones":   true,
		"abbie maley":     true,
		"rob piper":       true,
		"ray black":       true,
		"valentina nappi": true,
		"johnny king":     true,
		"rocco hardman":   true,
		"alex jones":      true,
		"sailor luna":     true,
		"scotty p":        true,
		"lola fae":        true,
		"lucky fae":       true,
		"bobby adore":     true,
		"nova flame":      true,
		"rebel rhyder":    true,
		"billy king":      true,
		"sarah lace":      true,
		"vicious vixen":   true,
		"tiffani madison": true,
		"kiki cli":        true,
		"alex mac":        true,
		"slim poke":       true,
		"fiji falzz":      true,
		"casi blu":        true,
		"ralph torres":    true,
		"tyla kelly":      true,
		"william strealy": true,
	},
})

type Scraper struct {
	mm *mymemberutil.Scraper
}

func New() *Scraper { return &Scraper{mm: mm} }

var _ scraper.StudioScraper = (*Scraper)(nil)

func init() { scraper.Register(New()) }

func (s *Scraper) ID() string         { return mm.Config().SiteID }
func (s *Scraper) Patterns() []string { return []string{"isinxxx.com"} }

var matchRe = lazyre.New(`^https?://(?:www\.)?isinxxx\.com(?:/|$)`)

func (s *Scraper) MatchesURL(u string) bool { return matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	go func() {
		defer close(out)
		s.mm.Run(ctx, studioURL, opts, out)
	}()
	return out, nil
}
