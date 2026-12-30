package cmd

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/works"
)

var catalogDatesCmd = &cobra.Command{
	Use:   "dates",
	Short: "Find library videos dated later than the earliest date a store gives",
	Long: `Find library videos dated later than the earliest date a store gives for the
same work, and videos without a date where a store has one.

It only reports, with each store's date as evidence, and changes nothing. A
difference of one day is left out unless --one-day is given, as stores differ in
their time zones. A date of only a year, or a year and a month, is compared as
far as it goes.`,
	Example: `  fss catalog dates --from-creator "Jane Roe"
  fss catalog dates --in stash --status no_date --limit 0`,
	Args: cobra.NoArgs,
	RunE: runCatalogDates,
}

func init() {
	catalogCmd.AddCommand(catalogDatesCmd)
	addCatalogFlags(catalogDatesCmd, "videos")
	addSceneScopeFlags(catalogDatesCmd)
	addWholeLibraryFlag(catalogDatesCmd)
	catalogDatesCmd.Flags().StringSlice("status", nil, "list only these: later or no_date (repeatable; the counts stay complete)")
	catalogDatesCmd.Flags().Bool("one-day", false, "also report a date that is one day late")
}

const (
	dateLater  = "later"
	dateAbsent = "no_date"
)

var dateStatuses = []string{dateLater, dateAbsent}

type catalogDatesOpts struct {
	catalogOpts
	status []string
	oneDay bool
}

type dateCounts struct {
	VideosRead int `json:"videosRead"`
	// Compared is how many videos are a work that a store dates.
	Compared int `json:"compared"`
	Later    int `json:"later"`
	NoDate   int `json:"noDate"`
	// OneDay counts videos one day late, reported only when asked for.
	OneDay int `json:"oneDay"`
	// Uncertain counts videos that may be a work and may not; they are not
	// compared. Unreadable counts dates that are none.
	Uncertain  int `json:"uncertain"`
	Unreadable int `json:"unreadable"`
}

type storeDate struct {
	Site string `json:"site"`
	URL  string `json:"url"`
	Date string `json:"date"`
	Gone bool   `json:"gone"`
}

type dateEntry struct {
	Status string `json:"status"`
	catalogVideo
	Work     string `json:"work"` // the work's title
	Earliest string `json:"earliest"`
	// DaysLate counts from the earliest date, or from the start of the year or
	// month when the video's date is only that.
	DaysLate int         `json:"daysLate,omitempty"`
	Dates    []storeDate `json:"dates"`
}

type catalogDatesResult struct {
	Library string         `json:"library"`
	Source  scenesSource   `json:"source"`
	Stores  []catalogStore `json:"stores"`
	Counts  dateCounts     `json:"counts"`
	Notices []string       `json:"notices"`
	pageJSON
	Videos []dateEntry `json:"videos"`
}

func catalogDatesCore(ctx context.Context, c *config.Config, o catalogDatesOpts) (*catalogDatesResult, error) {
	if err := o.check(); err != nil {
		return nil, err
	}
	if err := checkStatuses(o.status, dateStatuses); err != nil {
		return nil, err
	}
	sv, err := catalogServerFor(c, o.server)
	if err != nil {
		return nil, err
	}
	scope, err := loadCatalogScope(c, o.src)
	if err != nil {
		return nil, err
	}
	if err := connectTarget(ctx, sv.target, sv.unreachable, io.Discard); err != nil {
		return nil, interruptedOr(ctx, err)
	}
	lib, err := readLibrary(ctx, sv, scope, o.catalogOpts)
	if err != nil {
		return nil, err
	}

	res := &catalogDatesResult{Library: sv.name, Source: scope.src, Stores: scope.stores()}
	res.Notices = append([]string{}, storeNotices(res.Stores)...)
	res.Counts.VideosRead = len(lib.videos)
	var found []dateEntry
	for _, v := range lib.videos {
		l := scope.works.Link(workVideo(v))
		if l.Status == works.Uncertain {
			res.Counts.Uncertain++
		}
		if l.Status != works.Linked {
			continue
		}
		if e, ok := checkDate(v, &scope.works.Works[l.Works[0]], o.oneDay, &res.Counts); ok {
			e.catalogVideo = sv.video(v)
			e.By = l.By
			found = append(found, e)
		}
	}
	slices.SortStableFunc(found, func(a, b dateEntry) int {
		return cmp.Or(
			cmp.Compare(slices.Index(dateStatuses, a.Status), slices.Index(dateStatuses, b.Status)),
			cmp.Compare(b.DaysLate, a.DaysLate),
			cmp.Compare(a.Earliest, b.Earliest),
			cmp.Compare(a.Work, b.Work))
	})
	hits := found
	if len(o.status) > 0 {
		hits = slices.DeleteFunc(found, func(e dateEntry) bool { return !slices.Contains(o.status, e.Status) })
	}
	res.Videos, res.pageJSON = cutPage(hits, o.offset, o.limit)
	return res, nil
}

// checkDate compares a video's date with its work's, in whole UTC days. A
// partial date counts as the first day it can mean, so it is late only when
// every day it can mean is.
func checkDate(v targetScene, w *works.Work, oneDay bool, n *dateCounts) (dateEntry, bool) {
	listings, first := w.DatedBy(v.URLs)
	if first.IsZero() {
		return dateEntry{}, false
	}
	n.Compared++
	first = first.UTC().Truncate(24 * time.Hour)
	e := dateEntry{Work: w.Title, Earliest: dayOf(first), Dates: []storeDate{}}
	stored := strings.TrimSpace(v.Date)
	if stored == "" {
		n.NoDate++
		e.Status = dateAbsent
	} else {
		have, ok := parseTargetDate(stored, true)
		if !ok {
			n.Unreadable++
			return dateEntry{}, false
		}
		e.DaysLate = int(have.Sub(first) / (24 * time.Hour))
		if e.DaysLate == 1 {
			n.OneDay++
		}
		if e.DaysLate < 1 || e.DaysLate == 1 && !oneDay {
			return dateEntry{}, false
		}
		n.Later++
		e.Status = dateLater
	}
	for _, sc := range listings {
		if d := dayOf(sc.Date); d != "" {
			e.Dates = append(e.Dates, storeDate{Site: sc.SiteID, URL: sc.URL, Date: d, Gone: sc.DeletedAt != nil})
		}
	}
	slices.SortStableFunc(e.Dates, func(a, b storeDate) int { return cmp.Compare(a.Date, b.Date) })
	return e, true
}

func runCatalogDates(cmd *cobra.Command, _ []string) error {
	ctx, stop := signal.NotifyContext(cmdContext(cmd), os.Interrupt, syscall.SIGTERM)
	defer stop()
	o := catalogDatesOpts{catalogOpts: catalogOptsFrom(cmd)}
	o.status, _ = cmd.Flags().GetStringSlice("status")
	o.oneDay, _ = cmd.Flags().GetBool("one-day")
	res, err := catalogDatesCore(ctx, cfg, o)
	switch {
	case jsonMode(cmd) && err != nil:
		return emitJSON(cmd, nil, err)
	case jsonMode(cmd):
		return emitJSON(cmd, res, nil)
	case err != nil:
		return err
	}
	renderDates(os.Stdout, res)
	return nil
}

func renderDates(w io.Writer, res *catalogDatesResult) {
	renderNotices(w, res.Notices)
	c := res.Counts
	_, _ = fmt.Fprintf(w, "%s compared of %d read: %d dated too late, %d without a date\n", plural(c.Compared, "video"), c.VideosRead, c.Later, c.NoDate)
	if n := c.OneDay; n > 0 {
		_, _ = fmt.Fprintf(w, "%s one day late (listed with --one-day)\n", plural(n, "video"))
	}
	if n := c.Uncertain; n > 0 {
		_, _ = fmt.Fprintf(w, "%s not compared, as the match is uncertain\n", plural(n, "video"))
	}
	if n := c.Unreadable; n > 0 {
		_, _ = fmt.Fprintf(w, "%s with a date that cannot be read\n", plural(n, "video"))
	}
	for _, e := range res.Videos {
		have := e.Date
		if have == "" {
			have = "no date"
		}
		late := ""
		if e.DaysLate > 0 {
			late = fmt.Sprintf("  (%s late)", plural(e.DaysLate, "day"))
		}
		_, _ = fmt.Fprintf(w, "\n%s -> %s%s  %s\n  %s\n", have, e.Earliest, late, truncate(oneLine(e.name()), 100), e.URL)
		for _, d := range e.Dates {
			gone := ""
			if d.Gone {
				gone = "  (gone)"
			}
			_, _ = fmt.Fprintf(w, "  %s  %s: %s%s\n", d.Date, d.Site, d.URL, gone)
		}
	}
	renderPageEnd(w, res.pageJSON, "videos")
}
