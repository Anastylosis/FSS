package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/works"
	"github.com/Anastylosis/FSS/models"
)

var catalogGapsCmd = &cobra.Command{
	Use:   "gaps",
	Short: "List what a studio, performer or creator published that your library lacks",
	Long: `List what a studio, performer or creator published that your library lacks.

Choose whose catalogue with --from-studio, --from-performer or --from-creator.
Each work is counted once, whatever number of stores list it, as owned, missing
(a store still lists it), gone (not in the library, and every store marked it as
removed) or uncertain. Videos of the library that fit no known listing are
local_only.

The answer is only as good as the scraped catalogue: the result says when each
store was last scraped.`,
	Example: `  fss catalog gaps --from-creator "Jane Roe"
  fss catalog gaps --from-studio "Example Studio" --in cove --bucket missing --limit 0
  fss catalog gaps --from-performer "Jane Roe" --not-linked --format json`,
	Args: cobra.NoArgs,
	RunE: runCatalogGaps,
}

func init() {
	catalogCmd.AddCommand(catalogGapsCmd)
	addCatalogFlags(catalogGapsCmd, "entries")
	addSceneScopeFlags(catalogGapsCmd)
	addWholeLibraryFlag(catalogGapsCmd)
	catalogGapsCmd.Flags().StringSlice("bucket", nil, "list only these: missing, gone, uncertain, local_only or owned (repeatable; the counts stay complete)")
	catalogGapsCmd.Flags().Bool("not-linked", false, "list only owned works whose videos have no metadata server entry")
}

const (
	bucketMissing   = "missing"
	bucketGone      = "gone"
	bucketUncertain = "uncertain"
	bucketLocalOnly = "local_only"
	bucketOwned     = "owned"
)

// gapBuckets is every bucket, in the order entries are listed.
var gapBuckets = []string{bucketMissing, bucketGone, bucketUncertain, bucketLocalOnly, bucketOwned}

// Reasons for an uncertain work beside those of internal/works.
const (
	reasonSameTitle   = "same_title"
	reasonHiddenTitle = "hidden_title"
	reasonCommonTitle = "common_title"
	reasonTitleInside = "title_inside"
)

type catalogGapsOpts struct {
	catalogOpts
	buckets   []string
	notLinked bool
}

type catalogCounts struct {
	Works int `json:"works"`
	Owned int `json:"owned"`
	// OwnedNotLinked is the part of Owned without a metadata server entry.
	OwnedNotLinked int `json:"ownedNotLinked"`
	Missing        int `json:"missing"`
	Gone           int `json:"gone"`
	Uncertain      int `json:"uncertain"`
	// LocalOnly is null when it was not computed: see noLocalOnly.
	LocalOnly *int `json:"localOnly"`
	// VideosRead is how many library videos were compared, UncertainVideos how
	// many of them may be a work and may not.
	VideosRead      int `json:"videosRead"`
	UncertainVideos int `json:"uncertainVideos"`
	// NotVideo counts listings left out because they are audio or files.
	NotVideo int `json:"notVideo"`
}

type catalogListing struct {
	Site     string   `json:"site"`
	Store    string   `json:"store"`
	URL      string   `json:"url"`
	Date     string   `json:"date,omitempty"`
	Price    *float64 `json:"price,omitempty"`
	Currency string   `json:"currency,omitempty"`
	Gone     bool     `json:"gone"`
}

type catalogVideo struct {
	ID       string  `json:"id"`
	Title    string  `json:"title,omitempty"`
	File     string  `json:"file,omitempty"`
	URL      string  `json:"url"`
	Date     string  `json:"date,omitempty"`
	Duration float64 `json:"duration,omitempty"`
	Linked   bool    `json:"linked"` // to a metadata server
	By       string  `json:"matchedBy,omitempty"`
	Reason   string  `json:"reason,omitempty"`

	nameKeys []string // its title and file, as works.NameKey
	names    []string // its people and studio, as works.PeopleKeys
}

// catalogEntry is a work or, in local_only, a library video.
type catalogEntry struct {
	Bucket   string           `json:"bucket"`
	Title    string           `json:"title"`
	Date     string           `json:"date,omitempty"`
	Duration int              `json:"duration,omitempty"`
	Reason   string           `json:"reason,omitempty"`
	Listings []catalogListing `json:"listings,omitempty"`
	Videos   []catalogVideo   `json:"videos,omitempty"`
	// Candidates are videos that may be the work, and may not.
	Candidates []catalogVideo `json:"candidates,omitempty"`
	// MoreVideos and MoreCandidates count what the two lists leave out.
	MoreVideos     int `json:"moreVideos,omitempty"`
	MoreCandidates int `json:"moreCandidates,omitempty"`
}

func (e catalogEntry) linked() bool {
	return slices.ContainsFunc(e.Videos, func(v catalogVideo) bool { return v.Linked })
}

type catalogGapsResult struct {
	Library string         `json:"library"`
	Source  scenesSource   `json:"source"`
	Stores  []catalogStore `json:"stores"`
	Counts  catalogCounts  `json:"counts"`
	// NoLocalOnly says why local_only was not computed, when it was not.
	NoLocalOnly string   `json:"noLocalOnly,omitempty"`
	Notices     []string `json:"notices"`
	pageJSON
	Entries []catalogEntry `json:"entries"`
}

// entryVideos caps the videos listed with one work.
const entryVideos = 20

func catalogGapsCore(ctx context.Context, c *config.Config, o catalogGapsOpts) (*catalogGapsResult, error) {
	if err := o.check(); err != nil {
		return nil, err
	}
	for _, b := range o.buckets {
		if !slices.Contains(gapBuckets, b) {
			return nil, withCode(codeInvalidArgs, fmt.Errorf("unknown bucket %q (valid: %s)", b, strings.Join(gapBuckets, ", ")))
		}
	}
	if o.notLinked && len(o.buckets) > 0 && !slices.Equal(o.buckets, []string{bucketOwned}) {
		return nil, withCode(codeInvalidArgs, errors.New("not-linked lists owned works only: leave the bucket out"))
	}
	if len(o.src.studios)+len(o.src.performers)+len(o.src.creators) == 0 {
		return nil, withCode(codeInvalidArgs, errors.New("choose whose catalogue: --from-studio, --from-performer or --from-creator (from_studio, from_performer or from_creator)"))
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

	res := &catalogGapsResult{Library: sv.name, Source: scope.src, Stores: scope.stores()}
	entries := gapEntries(sv, scope.works, lib, res)
	res.Notices = append([]string{}, storeNotices(res.Stores)...)
	if n := lib.notice(sv.target.Noun()); n != "" && res.Counts.Missing+res.Counts.Gone > 0 {
		res.Notices = append(res.Notices, n)
	}
	if lib.inScope == nil {
		res.NoLocalOnly = lib.notInScope
	}

	hits := entries[:0:0]
	for _, e := range entries {
		if len(o.buckets) > 0 && !slices.Contains(o.buckets, e.Bucket) || o.notLinked && (e.Bucket != bucketOwned || e.linked()) {
			continue
		}
		hits = append(hits, e)
	}
	res.Entries, res.pageJSON = cutPage(hits, o.offset, o.limit)
	return res, nil
}

// cutPage cuts one page of a list; limit 0 is all of it.
func cutPage[T any](list []T, offset, limit int) ([]T, pageJSON) {
	n := limit
	if n == 0 {
		n = len(list)
	}
	from, to := pageBounds(len(list), offset, n)
	return append([]T{}, list[from:to]...), newPage(len(list), offset, limit, to-from)
}

// gapEntries sorts every work, and the scope's videos without one, into the
// buckets and counts them.
func gapEntries(sv catalogServer, cat *works.Catalogue, lib *library, res *catalogGapsResult) []catalogEntry {
	owned, maybe := make([][]catalogVideo, len(cat.Works)), make([][]catalogVideo, len(cat.Works))
	moreMaybe := make([]int, len(cat.Works))
	var loose []catalogVideo // videos not known to be any work
	var entries []catalogEntry
	if lib.inScope != nil {
		res.Counts.LocalOnly = new(int)
	}
	for _, v := range lib.videos {
		l := cat.Link(workVideo(v))
		cv := sv.video(v)
		cv.By, cv.Reason = l.By, l.Reason
		switch l.Status {
		case works.Linked:
			owned[l.Works[0]] = append(owned[l.Works[0]], cv)
			continue
		case works.Uncertain:
			res.Counts.UncertainVideos++
			for _, w := range l.Works {
				if len(maybe[w]) < entryVideos {
					maybe[w] = append(maybe[w], cv)
				} else {
					moreMaybe[w]++
				}
			}
		default:
			if lib.inScope != nil && lib.inScope(v) {
				*res.Counts.LocalOnly++
				entries = append(entries, catalogEntry{Bucket: bucketLocalOnly, Title: cv.name(), Date: v.Date, Duration: int(cv.Duration), Videos: []catalogVideo{cv}})
			}
		}
		cv.nameKeys = []string{works.NameKey(cv.Title), works.NameKey(cv.File)}
		cv.names = works.PeopleKeys(workVideo(v).Names)
		loose = append(loose, cv)
	}
	slices.SortStableFunc(loose, func(a, b catalogVideo) int { return cmp.Compare(a.Duration, b.Duration) })

	for w := range cat.Works {
		work := &cat.Works[w]
		e := catalogEntry{Title: work.Title, Date: dayOf(work.Date), Duration: work.Duration, Listings: listingsOf(work)}
		e.Candidates, e.MoreCandidates = maybe[w], moreMaybe[w]
		switch {
		case len(owned[w]) > 0:
			e.Bucket = bucketOwned
			e.Videos = owned[w]
			res.Counts.Owned++
			if !e.linked() {
				res.Counts.OwnedNotLinked++
			}
			if n := len(e.Videos) - entryVideos; n > 0 {
				// The linked one stays in, as the entry is judged by it.
				slices.SortStableFunc(e.Videos, func(a, b catalogVideo) int { return cmp.Compare(btoi(b.Linked), btoi(a.Linked)) })
				e.Videos, e.MoreVideos = e.Videos[:entryVideos], n
			}
		case len(e.Candidates) > 0:
			e.Bucket, e.Reason = bucketUncertain, e.Candidates[0].Reason
		default:
			e.Reason, e.Candidates = doubt(cat, w, owned, loose)
			switch {
			case e.Reason != "":
				e.Bucket = bucketUncertain
			case work.Gone():
				e.Bucket = bucketGone
			default:
				e.Bucket = bucketMissing
			}
		}
		switch e.Bucket {
		case bucketUncertain:
			res.Counts.Uncertain++
		case bucketGone:
			res.Counts.Gone++
		case bucketMissing:
			res.Counts.Missing++
		}
		entries = append(entries, e)
	}
	res.Counts.Works, res.Counts.NotVideo, res.Counts.VideosRead = len(cat.Works), cat.NotVideo, len(lib.videos)

	slices.SortStableFunc(entries, func(a, b catalogEntry) int {
		return cmp.Or(
			cmp.Compare(slices.Index(gapBuckets, a.Bucket), slices.Index(gapBuckets, b.Bucket)),
			cmp.Compare(b.Date, a.Date),
			cmp.Compare(a.Title, b.Title))
	})
	return entries
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// doubt says why a work that no video claims can still be in the library, with
// the videos it could be.
func doubt(cat *works.Catalogue, w int, owned [][]catalogVideo, loose []catalogVideo) (string, []catalogVideo) {
	work := &cat.Works[w]
	if work.Hidden || work.Common {
		reason := reasonHiddenTitle
		if work.Common {
			reason = reasonCommonTitle
		}
		if fit := fitting(work, loose, func(v catalogVideo) bool { return work.MayBe(v.Duration) && cat.SamePeople(w, v.names) }); len(fit) > 0 {
			return reason, fit
		}
		return "", nil
	}
	for _, o := range cat.Unsure(w) {
		if len(owned[o]) > 0 {
			return reasonSameTitle, owned[o][:min(len(owned[o]), entryVideos)]
		}
	}
	for _, o := range cat.Alike(w) {
		if len(owned[o]) > 0 {
			return works.SimilarTitle, owned[o][:min(len(owned[o]), entryVideos)]
		}
	}
	if fit := fitting(work, loose, func(v catalogVideo) bool { return work.NamedIn(v.nameKeys, v.Duration) }); len(fit) > 0 {
		return reasonTitleInside, fit
	}
	return "", nil
}

// fitting returns the videos that fit says may be the work, closest in length
// first and those of unknown length last. loose is sorted by length.
func fitting(work *works.Work, loose []catalogVideo, fit func(catalogVideo) bool) []catalogVideo {
	var out []catalogVideo
	take := func(v catalogVideo) {
		if fit(v) {
			v.By, v.Reason = "", ""
			out = append(out, v)
		}
	}
	search := func(seconds float64) int {
		n, _ := slices.BinarySearchFunc(loose, seconds, func(v catalogVideo, d float64) int { return cmp.Compare(v.Duration, d) })
		return n
	}
	first := search(1e-9) // of a known length
	low, high, ok := work.Window()
	if !ok {
		low, high = 0, math.Inf(1)
	}
	want := float64(work.Duration)
	up := max(search(want), first)
	down := up - 1
walk:
	for len(out) < entryVideos {
		canUp, canDown := up < len(loose) && loose[up].Duration <= high, down >= first && loose[down].Duration >= low
		switch {
		case canUp && (!canDown || loose[up].Duration-want <= want-loose[down].Duration):
			take(loose[up])
			up++
		case canDown:
			take(loose[down])
			down--
		default:
			break walk
		}
	}
	for _, v := range loose[:first] {
		if len(out) == entryVideos {
			break
		}
		take(v)
	}
	return out
}

func (s catalogServer) video(v targetScene) catalogVideo {
	out := catalogVideo{ID: v.ID, Title: v.Title, File: stashFilename(v), Date: v.Date, URL: s.videoURL(v.ID), Linked: v.HasExternalID}
	if f := v.PrimaryFile(); f != nil && !v.IsClip {
		out.Duration = f.Duration
	}
	return out
}

func (v catalogVideo) name() string {
	if v.Title != "" {
		return v.Title
	}
	return v.File
}

func listingsOf(w *works.Work) []catalogListing {
	out := make([]catalogListing, len(w.Listings))
	for i, sc := range w.Listings {
		out[i] = newCatalogListing(sc)
	}
	return out
}

func newCatalogListing(sc models.Scene) catalogListing {
	l := catalogListing{Site: sc.SiteID, Store: sc.StudioURL, URL: sc.URL, Date: dayOf(sc.Date), Gone: sc.DeletedAt != nil}
	if p, ok := currentPrice(sc); ok {
		l.Price, l.Currency = &p, currentCurrency(sc)
	}
	return l
}

func catalogGapsOptsFrom(cmd *cobra.Command) catalogGapsOpts {
	o := catalogGapsOpts{catalogOpts: catalogOptsFrom(cmd)}
	o.buckets, _ = cmd.Flags().GetStringSlice("bucket")
	o.notLinked, _ = cmd.Flags().GetBool("not-linked")
	return o
}

func runCatalogGaps(cmd *cobra.Command, _ []string) error {
	ctx, stop := signal.NotifyContext(cmdContext(cmd), os.Interrupt, syscall.SIGTERM)
	defer stop()
	res, err := catalogGapsCore(ctx, cfg, catalogGapsOptsFrom(cmd))
	switch {
	case jsonMode(cmd) && err != nil:
		return emitJSON(cmd, nil, err)
	case jsonMode(cmd):
		return emitJSON(cmd, res, nil)
	case err != nil:
		return err
	}
	renderGaps(os.Stdout, res)
	return nil
}

func renderStores(w io.Writer, stores []catalogStore) {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "Store\tListings\tGone\tLast scraped\tState")
	for _, s := range stores {
		last := "-"
		if s.LastScraped != nil {
			last = s.LastScraped.Format("2006-01-02")
		}
		_, _ = fmt.Fprintf(tw, "%s\t%d\t%d\t%s\t%s\n", s.URL, s.Listings, s.Gone, last, strings.ReplaceAll(s.Status, "_", " "))
	}
	_ = tw.Flush()
	_, _ = fmt.Fprintln(w)
}

func renderNotices(w io.Writer, notices []string) {
	for _, n := range notices {
		_, _ = fmt.Fprintln(w, "[notice] "+n)
	}
	if len(notices) > 0 {
		_, _ = fmt.Fprintln(w)
	}
}

func renderGaps(w io.Writer, res *catalogGapsResult) {
	renderStores(w, res.Stores)
	renderNotices(w, res.Notices)
	c := res.Counts
	local := "not computed: " + res.NoLocalOnly
	if c.LocalOnly != nil {
		local = fmt.Sprint(*c.LocalOnly)
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintf(tw, "Works\t%d\n", c.Works)
	_, _ = fmt.Fprintf(tw, "  owned\t%d (%d not linked to a metadata server)\n", c.Owned, c.OwnedNotLinked)
	_, _ = fmt.Fprintf(tw, "  missing\t%d\n  gone\t%d\n  uncertain\t%d\n", c.Missing, c.Gone, c.Uncertain)
	_, _ = fmt.Fprintf(tw, "Local only\t%s\n", local)
	_ = tw.Flush()
	if c.NotVideo > 0 {
		_, _ = fmt.Fprintf(w, "%s without a picture left out\n", plural(c.NotVideo, "listing"))
	}

	bucket := ""
	for _, e := range res.Entries {
		if e.Bucket != bucket {
			bucket = e.Bucket
			_, _ = fmt.Fprintf(w, "\n%s\n", strings.ToUpper(strings.ReplaceAll(bucket, "_", " ")))
		}
		renderGap(w, e)
	}
	renderPageEnd(w, res.pageJSON, "entries")
}

func renderGap(w io.Writer, e catalogEntry) {
	date := e.Date
	if date == "" {
		date = "undated"
	}
	_, _ = fmt.Fprintf(w, "  %-10s  %7s  %s\n", date, clock(e.Duration), truncate(oneLine(e.Title), 100))
	if e.Reason != "" {
		_, _ = fmt.Fprintf(w, "      why: %s\n", strings.ReplaceAll(e.Reason, "_", " "))
	}
	for _, l := range e.Listings {
		note := ""
		if l.Price != nil {
			note = "  " + money(*l.Price, l.Currency)
		}
		if l.Gone {
			note += "  (gone)"
		}
		_, _ = fmt.Fprintf(w, "      %s: %s%s\n", l.Site, l.URL, note)
	}
	videos := func(label string, list []catalogVideo, more int) {
		for _, v := range list {
			note := ""
			if v.Linked {
				note = "  (linked)"
			}
			_, _ = fmt.Fprintf(w, "      %s: %s  %s%s\n", label, v.URL, truncate(oneLine(v.name()), 80), note)
		}
		if more > 0 {
			_, _ = fmt.Fprintf(w, "      and %d more\n", more)
		}
	}
	videos("video", e.Videos, e.MoreVideos)
	videos("candidate", e.Candidates, e.MoreCandidates)
}

func renderPageEnd(w io.Writer, p pageJSON, noun string) {
	switch {
	case p.Total == 0:
		_, _ = fmt.Fprintf(w, "\nNo %s to list.\n", noun)
	case p.Count == 0:
		_, _ = fmt.Fprintf(w, "\nNo %s after the first %d: there are %d.\n", noun, p.Offset, p.Total)
	case p.Count < p.Total:
		_, _ = fmt.Fprintf(w, "\nShowing %d to %d of %d %s (use --limit 0 for all)\n", p.Offset+1, p.Offset+p.Count, p.Total, noun)
	}
}

// oneLine keeps a title from breaking the layout or driving the terminal.
func oneLine(s string) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		switch {
		case r < ' ', r >= 0x7f && r < 0xa0:
			return ' '
		case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069: // would turn the rest of the line around
			return -1
		}
		return r
	}, s)), " ")
}

func clock(seconds int) string {
	if seconds <= 0 {
		return "-"
	}
	d := time.Duration(seconds) * time.Second
	if h := int(d.Hours()); h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, int(d.Minutes())%60, seconds%60)
	}
	return fmt.Sprintf("%d:%02d", seconds/60, seconds%60)
}
