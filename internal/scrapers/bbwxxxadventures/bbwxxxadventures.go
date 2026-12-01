package bbwxxxadventures

import (
	"context"

	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/internal/scrapers/mymemberutil"
	"github.com/Anastylosis/FSS/scraper"
)

var mm = mymemberutil.New(mymemberutil.SiteConfig{
	SiteID:     "bbwxxxadventures",
	Domain:     "bbwxxxadventures.com",
	StudioName: "BBW XXX Adventures",
	KnownPerformers: map[string]bool{
		"big big cherry":    true,
		"silas stone":       true,
		"rizzi deluca":      true,
		"o'mya":             true,
		"alexis allure":     true,
		"kayla peach":       true,
		"danica denali":     true,
		"megan daw":         true,
		"peachie garcia":    true,
		"dahlia von knight": true,
		"sydney screams":    true,
		"dan ferrari":       true,
		"maria bose":        true,
		"sara star":         true,
		"luna storm":        true,
		"rose vixen":        true,
		"monique lustly":    true,
		"don prince":        true,
		"chelsea dagger":    true,
		"aurora rainbow":    true,
		"chad diamond":      true,
		"peter king":        true,
		"miss pink plush":   true,
		"mulan blossom":     true,
		"princess dandy":    true,
		"luna lark":         true,
		"peyton thomas":     true,
		"black dd mamba":    true,
		"sunflower fatty":   true,
		"missy deep":        true,
		"vivienne rose":     true,
		"stella carter":     true,
		"godiva":            true,
		"zeke nix":          true,
		"erin green":        true,
	},
})

type Scraper struct {
	mm *mymemberutil.Scraper
}

func New() *Scraper { return &Scraper{mm: mm} }

var _ scraper.StudioScraper = (*Scraper)(nil)

func init() { scraper.Register(New()) }

func (s *Scraper) ID() string         { return mm.Config().SiteID }
func (s *Scraper) Patterns() []string { return []string{"bbwxxxadventures.com"} }

var matchRe = lazyre.New(`^https?://(?:www\.)?bbwxxxadventures\.com(?:/|$)`)

func (s *Scraper) MatchesURL(u string) bool { return matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	go func() {
		defer close(out)
		s.mm.Run(ctx, studioURL, opts, out)
	}()
	return out, nil
}
