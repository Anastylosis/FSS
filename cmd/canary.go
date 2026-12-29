package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/scraper"
)

// canaryOpts is `fss check --canary`: scrape up to scenes scenes and keep
// nothing.
type canaryOpts struct {
	url    string
	scenes int
	// onScene, when set, is told how many scenes there are after each one.
	onScene func(n int)
}

type canaryResult struct {
	Requested      int           `json:"requested"`
	Scenes         int           `json:"scenes"`
	LimitReached   bool          `json:"limitReached"`
	Language       string        `json:"language,omitempty"`
	FillRates      fillRates     `json:"fillRates"`
	Failures       failureCounts `json:"failures"`
	ElapsedSeconds float64       `json:"elapsedSeconds"`
}

type fillRates struct {
	Title       float64 `json:"title"`
	Date        float64 `json:"date"`
	Performers  float64 `json:"performers"`
	Tags        float64 `json:"tags"`
	Duration    float64 `json:"duration"`
	Thumbnail   float64 `json:"thumbnail"`
	Description float64 `json:"description"`
	Price       float64 `json:"price"`
}

func fillRatesOf(c store.FieldCounts, n int) fillRates {
	if n == 0 {
		return fillRates{}
	}
	r := func(k int) float64 { return float64(k) / float64(n) }
	return fillRates{r(c.Title), r(c.Date), r(c.Performers), r(c.Tags), r(c.Duration), r(c.Thumbnail), r(c.Description), r(c.Price)}
}

// canaryCore runs the real scraper until it has o.scenes scenes, then cancels
// it. It opens no store, so it takes no lock and records no run.
func canaryCore(ctx context.Context, c *config.Config, o canaryOpts) (checkResult, error) {
	res := checkCore(o.url)
	if !res.Supported {
		if res.Retired != nil {
			return res, withCode(codeUnsupportedURL, fmt.Errorf("%s; fss no longer scrapes it", res.Retired))
		}
		return res, withCode(codeUnsupportedURL, fmt.Errorf("no scraper handles %s", res.URL))
	}
	if o.scenes < 1 {
		return res, withCode(codeInvalidArgs, fmt.Errorf("-n must be at least 1, got %d", o.scenes))
	}
	if c == nil {
		c = &config.Config{}
	}
	sc, err := scraper.ForURL(res.URL)
	if err != nil {
		return res, withCode(codeUnsupportedURL, err)
	}
	sites, err := canarySites(c)
	if err != nil {
		return res, withCode(codeConfig, err)
	}
	tgt := scrapeTarget{url: res.URL}
	lang, err := scraper.ResolveLanguage(sc, resolveTargetLanguage(tgt, sc.ID(), sites))
	if err != nil {
		return res, withCode(codeInvalidArgs, err)
	}
	opts := scraper.ListOpts{Workers: c.Workers, Delay: resolveTargetDelay(tgt, sc.ID(), sites),
		Cookie: sites.cookies[sc.ID()], Language: lang}

	cr := &canaryResult{Requested: o.scenes, Language: lang}
	res.Canary = cr
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	runCtx = scraper.WithPacer(runCtx, scraper.NewPacer(opts.Delay))
	start := time.Now()
	ch, err := sc.ListScenes(runCtx, res.URL, opts)
	if err != nil {
		return res, fmt.Errorf("starting scrape: %w", err)
	}
	var filled store.FieldCounts
	byKind := map[scraper.FailureKind]int{}
	var firstErr error
	for r := range ch {
		// After the cancel, errors are the cancellation's, not the site's.
		if cr.LimitReached || ctx.Err() != nil {
			continue
		}
		switch r.Kind {
		case scraper.KindError:
			byKind[scraper.Classify(r.Err)]++
			if firstErr == nil {
				firstErr = r.Err
			}
		case scraper.KindScene:
			if r.Err != nil {
				byKind[scraper.Classify(r.Err)]++
			}
			cr.Scenes++
			countFilled(&filled, r.Scene)
			if o.onScene != nil {
				o.onScene(cr.Scenes)
			}
			if cr.Scenes >= o.scenes {
				cr.LimitReached = true
				cancel()
			}
		}
	}
	cr.ElapsedSeconds = time.Since(start).Seconds()
	cr.FillRates = fillRatesOf(filled, cr.Scenes)
	cr.Failures = failuresOf(byKind)

	switch {
	case ctx.Err() != nil:
		return res, &exitError{code: ExitInterrupted, err: errors.New("interrupted")}
	case cr.Scenes > 0:
		return res, nil
	case firstErr != nil:
		return res, fmt.Errorf("canary collected no scenes: %w", firstErr)
	}
	return res, errors.New("canary collected no scenes")
}

func canarySites(c *config.Config) (siteSettings, error) {
	langs, err := mergeSiteLanguages(c.SiteLanguages, nil)
	if err != nil {
		return siteSettings{}, err
	}
	def, err := scraper.NormalizeLanguage(c.ContentLanguage)
	if err != nil {
		return siteSettings{}, fmt.Errorf("content language: %w", err)
	}
	return siteSettings{defaultDelay: time.Duration(c.Delay) * time.Millisecond, delays: c.SiteDelays,
		cookies: c.SiteCookies, defaultLanguage: def, languages: langs}, nil
}

func printCanary(w io.Writer, res checkResult) {
	cr := res.Canary
	_, _ = fmt.Fprintf(w, "Scraper:  %s\n", res.Scraper)
	why := "the listing ended first"
	if cr.LimitReached {
		why = "stopped at the limit"
	}
	elapsed := time.Duration(cr.ElapsedSeconds * float64(time.Second)).Round(time.Second)
	_, _ = fmt.Fprintf(w, "Canary:   %d of %d scenes (%s, %s elapsed)\n", cr.Scenes, cr.Requested, why, elapsed)
	if cr.Language != "" {
		_, _ = fmt.Fprintf(w, "Language: %s\n", cr.Language)
	}
	if cr.Scenes > 0 {
		_, _ = fmt.Fprintln(w, "Filled:")
		f := cr.FillRates
		for _, row := range []struct {
			name string
			rate float64
		}{{"title", f.Title}, {"date", f.Date}, {"performers", f.Performers}, {"tags", f.Tags},
			{"duration", f.Duration}, {"thumbnail", f.Thumbnail}, {"description", f.Description}, {"price", f.Price}} {
			_, _ = fmt.Fprintf(w, "  %-12s %3d%%\n", row.name, int(row.rate*100+0.5))
		}
	}
	fc := cr.Failures
	by := map[scraper.FailureKind]int{scraper.FailureTransport: fc.Transport, scraper.FailureParse: fc.Parse,
		scraper.FailureAbsent: fc.Absent, scraper.FailureUnknown: fc.Unknown}
	if n := fc.Transport + fc.Parse + fc.Absent + fc.Unknown; n > 0 {
		_, _ = fmt.Fprintf(w, "Failures: %d [%s]\n", n, summarizeFailures(by))
	} else {
		_, _ = fmt.Fprintln(w, "Failures: none")
	}
}
