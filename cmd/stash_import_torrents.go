package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/torrent"
	"github.com/Anastylosis/FSS/internal/torrentscene"
	"github.com/Anastylosis/FSS/match"
)

// The --torrents and --db-torrents half of `fss stash import` and `fss cove import`: it only fills
// fields that are empty on the server, from torrents and, when a source is
// given, from the stored scenes that go before them.

func addImportTorrentFlags(cmd *cobra.Command) {
	addTorrentsFlag(cmd)
	cmd.Flags().Bool("db-torrents", false, "with --db, use the torrent data that fss import --torrents stored there, as --torrents would: only fields that are empty on the server are filled")
	cmd.Flags().Bool("torrent-new-tags", false, "with --torrents or --db-torrents, create the torrent tags the server does not have (default: leave them out)")
}

type importTorrentOpts struct {
	paths      []string
	storeFlags []string // flags given that only concern stored scenes
	newTags    bool
	fromDB     bool // use the torrent data in the database
}

// used reports whether the run works from torrents.
func (o importTorrentOpts) used() bool { return len(o.paths) > 0 || o.fromDB }

func importTorrentOptsFrom(cmd *cobra.Command) importTorrentOpts {
	var o importTorrentOpts
	o.paths, o.storeFlags = torrentsFrom(cmd)
	o.newTags, _ = cmd.Flags().GetBool("torrent-new-tags")
	o.fromDB, _ = cmd.Flags().GetBool("db-torrents")
	return o
}

func checkImportTorrentFlags(in stashImportOpts) error {
	if !in.torrents.used() {
		if in.torrents.newTags {
			return errors.New("--torrent-new-tags needs --torrents or --db-torrents")
		}
		return nil
	}
	if in.torrents.fromDB && (in.src.db == nil || *in.src.db == "") {
		return errors.New("--db-torrents needs --db: it uses the torrent data in the database")
	}
	if in.coverReplace {
		flag := "--torrents"
		if len(in.torrents.paths) == 0 {
			flag = "--db-torrents"
		}
		return fmt.Errorf("--cover-replace cannot be combined with %s, which only fills in what is missing", flag)
	}
	return checkTorrentFlags(in.torrents.paths, in.torrents.storeFlags, in.src)
}

// torrentImport is what a run with torrents knows beside importRun.
type torrentImport struct {
	resolver *torrentscene.Resolver
	stored   *torrentscene.Stored // nil unless a source of stored scenes is given
	people   *knownPerformers
	studios  *knownStudios
	newTags  bool
	problems []torrentProblemJSON

	missingTags    map[string]bool // looked up, and not on the server
	droppedTags    map[string]bool
	droppedStudios map[string]bool
	skipped        map[skipKind]int
}

type skipKind int

const (
	skipNoTorrent skipKind = iota
	skipTooLittle
	skipUnverified
	skipOther
)

// skipReasons are the names of the kinds in the JSON.
var skipReasons = map[skipKind]string{
	skipNoTorrent: "noTorrent", skipTooLittle: "tooLittleText", skipUnverified: "unverified", skipOther: "other",
}

// loadTorrentImport reads the torrents and the names the server knows.
func loadTorrentImport(ctx context.Context, c *config.Config, target pushTarget, o importOpts, in stashImportOpts, w io.Writer) (*torrentImport, error) {
	var (
		set      *torrent.Set
		problems []torrentProblemJSON
		stored   *torrentscene.Stored
		saved    []*torrent.Torrent
		err      error
	)
	if len(in.torrents.paths) > 0 {
		if set, _, problems, err = loadTorrentSet(ctx, w, in.torrents.paths, in.torrents.storeFlags, in.src); err != nil {
			return nil, err
		}
	}
	if in.torrents.fromDB {
		var src sceneSource
		stored, src, saved, err = loadStoredAndSaved(c, in.src, w)
		if err == nil && len(saved) == 0 {
			err = withCode(codeInvalidArgs, fmt.Errorf("%s holds no torrent data: store some with fss import --torrents first", src.desc))
		}
	} else {
		stored, _, err = loadStored(c, in.src, w)
	}
	if err != nil {
		return nil, err
	}
	t := &torrentImport{
		stored: stored, newTags: in.torrents.newTags, problems: problems,
		missingTags: map[string]bool{}, droppedTags: map[string]bool{},
		droppedStudios: map[string]bool{}, skipped: map[skipKind]int{},
	}
	if t.people, err = loadKnownPerformers(ctx, target, w); err != nil {
		return nil, err
	}
	if fieldAllowed(o.allowedFields, "studio") {
		_, _ = fmt.Fprintf(w, "Loading %s studios...\n", target.Label())
		list, err := target.ListStudios(ctx)
		if err != nil {
			return nil, fmt.Errorf("loading %s studios: %w", strings.ToLower(target.Label()), err)
		}
		t.studios = newKnownStudios(list)
	}
	t.resolver = torrentscene.NewWithStored(set, saved, t.people.matcher)
	return t, nil
}

func serverFileName(f targetFile) string {
	if f.Basename != "" {
		return f.Basename
	}
	return f.Path[strings.LastIndexAny(f.Path, `/\`)+1:]
}

// openServerFile returns how to read a file of the server here, or nil when
// this machine does not have it. The path is the server's word: only a regular
// file of the right size is opened, and never a network path.
func openServerFile(f targetFile) func() (io.ReadSeekCloser, error) {
	if !isLocalPath(f.Path, runtime.GOOS == "windows") {
		return nil
	}
	fits := func(info os.FileInfo) bool { return info.Mode().IsRegular() && info.Size() == f.Size }
	if info, err := os.Stat(f.Path); err != nil || !fits(info) {
		return nil
	}
	return func() (io.ReadSeekCloser, error) {
		// Not blocking, in case a pipe took its place since.
		file, err := os.OpenFile(f.Path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return nil, err
		}
		if info, err := file.Stat(); err != nil || !fits(info) {
			_ = file.Close()
			return nil, errors.New("the file changed")
		}
		return file, nil
	}
}

// isLocalPath reports whether path is absolute and not on the network: Windows
// would send a sign-in to the host of any path that starts with two slashes, of
// either kind. There only "C:\" and the like will do.
func isLocalPath(path string, windows bool) bool {
	slash := func(b byte) bool { return b == '/' || b == '\\' }
	if windows {
		return len(path) > 2 && path[1] == ':' && slash(path[2]) &&
			(path[0]|0x20) >= 'a' && (path[0]|0x20) <= 'z'
	}
	return len(path) > 1 && path[0] == '/' && !slash(path[1])
}

// describe asks the torrents about every file of a scene, the primary first.
// Files that match torrents which disagree make the scene ambiguous. An error
// is always that of ctx.
func (t *torrentImport) describe(ctx context.Context, ss targetScene) (torrentscene.Outcome, error) {
	var matched *torrentscene.Outcome
	rest := torrentscene.Outcome{Status: torrentscene.StatusNone}
	weight := map[torrentscene.Status]int{torrentscene.StatusPack: 1, torrentscene.StatusUnverified: 2}
	for _, f := range ss.Files {
		v := torrentscene.Video{Name: serverFileName(f), Size: f.Size, DurationSec: f.Duration, Open: openServerFile(f)}
		out, err := t.resolver.Resolve(ctx, v)
		if err != nil && ctx.Err() == nil {
			v.Open = nil // it is here, but not readable
			out, err = t.resolver.Resolve(ctx, v)
		}
		if err != nil {
			return torrentscene.Outcome{}, err
		}
		switch {
		case out.Status == torrentscene.StatusAmbiguous:
			return out, nil
		case out.Status == torrentscene.StatusMatched && matched == nil:
			matched = &out
		case out.Status == torrentscene.StatusMatched && !sameDescription(matched.Scene, out.Scene):
			return torrentscene.Outcome{Status: torrentscene.StatusAmbiguous, Method: out.Method, Reason: "its files match different torrents"}, nil
		case weight[out.Status] > weight[rest.Status]:
			rest = out
		}
	}
	if matched != nil {
		return *matched, nil
	}
	return rest, nil
}

// join adds the stored scene that fits the primary file, which is the one a run
// without torrents goes by.
func (t *torrentImport) join(ss targetScene, out torrentscene.Outcome) torrentscene.Outcome {
	v := torrentscene.Video{Name: stashFilename(ss)}
	if pf := ss.PrimaryFile(); pf != nil {
		v.Size, v.DurationSec = pf.Size, pf.Duration
	}
	return t.resolver.Join(t.stored, v, out)
}

func sameDescription(a, b *match.MergedScene) bool {
	return a.Title == b.Title && a.Studio == b.Studio && a.Date.Equal(b.Date) && slices.Equal(a.Performers, b.Performers)
}

// torrentPlan is what a torrent and a stored scene add to one scene.
type torrentPlan struct {
	ss         targetScene
	fill       match.MergedScene // only what the server lacks
	changes    map[string]changelogFieldDiff
	allTags    []string
	mergedURLs []string
	coverKept  bool
	studioNote string
	settled    settledPerformers
	failures   []importFailure // lookups that failed
}

func (r *importRun) planTorrent(ctx context.Context, ss targetScene, out torrentscene.Outcome) torrentPlan {
	p := torrentPlan{ss: ss}
	filename := stashFilename(ss)
	fail := func(op, name string, err error) {
		p.failures = append(p.failures, importFailure{SceneID: ss.ID, Filename: filename, Op: op, Name: name, Err: err})
	}
	want := func(field string) bool { return fieldAllowed(r.o.allowedFields, field) }
	m := out.Scene

	if want("title") && !hasOwnTitle(ss) {
		p.fill.Title = m.Title
	}
	if want("details") && strings.TrimSpace(ss.Details) == "" {
		p.fill.Description = m.Description
	}
	if want("date") && strings.TrimSpace(ss.Date) == "" {
		p.fill.Date = m.Date
	}
	if want("urls") && len(ss.URLs) == 0 {
		p.fill.URLs = m.URLs
	}
	if want("performers") && len(ss.Performers) == 0 {
		p.settled = r.tor.people.settle(m.Performers, out.Possible, out.Ambiguous)
		for _, person := range p.settled.write {
			p.fill.Performers = append(p.fill.Performers, person.Name)
			if person.ID != "" {
				r.lookup.performers[person.Name], r.lookup.perfIDs[person.Name] = true, person.ID
			}
		}
	}
	if want("studio") && ss.Studio == nil && m.Studio != "" {
		studio, note := r.tor.studios.pick(m.Studio, out.SiteStudio, r.lookup.target.Label())
		p.fill.Studio = studio.Name
		if studio.ID != "" {
			r.lookup.studios[studio.Name], r.lookup.studioIDs[studio.Name] = true, studio.ID
		}
		if note != "" {
			p.studioNote = note
			r.tor.droppedStudios[m.Studio] = true
		}
	}
	if want("tags") && !r.hasOwnTags(ss) {
		p.fill.Tags, p.fill.Categories, p.fill.Width = m.Tags, m.Categories, m.Width
		if out.FromTorrent["tags"] {
			p.fill.Tags = r.torrentTags(m.Tags, [][]string{m.Performers, out.Possible, out.Ambiguous}, fail)
		}
	}
	if want("cover") && r.o.setCover && m.Thumbnail != "" {
		stored, err := r.lookup.target.CoverStored(ctx, ss)
		if err != nil {
			fail("cover", shownCover(*m, r.o), fmt.Errorf("not uploaded: checking for a cover first: %w", err))
		} else {
			p.fill.Thumbnail = m.Thumbnail
			p.ss.HasCover = stored
		}
	}

	p.coverKept = coverKept(p.ss, p.fill, r.o)
	p.changes, p.allTags, p.mergedURLs = diffScene(p.ss, p.fill, r.o)
	if _, ok := p.changes["cover"]; ok {
		p.changes["cover"] = changelogFieldDiff{To: truncate(shownCover(p.fill, r.o), 60)}
	}
	r.dropMarkersAlone(p.changes)
	p.changes = dropAlreadyPresent(p.changes, p.ss, r.lookup)
	r.dropMarkersAlone(p.changes)
	p.fill.Sources = contested(m.Sources, p.changes, out.FromTorrent)
	return p
}

// contested keeps the provenance of the changed fields that a stored scene
// gave, so that a disagreement between its sites is shown.
func contested(sources map[string]match.FieldSource, changes map[string]changelogFieldDiff, fromTorrent map[string]bool) map[string]match.FieldSource {
	out := map[string]match.FieldSource{}
	for key, src := range sources {
		field := key
		if key == "description" {
			field = "details"
		}
		if _, ok := changes[field]; ok && !fromTorrent[field] {
			out[key] = src
		}
	}
	return out
}

// planned reports whether a plan changes a field beyond the import markers.
func (r *importRun) planned(p torrentPlan, field string) bool {
	diff, ok := p.changes[field]
	return ok && (field != "tags" || slices.ContainsFunc(diff.Added, func(t string) bool { return !r.isMarker(t) }))
}

// hasOwnTitle is false for no title and for one that is only the file's name,
// with or without its extension.
func hasOwnTitle(ss targetScene) bool {
	title := strings.TrimSpace(ss.Title)
	if title == "" {
		return false
	}
	for _, name := range sceneBasenames(ss) {
		if title == name || title == strings.TrimSpace(strings.TrimSuffix(name, filepath.Ext(name))) {
			return false
		}
	}
	return true
}

// isMarker reports whether a tag only records that fss was here.
func (r *importRun) isMarker(name string) bool {
	key := match.NormalizeName(name)
	return key != "" && (key == match.NormalizeName(r.o.tagName) || key == match.NormalizeName(r.o.stashboxTag))
}

// hasOwnTags reports whether a scene has a tag beside the import markers. A
// marker may be an alias, so it is compared by id as well.
func (r *importRun) hasOwnTags(ss targetScene) bool {
	var rest []string
	for _, t := range ss.Tags {
		if !r.isMarker(t.Name) {
			rest = append(rest, t.ID)
		}
	}
	if len(rest) == 0 || len(rest) > 2 {
		return len(rest) > 0
	}
	for _, name := range []string{r.o.tagName, r.o.stashboxTag} {
		if name == "" {
			continue
		}
		if id, found, err := r.existingTag(name); err == nil && found {
			rest = subtractIDs(rest, []string{id})
		}
	}
	return len(rest) > 0
}

// existingTag is findTag for a tag that will not be created: one that is
// missing must not get into the "would create" list.
func (r *importRun) existingTag(name string) (string, bool, error) {
	if r.tor.missingTags[name] {
		return "", false, nil
	}
	id, found, err := r.lookup.findTag(name)
	if err == nil && !found {
		delete(r.lookup.tags, name)
		delete(r.lookup.tagIDs, name)
		r.tor.missingTags[name] = true
	}
	return id, found, err
}

// torrentTags returns the tags to write. A tag whose lookup failed is left
// out, because adding it could create it.
func (r *importRun) torrentTags(tags []string, people [][]string, fail func(op, name string, err error)) []string {
	var out []string
	seen := map[string]bool{}
	for _, tag := range tags {
		if r.isMarker(tag) || r.tor.people.sameAsAny(tag, people...) {
			continue // the marker, or a name of a performer
		}
		id, found, err := r.existingTag(tag)
		switch {
		case err != nil:
			fail("tag", tag, err)
		case found && !seen[id]:
			seen[id] = true
			out = append(out, tag)
		case !found && r.tor.newTags:
			out = append(out, tag)
		case !found:
			r.tor.droppedTags[tag] = true
		}
	}
	return out
}

// dropMarkersAlone removes a tags change that holds nothing but markers, when
// it is the only change: a scene nothing was filled in on is not an import.
func (r *importRun) dropMarkersAlone(changes map[string]changelogFieldDiff) {
	if tags, ok := changes["tags"]; ok && len(changes) == 1 &&
		!slices.ContainsFunc(tags.Added, func(t string) bool { return !r.isMarker(t) }) {
		delete(changes, "tags")
	}
}

// oneTorrent is one for a run with torrents.
func (r *importRun) oneTorrent(ctx context.Context, ss targetScene) {
	filename := stashFilename(ss)
	switch {
	case filename == "":
		r.skipTorrent(ss, skipOther, torrentscene.Outcome{Reason: "no file"})
		return
	case ss.IsClip:
		r.skipTorrent(ss, skipOther, torrentscene.Outcome{Reason: "a clip cut from another " + singular(r.lookup.target)})
		return
	}
	out, err := r.tor.describe(ctx, ss)
	if err != nil {
		return // cancelled
	}
	out = r.tor.join(ss, out)
	switch out.Status {
	case torrentscene.StatusMatched:
	case torrentscene.StatusAmbiguous:
		r.stats.ambiguous++
		r.reportUnused("AMBIGUOUS", "ambiguous", ss, out)
		return
	case torrentscene.StatusUnverified:
		r.skipTorrent(ss, skipUnverified, out)
		return
	case torrentscene.StatusPack:
		r.skipTorrent(ss, skipTooLittle, out)
		return
	default:
		r.stats.skip(skipReasons[skipNoTorrent])
		r.tor.skipped[skipNoTorrent]++
		return
	}

	plan := r.planTorrent(ctx, ss, out)
	if r.o.apply && len(plan.changes) > 0 {
		// The list can be hours old by now, and only empty fields are filled.
		fresh, err := readScene(ctx, r.lookup.target, ss.ID)
		if err != nil {
			plan.changes, plan.failures = nil, []importFailure{{
				SceneID: ss.ID, Filename: filename, Op: "update", Err: fmt.Errorf("nothing written: re-reading the scene first: %w", err),
			}}
		} else if fresh.HasExternalID && !r.o.includeStashbox {
			r.skipTorrent(ss, skipOther, torrentscene.Outcome{Reason: "linked to a metadata server since the run began"})
			return
		} else {
			plan = r.planTorrent(ctx, fresh, out)
		}
	}

	if ctx.Err() != nil {
		return // the lookups above may have failed for that alone
	}

	title := fmt.Sprintf("%q", out.Scene.Title)
	if out.Scene.Title == "" {
		title = "(no title)"
	}
	_, _ = fmt.Fprintf(r.w, "  %-10s %-50s  →  %s\n", methodLabel(string(out.Method)), truncate(filename, 50), title)
	_, _ = fmt.Fprintf(r.w, "           %s\n", r.lookup.target.SceneURL(ss.ID))
	renderReasonNote(r.w, string(out.Method), out.Reason)
	var joined joinedJSON
	if r.tor.stored != nil {
		joined = newJoined(out, func(field string) bool { return r.planned(plan, field) })
		joined.render(r.w)
	}
	renderPerformersToCheck(r.w, plan.settled.possible, plan.settled.ambiguous)
	if plan.studioNote != "" {
		_, _ = fmt.Fprintf(r.w, "             studio not written: %s\n", plan.studioNote)
	}
	if plan.coverKept {
		r.stats.coverKept++
		_, _ = fmt.Fprintln(r.w, "    cover kept: there already is one")
	}

	rec := importSceneJSON{
		StashSceneID: ss.ID, Filename: filename, MatchedTo: out.Scene.Title, Changes: jsonChanges(plan.changes),
		CoverKept: plan.coverKept, Method: string(out.Method), Reason: out.Reason,
		PossiblePerformers: plan.settled.possible, AmbiguousPerformers: plan.settled.ambiguous,
		Conflicts: mergeConflicts(plan.fill), joinedJSON: joined,
	}
	if !r.o.apply {
		for _, f := range plan.failures {
			fmt.Fprintf(os.Stderr, "warning: %s %q: %v\n", f.Op, f.Name, f.Err)
		}
		r.failures = append(r.failures, plan.failures...)
	}
	if len(plan.changes) == 0 {
		if r.o.apply && len(plan.failures) > 0 {
			r.stats.matched++
			r.stats.failed++
			r.failures = append(r.failures, plan.failures...)
			rec.Status = "failed"
		} else {
			r.stats.upToDate++
			rec.Status = "upToDate"
		}
		r.records = append(r.records, rec)
		return
	}
	r.stats.matched++

	// Only the planned fields: an unplanned one is filled on the server, or has
	// nothing to write.
	o := r.o
	o.allowedFields = map[string]bool{}
	for field := range plan.changes {
		o.allowedFields[field] = true
	}
	r.push(ctx, pushPlan{
		ss: plan.ss, merged: plan.fill, changes: plan.changes, allTags: plan.allTags, mergedURLs: plan.mergedURLs,
		rec: rec, o: o, failures: plan.failures, torrentCover: out.FromTorrent["cover"],
	})
}

func (r *importRun) skipTorrent(ss targetScene, kind skipKind, out torrentscene.Outcome) {
	r.stats.skip(skipReasons[kind])
	r.tor.skipped[kind]++
	if kind == skipUnverified {
		r.reportUnused("UNVERIFIED", "unverified", ss, out)
		return
	}
	r.reportUnused("SKIP", "skipped", ss, out)
}

// reportUnused prints and records a scene that nothing is written to.
func (r *importRun) reportUnused(label, status string, ss targetScene, out torrentscene.Outcome) {
	filename := stashFilename(ss)
	_, _ = fmt.Fprintf(r.w, "  %-10s %-50s  (%s)\n", label, truncate(filename, 50), out.Reason)
	_, _ = fmt.Fprintf(r.w, "           %s\n", r.lookup.target.SceneURL(ss.ID))
	if len(ss.Performers) > 0 {
		out.Possible, out.Ambiguous = nil, nil
	}
	joined := joinedJSON{StoredNote: out.StoredNote}
	joined.render(r.w)
	printCandidates(r.w, out.Undecided)
	renderPerformersToCheck(r.w, out.Possible, out.Ambiguous)
	r.records = append(r.records, importSceneJSON{
		StashSceneID: ss.ID, Filename: filename, Status: status, Method: string(out.Method), Reason: out.Reason,
		PossiblePerformers: out.Possible, AmbiguousPerformers: out.Ambiguous,
		Candidates: out.Candidates, CandidateScenes: candidateScenes(out.Undecided), joinedJSON: joined,
	})
}

// maxNamesShown keeps the closing summary short; the JSON has every name.
const maxNamesShown = 40

func (t *torrentImport) printSummary(w io.Writer, label string) {
	unknown := "without a torrent"
	if t.stored != nil {
		unknown = "without a torrent or a stored scene"
	}
	var parts []string
	for _, s := range []struct {
		kind skipKind
		text string
	}{
		{skipNoTorrent, unknown},
		{skipTooLittle, "with too little text"},
		{skipUnverified, "unverified"},
		{skipOther, "for another reason"},
	} {
		if n := t.skipped[s.kind]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, s.text))
		}
	}
	if len(parts) > 0 {
		_, _ = fmt.Fprintf(w, "Skipped: %s\n", strings.Join(parts, ", "))
	}
	if n := len(sortedNames(t.droppedTags)); n > 0 {
		_, _ = fmt.Fprintf(w, "Tags left out: %d not in %s (--torrent-new-tags creates them): %s\n", n, label, sampleNames(foldedSet(t.droppedTags), maxNamesShown))
	}
	if n := len(t.droppedStudios); n > 0 {
		_, _ = fmt.Fprintf(w, "Studios left out: %d: %s\n", n, sampleNames(t.droppedStudios, maxNamesShown))
	}
}

// sortedNames lists two spellings of one name once.
func sortedNames(set map[string]bool) []string {
	if len(set) == 0 {
		return nil
	}
	return dedupNames(slices.Sorted(maps.Keys(set)))
}

func foldedSet(set map[string]bool) map[string]bool {
	out := map[string]bool{}
	for _, name := range sortedNames(set) {
		out[name] = true
	}
	return out
}

// knownStudios finds the studio of a server that a name means, so that
// "QuillFeather" does not become a second "Quill Feather".
type knownStudios struct {
	list []targetStudio
	// by holds, from the closest spelling to the loosest, whose name or alias it is.
	by [4]map[string][]int
}

func newKnownStudios(list []targetStudio) *knownStudios {
	k := &knownStudios{}
	for i := range k.by {
		k.by[i] = map[string][]int{}
	}
	for _, s := range list {
		k.add(s)
	}
	return k
}

func (k *knownStudios) add(s targetStudio) {
	n := len(k.list)
	k.list = append(k.list, s)
	put := func(level int, key string) {
		if list := k.by[level][key]; key != "" && (len(list) == 0 || list[len(list)-1] != n) {
			k.by[level][key] = append(list, n)
		}
	}
	put(0, match.NormalizeName(s.Name))
	put(2, squashName(s.Name))
	for _, a := range s.Aliases {
		put(1, match.NormalizeName(a))
		put(3, squashName(a))
	}
}

// squashName leaves case, spaces and punctuation out.
func squashName(s string) string {
	return strings.ReplaceAll(match.Normalize(strings.ToLower(s)), " ", "")
}

// pick returns the studio to write for a name. An empty ID means it has to be
// created; an empty name, that none is written, for the reason in note. A name
// from a site tag is never one to create.
func (k *knownStudios) pick(name string, siteTag bool, label string) (studio targetEntity, note string) {
	keys := [4]string{match.NormalizeName(name), match.NormalizeName(name), squashName(name), squashName(name)}
	for level, key := range keys {
		owners := k.by[level][key]
		if siteTag {
			owners = slices.DeleteFunc(slices.Clone(owners), func(n int) bool { return k.list[n].ID == "" })
		}
		if len(owners) > 1 {
			if i := slices.IndexFunc(owners, func(n int) bool { return k.list[n].Name == name }); i >= 0 {
				owners = owners[i : i+1]
			}
		}
		switch {
		case len(owners) == 1:
			return k.list[owners[0]].targetEntity, ""
		case len(owners) > 1:
			return targetEntity{}, fmt.Sprintf("%q fits several studios in %s", name, label)
		}
	}
	if siteTag {
		return targetEntity{}, fmt.Sprintf("%q is only known from a site tag, and %s has no such studio", name, label)
	}
	// Remembered, so a second spelling in this run does not create another.
	k.add(targetStudio{targetEntity: targetEntity{Name: name}})
	return targetEntity{Name: name}, ""
}
