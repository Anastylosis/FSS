package cmd

import (
	"context"
	"io"
	"slices"
	"sync"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/scraper"
)

const jobKindScrape = "scrape"

// scrapeJobNames is how many of the call's URLs and creators a job repeats, to
// tell jobs apart.
const scrapeJobNames = 5

type scrapeJobResult struct {
	URLs          []string             `json:"urls,omitempty" jsonschema:"the first 5 URLs the call named"`
	Creators      []string             `json:"creators,omitempty" jsonschema:"the first 5 creators the call named"`
	TargetsTotal  int                  `json:"targetsTotal" jsonschema:"studios this job scrapes"`
	TargetsDone   int                  `json:"targetsDone" jsonschema:"studios finished so far, whatever their status, skipped ones included"`
	ScenesSaved   int                  `json:"scenesSaved" jsonschema:"scenes stored for the finished studios, older ones included"`
	CurrentTarget *scrapeJobCurrent    `json:"currentTarget,omitempty"`
	Summary       *scrapeSummaryResult `json:"summary,omitempty"`
	Targets       []scrapeTargetResult `json:"targets,omitzero" jsonschema:"one page of the finished studios"`
}

type scrapeJobCurrent struct {
	URL           string `json:"url"`
	ScenesFetched int    `json:"scenesFetched" jsonschema:"not saved yet: a studio is saved when it is finished or stopped"`
	ScenesTotal   int    `json:"scenesTotal,omitempty" jsonschema:"as the site reports it; absent when it does not"`
}

// scrapeJob collects what a scrape reports while it runs.
type scrapeJob struct {
	urls, creators []string
	total          int

	mu      sync.Mutex
	targets []scrapeTargetResult
	saved   int
	current *scrapeJobCurrent
	summary *scrapeSummaryResult
}

func (d *scrapeJob) emit(_ string, _ bool, result any, _ *jsonError) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch r := result.(type) {
	case scrapeStartResult:
		d.current = &scrapeJobCurrent{URL: r.URL}
	case scrapeTotalResult:
		if d.current != nil {
			d.current.ScenesTotal = r.Total
		}
	case scrapeProgressResult:
		if d.current != nil {
			d.current.ScenesFetched = r.Scenes
		}
	case scrapeTargetResult:
		d.current = nil
		d.targets = append(d.targets, r)
		d.saved += r.ScenesSaved
	}
}

func (d *scrapeJob) fill(s *jobStatus, page *pageInput) pageJSON {
	d.mu.Lock()
	defer d.mu.Unlock()
	res := &scrapeJobResult{
		URLs: d.urls, Creators: d.creators,
		TargetsTotal: d.total, TargetsDone: len(d.targets), ScenesSaved: d.saved, Summary: d.summary,
	}
	if d.current != nil && s.EndedAt == "" {
		c := *d.current
		res.CurrentTarget = &c
	}
	s.Scrape = res
	if page == nil {
		return pageJSON{}
	}
	var p pageJSON
	res.Targets, p = pageEntries(d.targets, nil, nil, page.Offset, page.Limit)
	return p
}

// startScrapeJob checks everything that needs no network, so a wrong call fails
// here, and leaves the scrape itself to a job.
func startScrapeJob(ctx context.Context, c *config.Config, r *jobRegistry, in scrapeInput) (*jobStatus, error) {
	o := scrapeToolOpts(in)
	d := &scrapeJob{urls: firstOf(in.URLs, scrapeJobNames), creators: firstOf(in.Creators, scrapeJobNames)}
	check := o
	check.stderr = io.Discard // the run itself repeats these warnings
	check.checkOnly = func(targets []scrapeTarget, sites siteSettings) error {
		d.total = len(targets)
		return checkScrapeTargets(targets, sites)
	}
	if _, err := scrapeCore(ctx, c, check); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, &exitError{code: ExitInterrupted, err: err}
	}
	o.progress = true
	o.emit = d.emit
	return r.start(jobKindScrape, d, func(ctx context.Context) error {
		sum, err := scrapeCore(ctx, c, o)
		d.mu.Lock()
		d.summary = &sum
		d.mu.Unlock()
		return explainRefusal(in.mode, sum, err)
	})
}

// checkScrapeTargets fails for any URL the call named that cannot be scraped.
// A creator's stores fail it only together: one closed store must not keep the
// others from being scraped.
func checkScrapeTargets(targets []scrapeTarget, sites siteSettings) error {
	var first error
	usable := false
	for _, t := range targets {
		sc, err := scraperForTarget(t.url)
		if err == nil {
			_, err = scraper.ResolveLanguage(sc, resolveTargetLanguage(t, sc.ID(), sites))
		}
		switch {
		case err == nil:
			usable = true
		case t.creator == "":
			return err
		case first == nil:
			first = err
		}
	}
	if usable {
		return nil
	}
	return first
}

func firstOf(list []string, n int) []string {
	return slices.Clone(list[:min(len(list), n)])
}
