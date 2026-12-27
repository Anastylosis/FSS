package kylakeys

import (
	"context"

	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/internal/scrapers/mymemberutil"
	"github.com/Anastylosis/FSS/scraper"
)

var mm = mymemberutil.New(mymemberutil.SiteConfig{
	SiteID:     "kylakeys",
	Domain:     "kylakeys.com",
	StudioName: "Kyla Keys",
	KnownPerformers: map[string]bool{
		"9ine":               true,
		"ace hardz":          true,
		"aj fresh":           true,
		"amanda thickk":      true,
		"angel dark":         true,
		"autumn rain":        true,
		"ava alex":           true,
		"az pornstar":        true,
		"beverly snow":       true,
		"big danny":          true,
		"billie beaumont":    true,
		"boswell black":      true,
		"brendon queue":      true,
		"brother love":       true,
		"cassie cummings":    true,
		"chloe corrupt":      true,
		"chocolate beast":    true,
		"chris cardio":       true,
		"crystal peach":      true,
		"daisie bell":        true,
		"dana delvey":        true,
		"doc mcfuckins":      true,
		"dusti bunni":        true,
		"eddie jaye":         true,
		"electra rayne":      true,
		"eric dikkersun":     true,
		"evangeline":         true,
		"finny":              true,
		"fit jewels":         true,
		"fxxk buck":          true,
		"goldie blair":       true,
		"haven rose":         true,
		"heath austin":       true,
		"jack blaque":        true,
		"jackie knight":      true,
		"jada kai":           true,
		"jamie foster":       true,
		"jasmine rose":       true,
		"jaxson briggs":      true,
		"jess awesome":       true,
		"jessica lust":       true,
		"johny king":         true,
		"josh rivers":        true,
		"juan loco":          true,
		"julie ginger":       true,
		"jupiter jetson":     true,
		"justan nicecock":    true,
		"justice":            true,
		"kaiia eve":          true,
		"karen fisher":       true,
		"kayla paige":        true,
		"kitt jones":         true,
		"krystal davis":      true,
		"kyla keys":          true,
		"kylie deville":      true,
		"lady lorreign":      true,
		"lala tada":          true,
		"luna sapphire":      true,
		"mac gee":            true,
		"marcus london":      true,
		"marie fox":          true,
		"michael diamond":    true,
		"mikaela witwicky":   true,
		"miles long":         true,
		"mitch":              true,
		"mysecretlifepov":    true,
		"nacho vegas":        true,
		"nikki sequioa":      true,
		"nikki sweet":        true,
		"nikki zee":          true,
		"oliver faze":        true,
		"payton hall":        true,
		"puerto rock":        true,
		"puma swede":         true,
		"randy denmark":      true,
		"rex ryder":          true,
		"ria bentley":        true,
		"richard mann":       true,
		"rico reyes":         true,
		"rod rodcock":        true,
		"rosalyn sphinx":     true,
		"rowan void":         true,
		"roxxie moth":        true,
		"sarah alexis":       true,
		"sean michaels":      true,
		"shaundam":           true,
		"silas stone":        true,
		"sofie marie":        true,
		"sophie ladder":      true,
		"spike irons":        true,
		"stella cloud":       true,
		"striker pov":        true,
		"summer hart":        true,
		"taylor nicole":      true,
		"texas patti":        true,
		"the lucky one":      true,
		"tokyo leigh":        true,
		"tyler faith":        true,
		"valentina bellucci": true,
		"vic lowrey":         true,
		"viera may":          true,
		"vince bellucci":     true,
		"vince may":          true,
		"vinnie o'neill":     true,
		"vr hotwife":         true,
		"wade wolf":          true,
		"will tile":          true,
		"xena amor":          true,
	},
})

type Scraper struct {
	mm *mymemberutil.Scraper
}

func New() *Scraper { return &Scraper{mm: mm} }

var _ scraper.StudioScraper = (*Scraper)(nil)

func init() { scraper.Register(New()) }

func (s *Scraper) ID() string         { return mm.Config().SiteID }
func (s *Scraper) Patterns() []string { return []string{"kylakeys.com"} }

var matchRe = lazyre.New(`^https?://(?:www\.)?kylakeys\.com(?:/|$)`)

func (s *Scraper) MatchesURL(u string) bool { return matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	go func() {
		defer close(out)
		s.mm.Run(ctx, studioURL, opts, out)
	}()
	return out, nil
}
