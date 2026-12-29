package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/creators"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/internal/works"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/output"
)

// What the `fss catalog` commands share. They only read: see docs/catalog.md.

var catalogCmd = &cobra.Command{
	Use:   "catalog",
	Short: "Compare what the stores published with what a Stash or Cove library holds",
	Long: `Compare what the stores published with what a Stash or Cove library holds.

The stores' side comes from scenes already scraped, the library's side is read
from the server. Nothing is written to either, and no metadata server such as
StashDB is asked.`,
}

func init() { rootCmd.AddCommand(catalogCmd) }

// catalogOpts is what all three questions take.
type catalogOpts struct {
	src    sourceOpts
	server string // "stash", "cove", or "" for the one configured
	whole  bool   // read the whole library, not only the scope's part of it
	limit  int    // 0 means all
	offset int
	report catalogProgress // may be nil
}

// catalogProgress is told how far a read has come: done of total, in noun.
type catalogProgress func(noun string, done, total int)

func (p catalogProgress) of(noun string) func(done, total int) {
	return func(done, total int) {
		if p != nil {
			p(noun, done, total)
		}
	}
}

func addCatalogFlags(cmd *cobra.Command, entries string) {
	addFormatFlag(cmd)
	cmd.Flags().String("in", "", "which library to read: stash or cove (default: the one set in the config file)")
	cmd.Flags().Int("limit", pageDefaultLimit, "how many "+entries+" to list (0 = all)")
	cmd.Flags().Int("offset", 0, entries+" to skip")
}

func addWholeLibraryFlag(cmd *cobra.Command) {
	cmd.Flags().Bool("whole-library", false, "read every video of the library, not only those of the chosen performer or studio; slower, and finds videos that lack that name")
}

func catalogOptsFrom(cmd *cobra.Command) catalogOpts {
	o := catalogOpts{src: sourceOptsFrom(cmd)}
	o.server, _ = cmd.Flags().GetString("in")
	o.limit, _ = cmd.Flags().GetInt("limit")
	o.offset, _ = cmd.Flags().GetInt("offset")
	if cmd.Flags().Lookup("whole-library") != nil {
		o.whole, _ = cmd.Flags().GetBool("whole-library")
	}
	o.report = progressLines(importProse(cmd))
	return o
}

// progressLines rewrites one line per kind of thing read.
func progressLines(w io.Writer) catalogProgress {
	return func(noun string, done, total int) {
		_, _ = fmt.Fprintf(w, "\rReading %s... %d / %d", noun, done, total)
		if done >= total {
			_, _ = fmt.Fprintln(w)
		}
	}
}

func (o catalogOpts) check() error {
	if o.limit < 0 {
		return withCode(codeInvalidArgs, fmt.Errorf("--limit must not be negative, not %d", o.limit))
	}
	if o.offset < 0 {
		return withCode(codeInvalidArgs, fmt.Errorf("--offset must not be negative, not %d", o.offset))
	}
	return nil
}

// catalogServer is the library a question is asked of.
type catalogServer struct {
	name        string // "stash" or "cove"
	target      pushTarget
	unreachable string
}

func catalogServerFor(c *config.Config, in string) (catalogServer, error) {
	if in == "" {
		stash, cove := c.StashSetInFile(), c.CoveSetInFile()
		switch {
		case stash && cove:
			return catalogServer{}, withCode(codeInvalidArgs, errors.New("both Stash and Cove are configured: choose one with in (--in stash or --in cove)"))
		case stash:
			in = "stash"
		case cove:
			in = "cove"
		default:
			return catalogServer{}, withCode(codeInvalidArgs, errors.New("neither Stash nor Cove is set in the config file: set one, or choose with in (--in stash or --in cove)"))
		}
	}
	switch in {
	case "stash":
		return catalogServer{in, newStashTargetFor(c, stashOpts{}), codeStashUnreachable}, nil
	case "cove":
		return catalogServer{in, newCoveTargetFor(c, coveOpts{}), codeCoveUnreachable}, nil
	}
	return catalogServer{}, withCode(codeInvalidArgs, fmt.Errorf("in must be stash or cove, not %q", in))
}

// videoURL is the video's page, without credentials the configured address may
// carry.
func (s catalogServer) videoURL(id string) string {
	raw := s.target.SceneURL(id)
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	u.User = nil
	return u.String()
}

func (s catalogServer) readError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	err = fmt.Errorf("querying %s: %w", strings.ToLower(s.target.Label()), err)
	if unknown := (*unknownFilterNameError)(nil); errors.As(err, &unknown) {
		err = withCode(codeInvalidArgs, err)
	}
	return interruptedOr(ctx, err)
}

// catalogScope is the stores' side: the scenes asked about and what is known
// about their stores. Deleted scenes are in it.
type catalogScope struct {
	src      scenesSource
	scenes   []models.Scene
	works    *works.Catalogue
	studios  []string // --from-studio
	people   []string // --from-performer
	creators []creators.Creator
	asked    []string // stores named by address, canonical
	records  map[string]storeRecord
}

func loadCatalogScope(c *config.Config, o sourceOpts) (*catalogScope, error) {
	all, src, studioNames, err := loadRawScenes(c, o)
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return nil, codeSourceError(&noScenesError{"no FSS scenes found in " + src.desc})
	}
	list, err := loadCreatorsFrom(c, o.creatorsDir)
	if err != nil {
		return nil, codeSourceError(err)
	}
	s := &catalogScope{src: scenesSource{Kind: src.kind, Path: src.desc}, studios: o.studios, people: o.performers}
	names := append(slices.Clone(o.studios), o.performers...)
	studios := slices.Clone(o.studios)
	for _, st := range o.studios {
		if strings.Contains(st, "://") {
			s.asked = append(s.asked, output.CanonicalStudioURL(st))
		}
	}
	for _, n := range o.creators {
		cr, err := creators.Find(list, n)
		if err != nil {
			return nil, codeSourceError(err)
		}
		s.creators = append(s.creators, cr)
		studios = append(studios, cr.URLs()...)
		names = append(append(names, cr.Name), cr.Aliases...)
		for _, u := range cr.URLs() {
			s.asked = append(s.asked, output.CanonicalStudioURL(u))
		}
	}
	s.scenes = matchScenes(all, studios, o.performers, studioNames)
	if len(o.creators) > 0 && len(studios) == 0 {
		s.scenes = nil // creators without stores choose nothing, not everything
	}
	if len(s.scenes) == 0 {
		return nil, codeSourceError(noMatchError(all, studios, o.performers, studioNames))
	}

	owners := map[string]string{}
	for _, cr := range list {
		for _, u := range cr.URLs() {
			owners[output.CanonicalStudioURL(u)] = cr.Name
		}
	}
	s.works = works.Group(s.scenes, works.Options{
		WholeMinutes: works.WholeMinuteStores(all),
		OneOwner:     len(o.performers) == 1 || len(o.performers) == 0 && len(o.studios)+len(o.creators) == 1,
		Owner:        func(u string) string { return owners[output.CanonicalStudioURL(u)] },
		Names:        names,
	})
	s.records, err = storeRecords(o, src, all)
	return s, codeSourceError(err)
}

// How a store stands. See docs/catalog.md.
const (
	storeScraped      = "scraped"
	storeNeverScraped = "never_scraped"
	storeCutOff       = "cut_off"
	storeFailed       = "failed"
	storeUnknown      = "unknown"
)

// storeRecord is what the scene source remembers about scraping one store.
type storeRecord struct {
	last   time.Time
	status string
}

// storeRecords reads, by canonical studio URL, how the last scrape of each
// store went: from the database, or from the run log beside the JSON files.
func storeRecords(o sourceOpts, src sceneSource, scenes []models.Scene) (map[string]storeRecord, error) {
	out := map[string]storeRecord{}
	update := func(u string, at time.Time, status string) {
		u = output.CanonicalStudioURL(u)
		r := out[u]
		if at.After(r.last) {
			r.last = at
		}
		if status != "" {
			r.status = status
		}
		out[u] = r
	}
	for i := range scenes {
		update(scenes[i].StudioURL, scenes[i].ScrapedAt, "")
	}

	var st runStore
	switch {
	case src.kind == "db":
		db, err := openDBForRead(src.desc)
		if err != nil {
			return nil, fmt.Errorf("opening database: %w", err)
		}
		defer func() { _ = db.Close() }()
		studios, err := db.ListStudios()
		if err != nil {
			return nil, err
		}
		for _, s := range studios {
			at := time.Time{}
			if s.LastScrapedAt != nil {
				at = *s.LastScrapedAt
			}
			update(s.URL, at, "")
		}
		st = db
	case len(o.jsonFiles) == 0 && src.desc != "":
		st = store.NewFlat(src.desc, nil)
	default:
		return finishRecords(out), nil
	}

	runs, err := st.Runs()
	if err != nil {
		return nil, err
	}
	for _, r := range runs {
		switch r.Status {
		case statusSkipped:
		case statusFailed, statusRefused:
			update(r.StudioURL, time.Time{}, storeFailed)
		case statusPartial, statusInterrupted:
			update(r.StudioURL, r.StartedAt, storeCutOff)
		default:
			update(r.StudioURL, r.StartedAt, storeScraped)
		}
	}
	marks, err := st.InFlightStudios()
	if err != nil {
		return nil, err
	}
	for _, m := range marks {
		update(m.StudioURL, time.Time{}, storeCutOff)
	}
	return finishRecords(out), nil
}

func finishRecords(m map[string]storeRecord) map[string]storeRecord {
	for u, r := range m {
		if r.status == "" {
			r.status = storeScraped
			if r.last.IsZero() {
				r.status = storeUnknown
			}
			m[u] = r
		}
	}
	return m
}

type catalogStore struct {
	URL         string     `json:"url"`
	Status      string     `json:"status"`
	LastScraped *time.Time `json:"lastScraped"`
	Listings    int        `json:"listings"`
	Gone        int        `json:"gone"`
}

// stores describes every store of the scope, those asked for by address and
// never scraped included.
func (s *catalogScope) stores() []catalogStore {
	at := map[string]*catalogStore{}
	get := func(u string) *catalogStore {
		if at[u] == nil {
			st := &catalogStore{URL: u, Status: storeNeverScraped}
			if r, ok := s.records[u]; ok {
				st.Status = r.status
				if !r.last.IsZero() {
					last := r.last.UTC()
					st.LastScraped = &last
				}
			}
			at[u] = st
		}
		return at[u]
	}
	for _, u := range s.asked {
		get(u)
	}
	for i := range s.scenes {
		st := get(output.CanonicalStudioURL(s.scenes[i].StudioURL))
		st.Listings++
		if s.scenes[i].DeletedAt != nil {
			st.Gone++
		}
	}
	out := make([]catalogStore, 0, len(at))
	for _, st := range at {
		out = append(out, *st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].URL < out[j].URL })
	return out
}

func storeNotices(stores []catalogStore) []string {
	var out []string
	for _, k := range []struct{ status, one, many string }{
		{storeNeverScraped, "was never scraped, so nothing it sells is counted", "were never scraped, so nothing they sell is counted"},
		{storeCutOff, "had its last scrape cut off, or one is running now, so its catalogue may be incomplete", "had their last scrape cut off, or one is running now, so their catalogue may be incomplete"},
		{storeFailed, "had its last scrape fail, so its catalogue may be out of date", "had their last scrape fail, so their catalogue may be out of date"},
		{storeUnknown, "has no record of when it was scraped", "have no record of when they were scraped"},
	} {
		var urls []string
		for _, s := range stores {
			if s.Status == k.status {
				urls = append(urls, s.URL)
			}
		}
		switch n := len(urls); {
		case n == 1:
			out = append(out, urls[0]+" "+k.one)
		case n > 5:
			out = append(out, fmt.Sprintf("%d stores %s: %s and %d more", n, k.many, strings.Join(urls[:5], ", "), n-5))
		case n > 1:
			out = append(out, fmt.Sprintf("%d stores %s: %s", n, k.many, strings.Join(urls, ", ")))
		}
	}
	return out
}

// libraryFilter is one name of the scope as the server knows it.
type libraryFilter struct {
	what                  string // `performer "Jane"`
	filter                sceneFilter
	performerID, studioID string
}

func (f libraryFilter) holds(v targetScene) bool {
	if f.studioID != "" {
		return v.Studio != nil && v.Studio.ID == f.studioID
	}
	return slices.ContainsFunc(v.Performers, func(p targetEntity) bool { return p.ID == f.performerID })
}

// filters expresses the scope on the server. exact is false when the filters
// hold more videos than the scope, or there are none; why then says so.
func (s *catalogScope) filters(ctx context.Context, t pushTarget) (list []libraryFilter, exact bool, why string, err error) {
	find := func(kind string, names []string) (*libraryFilter, error) {
		for _, n := range names {
			f := libraryFilter{what: fmt.Sprintf("%s %q", kind, n)}
			var ok bool
			var err error
			if kind == "performer" {
				f.filter.PerformerName = n
				f.performerID, ok, err = t.FindPerformer(ctx, n)
			} else {
				f.filter.StudioName = n
				f.studioID, ok, err = t.FindStudio(ctx, n)
			}
			if err != nil || ok {
				return &f, err
			}
		}
		return nil, nil
	}
	missing := func(name string) string {
		return fmt.Sprintf("%s has no performer or studio %q", t.Label(), name)
	}

	for _, n := range s.people {
		f, err := find("performer", []string{n})
		if err != nil {
			return nil, false, "", err
		}
		if f == nil {
			return nil, false, missing(n), nil
		}
		list = append(list, *f)
	}
	if len(s.people) > 0 {
		if len(s.studios)+len(s.creators) > 0 {
			return list, false, "a performer within certain stores is more than the server can be asked for", nil
		}
		return list, true, "", nil
	}
	for _, n := range s.studios {
		if strings.Contains(n, "://") {
			return nil, false, "the server does not know a store by its address", nil
		}
		f, err := find("studio", []string{n})
		if err != nil {
			return nil, false, "", err
		}
		if f == nil {
			return nil, false, missing(n), nil
		}
		list = append(list, *f)
	}
	for _, cr := range s.creators {
		names := append([]string{cr.Name}, cr.Aliases...)
		f, err := find("performer", names)
		if err == nil && f == nil {
			f, err = find("studio", names)
		}
		if err != nil {
			return nil, false, "", err
		}
		if f == nil {
			return nil, false, missing(cr.Name), nil
		}
		list = append(list, *f)
	}
	if len(list) == 0 {
		return nil, false, "no studio, performer or creator was chosen", nil
	}
	return list, true, "", nil
}

// library is the part of the server's videos that was read.
type library struct {
	videos []targetScene
	whole  bool
	// chosen names what the videos were chosen by, when not whole.
	chosen []string
	// inScope tells the scope's videos from the rest. It is nil when the server
	// cannot be asked for exactly them; notInScope says why.
	inScope    func(targetScene) bool
	notInScope string
}

// readLibrary reads the videos of the scope when the server can tell them, or
// all of them.
func readLibrary(ctx context.Context, sv catalogServer, scope *catalogScope, o catalogOpts) (*library, error) {
	filters, exact, why, err := scope.filters(ctx, sv.target)
	if err != nil {
		return nil, sv.readError(ctx, err)
	}
	lib := &library{whole: o.whole || len(filters) == 0, notInScope: why}
	if exact {
		lib.inScope = func(v targetScene) bool {
			return slices.ContainsFunc(filters, func(f libraryFilter) bool { return f.holds(v) })
		}
	}
	reads := []sceneFilter{{}}
	if !lib.whole {
		reads = nil
		for _, f := range filters {
			reads = append(reads, f.filter)
			lib.chosen = append(lib.chosen, f.what)
		}
	}
	seen := map[string]bool{}
	for _, f := range reads {
		list, err := listAllScenes(ctx, sv.target, f, o.report.of(sv.target.Noun()))
		if err != nil {
			return nil, sv.readError(ctx, err)
		}
		for _, v := range list {
			if !seen[v.ID] {
				seen[v.ID] = true
				lib.videos = append(lib.videos, v)
			}
		}
	}
	return lib, nil
}

// listAllScenes reads every match. A video that a page skipped would look
// missing, so the list has to be complete.
func listAllScenes(ctx context.Context, t pushTarget, f sceneFilter, progress func(done, total int)) ([]targetScene, error) {
	return completeList(ctx, t.Noun(), func(s targetScene) string { return s.ID }, progress,
		func(progress func(fetched, total int)) ([]targetScene, error) {
			list, _, err := t.ListScenes(ctx, f, 0, progress)
			return list, err
		})
}

func (l *library) notice(noun string) string {
	if l.whole {
		return ""
	}
	return fmt.Sprintf("only the %d %s of %s were looked at: a work can also be there without that name (--whole-library or whole_library looks at all)",
		len(l.videos), noun, strings.Join(l.chosen, " and "))
}

// workVideo is a library video as internal/works reads it.
func workVideo(v targetScene) works.Video {
	out := works.Video{Title: v.Title, URLs: v.URLs, Clip: v.IsClip}
	for _, f := range v.Files {
		name := f.Basename
		if name == "" {
			name = f.Path
		}
		out.Files = append(out.Files, works.File{Name: name, Duration: f.Duration})
	}
	for _, p := range v.Performers {
		out.Names = append(out.Names, p.Name)
	}
	if v.Studio != nil {
		out.Names = append(out.Names, v.Studio.Name)
	}
	return out
}

func dayOf(t time.Time) string {
	if t.Year() <= 1970 {
		return ""
	}
	return t.UTC().Format("2006-01-02")
}
