package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/match"
)

// The --save-plan and --apply-plan half of `fss stash import` and `fss cove
// import`. An entry holds the values to write and the values they were chosen
// over; applying compares the latter with the server, and hands what is left to
// importRun.push, which every import goes through. All of this works on plans as
// values; only importCore knows files.

type importPlanFile struct {
	planHeader
	Server string `json:"server"`
	// ChangelogDir is where the saving run would have kept the changelog, so
	// that a revert finds it there.
	ChangelogDir string            `json:"changelogDir"`
	Options      importPlanOptions `json:"options"`
	Entries      []importPlanEntry `json:"entries"`
}

// importPlanOptions records the options of the saving run. Applying uses the
// tags, coverReplace and torrents; the values of the others are in the entries.
type importPlanOptions struct {
	Source             planSource `json:"source"`
	Tag                string     `json:"tag"`
	ExternalTag        string     `json:"externalTag,omitempty"` // --stashbox-tag, --remote-tag
	IncludeLinked      bool       `json:"includeLinked,omitempty"`
	Organized          bool       `json:"organized,omitempty"`
	ResolutionTags     bool       `json:"resolutionTags,omitempty"`
	Cover              bool       `json:"cover,omitempty"`
	CoverAllowPrivate  bool       `json:"coverAllowPrivate,omitempty"`
	CoverReplace       bool       `json:"coverReplace,omitempty"`
	Fields             []string   `json:"fields,omitempty"`
	Performer          string     `json:"performer,omitempty"`
	Studio             string     `json:"studio,omitempty"`
	Filter             string     `json:"filter,omitempty"`
	Top                int        `json:"top,omitempty"`
	FromTorrents       bool       `json:"fromTorrents,omitempty"`
	TorrentsInDatabase bool       `json:"torrentsInDatabase,omitempty"`
	TorrentNewTags     bool       `json:"torrentNewTags,omitempty"`
}

type importPlanEntry struct {
	ID        string           `json:"id"`
	Filename  string           `json:"filename"`
	MatchedTo string           `json:"matchedTo"`
	Files     []planServerFile `json:"files"`
	Linked    bool             `json:"linked,omitempty"`

	Title      *planText   `json:"title,omitempty"`
	Details    *planText   `json:"details,omitempty"`
	Date       *planText   `json:"date,omitempty"`
	Studio     *planStudio `json:"studio,omitempty"`
	URLs       *planURLs   `json:"urls,omitempty"`
	Tags       *planNames  `json:"tags,omitempty"`
	Performers *planNames  `json:"performers,omitempty"`
	Organized  bool        `json:"organized,omitempty"`
	Cover      *planCover  `json:"cover,omitempty"`

	// The rest is only shown.
	Conflicts           []importConflictJSON `json:"conflicts,omitempty"`
	Method              string               `json:"method,omitempty"`
	Reason              string               `json:"reason,omitempty"`
	PossiblePerformers  []string             `json:"possiblePerformers,omitempty"`
	AmbiguousPerformers []string             `json:"ambiguousPerformers,omitempty"`
	joinedJSON
}

// planServerFile is a file of the scene, by which it was matched.
type planServerFile struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type planText struct {
	Was string `json:"was"`
	Set string `json:"set"`
}

type planStudio struct {
	WasID   string   `json:"wasId,omitempty"`
	WasName string   `json:"wasName,omitempty"`
	Set     planName `json:"set"`
}

type planURLs struct {
	Was []string `json:"was"`
	Add []string `json:"add"`
}

type planNames struct {
	WasIDs []string   `json:"wasIds"`
	Add    []planName `json:"add"`
}

// planName is a tag, performer or studio to put on the scene. One without an
// id did not exist, and Create says that the saving run showed it as one to
// create. With neither, looking it up had failed.
type planName struct {
	Name   string `json:"name"`
	ID     string `json:"id,omitempty"`
	Create bool   `json:"create,omitempty"`
}

type planCover struct {
	URL string `json:"url"`
	// Stored says whether the scene had a cover, where the server tells.
	Stored *bool `json:"stored,omitempty"`
	// SceneUpdatedAt is when the scene last changed. A cover that replaces one
	// has nothing else to compare.
	SceneUpdatedAt string `json:"sceneUpdatedAt,omitempty"`
}

// importPlanSaver collects the entries of a dry run.
type importPlanSaver struct {
	entries []importPlanEntry

	asked   bool
	without map[string]bool // scenes without a cover, nil when unknown
}

// coverLister is a server that has to be asked which scenes have no cover.
type coverLister interface {
	WithoutCover(ctx context.Context) (map[string]bool, error)
}

// coverStored says whether ss has a cover, or nil when that is not known. All
// scenes are asked for at once, as a plan can have thousands.
func (s *importPlanSaver) coverStored(r *importRun, ss targetScene) *bool {
	if r.o.fromTorrents || r.o.coveKeys {
		return &ss.HasCover
	}
	if t, ok := r.lookup.target.(coverLister); ok && !s.asked {
		s.asked = true
		s.without, _ = t.WithoutCover(r.lookup.ctx) // unknown is a valid answer
	}
	if s.without == nil {
		return nil
	}
	stored := !s.without[ss.ID]
	return &stored
}

// add records what push has shown for one scene. It returns the fields that a
// plan cannot hold.
func (s *importPlanSaver) add(r *importRun, p pushPlan) (left []string) {
	l := r.lookup
	name := func(n string, known map[string]bool, ids map[string]string) planName {
		return planName{Name: n, ID: ids[n], Create: !known[n]}
	}
	e := importPlanEntry{
		ID: p.ss.ID, Filename: p.rec.Filename, MatchedTo: p.rec.MatchedTo, Files: planServerFiles(p.ss), Linked: p.ss.HasExternalID,
		Conflicts: p.rec.Conflicts, Method: p.rec.Method, Reason: p.rec.Reason,
		PossiblePerformers: p.rec.PossiblePerformers, AmbiguousPerformers: p.rec.AmbiguousPerformers, joinedJSON: p.rec.joinedJSON,
	}
	changes := map[string]changelogFieldDiff{}
	for field, diff := range p.changes {
		changes[field] = diff
	}
	if _, ok := changes["cover"]; ok {
		if link, ok := planCoverLink(p.merged.Thumbnail, p.torrentCover); ok {
			e.Cover = &planCover{URL: link, SceneUpdatedAt: p.ss.UpdatedAt, Stored: s.coverStored(r, p.ss)}
		} else {
			left = append(left, "cover")
			fmt.Fprintf(os.Stderr, "warning: the cover of %s %s is not in the plan: its link comes from a torrent and may be personal; an import with --apply and without a plan sets it\n", singular(l.target), p.ss.ID)
			delete(changes, "cover")
			if r.tor != nil {
				r.dropMarkersAlone(changes)
			}
		}
	}
	for field, diff := range changes {
		switch field {
		case "title":
			e.Title = &planText{p.ss.Title, p.merged.Title}
		case "details":
			e.Details = &planText{p.ss.Details, p.merged.Description}
		case "date":
			e.Date = &planText{p.ss.Date, p.merged.Date.Format(time.DateOnly)}
		case "studio":
			e.Studio = &planStudio{Set: name(p.merged.Studio, l.studios, l.studioIDs)}
			if p.ss.Studio != nil {
				e.Studio.WasID, e.Studio.WasName = p.ss.Studio.ID, p.ss.Studio.Name
			}
		case "urls":
			e.URLs = &planURLs{Was: nonNil(p.ss.URLs), Add: diff.Added}
		case "tags":
			e.Tags = &planNames{WasIDs: p.ss.TagIDs()}
			for _, n := range diff.Added {
				if strings.TrimSpace(n) != "" { // no --stashbox-tag is set
					e.Tags.Add = append(e.Tags.Add, name(n, l.tags, l.tagIDs))
				}
			}
		case "performers":
			e.Performers = &planNames{WasIDs: p.ss.PerformerIDs()}
			for _, n := range diff.Added {
				e.Performers.Add = append(e.Performers.Add, name(n, l.performers, l.perfIDs))
			}
		case "organized":
			e.Organized = true
		}
	}
	if len(e.fields()) > 0 {
		s.entries = append(s.entries, e)
	}
	return left
}

func planServerFiles(ss targetScene) []planServerFile {
	out := make([]planServerFile, len(ss.Files))
	for i, f := range ss.Files {
		out[i] = planServerFile{serverFileName(f), f.Size}
	}
	return out
}

// fields lists what the entry changes, the cover last.
func (e importPlanEntry) fields() []string {
	var out []string
	for _, f := range []struct {
		name string
		has  bool
	}{
		{"title", e.Title != nil}, {"details", e.Details != nil}, {"date", e.Date != nil}, {"studio", e.Studio != nil},
		{"urls", e.URLs != nil}, {"tags", e.Tags != nil}, {"performers", e.Performers != nil},
		{"organized", e.Organized}, {"cover", e.Cover != nil},
	} {
		if f.has {
			out = append(out, f.name)
		}
	}
	return out
}

// planChangelogDir is dir as a plan records it. A plan may name only a folder
// that exists on this machine, so that a forged one leads nowhere else; the
// configured one is always fine.
func planChangelogDir(c *config.Config, dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if configured, err := filepath.Abs(changelogDirFor(c, "")); err == nil && samePath(abs, configured) {
		return abs, nil
	}
	if !filepath.IsAbs(dir) || !isLocalPath(dir, runtime.GOOS == "windows") {
		return "", fmt.Errorf("the changelog folder %q is not a local folder; set it as out_dir in the config to use it with a plan", dir)
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return "", fmt.Errorf("the changelog folder %q does not exist", dir)
	}
	return abs, nil
}

// newImportPlan starts the plan of a saving run, before it asks the server
// anything.
func newImportPlan(c *config.Config, d pushDest, in stashImportOpts, o importOpts) (*importPlanFile, error) {
	server, err := planServer(d.server)
	if err != nil {
		return nil, withCode(codeInvalidArgs, err)
	}
	dir, err := filepath.Abs(d.clDir)
	if err == nil {
		dir, err = planChangelogDir(c, dir)
	}
	if err != nil {
		return nil, withCode(codeInvalidArgs, fmt.Errorf("--save-plan: %w", err))
	}
	return &importPlanFile{
		planHeader: newPlanHeader(d.command), Server: server, ChangelogDir: dir, Entries: []importPlanEntry{},
		Options: importPlanOptions{
			Source: newPlanSource(in.src, in.torrents.paths), Tag: o.tagName, ExternalTag: o.stashboxTag,
			IncludeLinked: o.includeStashbox, Organized: o.organized, ResolutionTags: o.resolutionTags,
			Cover: o.setCover, CoverAllowPrivate: o.coverAllowPrivate, CoverReplace: o.coverReplace,
			Fields: o.fieldsList, Performer: o.performer, Studio: o.studio, Filter: o.pathFilter, Top: o.top,
			FromTorrents: o.fromTorrents, TorrentsInDatabase: in.torrents.fromDB, TorrentNewTags: in.torrents.newTags,
		},
	}, nil
}

var serverIDRe = regexp.MustCompile(`^[0-9]{1,19}$`)

func (p *importPlanFile) validate() error {
	if s, err := planServer(p.Server); err != nil || s != p.Server {
		return fmt.Errorf("server %q", p.Server)
	}
	seen := map[string]bool{}
	for i, e := range p.Entries {
		if !serverIDRe.MatchString(e.ID) {
			return fmt.Errorf("entry %d: id %q", i+1, e.ID)
		}
		if seen[e.ID] {
			return fmt.Errorf("entry %s is there twice", e.ID)
		}
		seen[e.ID] = true
		if err := e.validate(p.Options); err != nil {
			return fmt.Errorf("entry %s: %w", e.ID, err)
		}
	}
	return nil
}

func (e importPlanEntry) validate(o importPlanOptions) error {
	if len(e.fields()) == 0 {
		return errors.New("it changes nothing")
	}
	for field, text := range map[string]*planText{"title": e.Title, "details": e.Details, "date": e.Date} {
		if text != nil && (text.Set == "" || text.Set == text.Was) {
			return fmt.Errorf("%s: nothing to set", field)
		}
	}
	if e.Date != nil {
		if d, err := time.Parse(time.DateOnly, e.Date.Set); err != nil || d.IsZero() {
			return fmt.Errorf("date %q", e.Date.Set)
		}
	}
	if e.URLs != nil && (len(e.URLs.Add) == 0 || slices.Contains(e.URLs.Add, "")) {
		return errors.New("urls: nothing to add, or an empty one")
	}
	if e.Cover != nil && e.Cover.URL == "" {
		return errors.New("cover: no link")
	}
	names := func(kind string, was []string, add []planName) error {
		if len(add) == 0 {
			return fmt.Errorf("%s: nothing to add", kind)
		}
		for _, id := range was {
			if !serverIDRe.MatchString(id) {
				return fmt.Errorf("%s: id %q", kind, id)
			}
		}
		for _, n := range add {
			if strings.TrimSpace(n.Name) == "" || n.ID != "" && (n.Create || !serverIDRe.MatchString(n.ID)) {
				return fmt.Errorf("%s: name %q with id %q", kind, n.Name, n.ID)
			}
		}
		return nil
	}
	if e.Tags != nil {
		if strings.TrimSpace(o.Tag) == "" {
			return errors.New("tags without an import tag")
		}
		if err := names("tags", e.Tags.WasIDs, e.Tags.Add); err != nil {
			return err
		}
	}
	if e.Performers != nil {
		if err := names("performers", e.Performers.WasIDs, e.Performers.Add); err != nil {
			return err
		}
	}
	if e.Studio != nil {
		var was []string
		if e.Studio.WasID != "" {
			was = []string{e.Studio.WasID}
		}
		return names("studio", was, []planName{e.Studio.Set})
	}
	return nil
}

// applyImportPlan is runImportCore for a plan. Of in it reads only apply, only,
// coverAllowPrivate and quiet. It does not change the plan.
func applyImportPlan(ctx context.Context, c *config.Config, d pushDest, in stashImportOpts, w io.Writer) (*importResultJSON, error) {
	file := in.planned
	if err := checkPlan(file, d.command); err != nil {
		return nil, withCode(codeInvalidArgs, err)
	}
	entries, err := pickEntries(in.only, file.Entries, func(e importPlanEntry) string { return e.ID })
	if err != nil {
		return nil, err
	}
	server, err := planServer(d.server)
	if err == nil && server != file.Server {
		err = fmt.Errorf("--apply-plan: the plan was made for %s, not for %s", file.Server, server)
	}
	if err == nil {
		d.clDir, err = planChangelogDir(c, file.ChangelogDir)
	}
	if err != nil {
		return nil, withCode(codeInvalidArgs, err)
	}
	if err := connectTarget(ctx, d.target, d.unreachable, w); err != nil {
		return nil, err
	}
	_, _ = fmt.Fprintf(w, "Plan of %s with %d %s to change, %d to look at\n", file.CreatedAt.Format(time.DateTime+" UTC"), len(file.Entries), d.target.Noun(), len(entries))
	if file.Options.CoverAllowPrivate && !in.coverAllowPrivate && slices.ContainsFunc(entries, func(e importPlanEntry) bool { return e.Cover != nil }) {
		fmt.Fprintln(os.Stderr, "warning: the plan was saved with --cover-allow-private, which a plan cannot grant: pass it here too, or covers on private addresses are refused")
	}

	o := importOpts{
		apply:             in.apply,
		coverAllowPrivate: in.coverAllowPrivate,
		coverReplace:      file.Options.CoverReplace,
		tagName:           file.Options.Tag,
		stashboxTag:       file.Options.ExternalTag,
		fromTorrents:      file.Options.FromTorrents,
		partialDates:      d.profile.partialDates,
		coveKeys:          d.profile.coveKeys,
		remoteTagOp:       d.profile.remoteTagOp,
	}
	run := newImportRun(ctx, d, in, o, len(entries), w)
	run.lookup.foldNames = o.fromTorrents
	run.planInfo = file.info(len(file.Entries))
	run.fromPlan = &planApplier{run: run, checked: map[string]string{}, missing: map[string]bool{}}
	return run.execute(ctx, d, func(i int) { run.fromPlan.one(ctx, entries[i]) })
}

// planApplier compares entries with the server.
type planApplier struct {
	run     *importRun
	checked map[string]string // kind and id and name, and why it will not do ("": it will)
	missing map[string]bool   // kind and name looked up in vain
}

// one applies an entry, or says why not.
func (a *planApplier) one(ctx context.Context, e importPlanEntry) {
	r := a.run
	t := r.lookup.target
	fail := func(err error) {
		if ctx.Err() != nil {
			return // for that alone
		}
		r.stats.matched++
		r.stats.failed++
		r.failures = append(r.failures, importFailure{
			SceneID: e.ID, Filename: e.Filename, Op: "update", Err: fmt.Errorf("nothing written: %w", err),
		})
		r.records = append(r.records, a.record(e, "failed", ""))
	}
	ss, found, err := t.GetScene(ctx, e.ID)
	if err != nil {
		fail(fmt.Errorf("re-reading the scene first: %w", err))
		return
	}
	if !found {
		a.changed(e, []string{"it is no longer in " + t.Label()})
		return
	}
	// Without torrents, a cover that was there at first does not keep the new
	// one from being set.
	if c := e.Cover; c != nil && (r.o.fromTorrents || c.Stored != nil && !*c.Stored) {
		if ss.HasCover, err = t.CoverStored(ctx, ss); err != nil {
			fail(fmt.Errorf("checking for a cover first: %w", err))
			return
		}
	}

	why, err := a.resolve(e)
	if err != nil {
		fail(err)
		return
	}
	pending, moved := a.compare(e, ss)
	why = append(moved, why...)
	switch {
	case len(why) > 0:
		a.changed(e, why)
		return
	case len(pending.fields()) == 0:
		note := ""
		if e.Cover != nil && (e.Cover.Stored == nil || *e.Cover.Stored) {
			note = "whether its cover was set cannot be told; if it was not, make a new plan"
		}
		a.alreadyApplied(e, note)
		return
	}

	merged, o := pending.fill(r.o)
	changes, allTags, mergedURLs := diffScene(ss, merged, o)
	if _, ok := changes["cover"]; ok {
		changes["cover"] = changelogFieldDiff{To: truncate(shownCover(merged, o), 60)}
	}
	changes = dropAlreadyPresent(changes, ss, r.lookup)
	if len(changes) == 0 {
		a.alreadyApplied(e, "")
		return
	}
	_, _ = fmt.Fprintf(r.w, "  %-10s %-50s  →  %q\n", "PLANNED", truncate(e.Filename, 50), e.MatchedTo)
	_, _ = fmt.Fprintf(r.w, "           %s\n", t.SceneURL(ss.ID))
	r.stats.matched++
	rec := a.record(e, "", "")
	rec.Changes = jsonChanges(changes)
	rec.Reason = e.Reason
	r.push(ctx, pushPlan{ss: ss, merged: merged, changes: changes, allTags: allTags, mergedURLs: mergedURLs, rec: rec, o: o})
}

func (a *planApplier) record(e importPlanEntry, status, reason string) importSceneJSON {
	return importSceneJSON{
		StashSceneID: e.ID, Filename: e.Filename, MatchedTo: e.MatchedTo, Status: status, Reason: reason,
		Conflicts: e.Conflicts, Method: e.Method, PossiblePerformers: e.PossiblePerformers,
		AmbiguousPerformers: e.AmbiguousPerformers, joinedJSON: e.joinedJSON,
	}
}

func (a *planApplier) changed(e importPlanEntry, why []string) {
	reason := "changed since the plan was made: " + strings.Join(why, "; ")
	a.run.stats.changed++
	a.skip(e, "CHANGED", "changed", reason)
}

func (a *planApplier) alreadyApplied(e importPlanEntry, note string) {
	a.run.stats.alreadyApplied++
	a.skip(e, "APPLIED", "alreadyApplied", note)
}

func (a *planApplier) skip(e importPlanEntry, label, status, reason string) {
	a.run.records = append(a.run.records, a.record(e, status, reason))
	if reason == "" {
		reason = "nothing left to do"
	}
	_, _ = fmt.Fprintf(a.run.w, "  %-10s %-50s  (%s)\n", label, truncate(e.Filename, 50), reason)
	_, _ = fmt.Fprintf(a.run.w, "           %s\n\n", a.run.lookup.target.SceneURL(e.ID))
}

// resolve makes the lookup use the tags, performers and studio that the plan
// names by id, and says which of them will not do any more.
func (a *planApplier) resolve(e importPlanEntry) (why []string, err error) {
	l := a.run.lookup
	kinds := []struct {
		kind  string
		names []planName
		get   func(context.Context, string) (string, []string, bool, error)
		known map[string]bool
		ids   map[string]string
	}{
		{"tag", e.Tags.add(), l.target.GetTag, l.tags, l.tagIDs},
		{"performer", e.Performers.add(), l.target.GetPerformer, l.performers, l.perfIDs},
		{"studio", e.Studio.add(), l.target.GetStudio, l.studios, l.studioIDs},
	}
	for _, k := range kinds {
		for _, n := range k.names {
			if n.ID == "" {
				_, found, err := a.find(k.kind, n.Name)
				if err != nil {
					return nil, fmt.Errorf("looking up %s %q: %w", k.kind, n.Name, err)
				}
				if !found && !n.Create {
					why = append(why, fmt.Sprintf("%s %q does not exist, and the plan did not show that it would be created", k.kind, n.Name))
				}
				continue
			}
			key := k.kind + "\x00" + n.ID + "\x00" + n.Name
			problem, seen := a.checked[key]
			if !seen {
				name, aliases, found, err := k.get(l.ctx, n.ID)
				switch {
				case err != nil:
					return nil, fmt.Errorf("looking up %s %q: %w", k.kind, n.Name, err)
				case !found:
					problem = fmt.Sprintf("%s %q is gone", k.kind, n.Name)
				case !namedAs([]string{n.Name}, name, aliases) && match.NormalizeName(n.Name) != match.NormalizeName(name):
					problem = fmt.Sprintf("%s %q is now called %q", k.kind, n.Name, name)
				}
				a.checked[key] = problem
			}
			if problem != "" {
				why = append(why, problem)
				continue
			}
			k.known[n.Name], k.ids[n.Name] = true, n.ID
		}
	}
	return why, nil
}

func (p *planNames) add() []planName {
	if p == nil {
		return nil
	}
	return p.Add
}

func (p *planStudio) add() []planName {
	if p == nil {
		return nil
	}
	return []planName{p.Set}
}

// find looks a name up without leaving a missing one in the lookup, which would
// list it as one to create.
func (a *planApplier) find(kind, name string) (string, bool, error) {
	l := a.run.lookup
	lookup, known, ids := l.findTag, l.tags, l.tagIDs
	switch kind {
	case "performer":
		lookup, known, ids = l.findPerformer, l.performers, l.perfIDs
	case "studio":
		lookup, known, ids = l.findStudio, l.studios, l.studioIDs
	}
	if exists, seen := known[name]; seen && exists {
		return ids[name], true, nil
	}
	key := kind + "\x00" + name
	if a.missing[key] {
		return "", false, nil
	}
	_, had := known[name]
	id, found, err := lookup(name)
	if err == nil && !found {
		a.missing[key] = true
		if !had {
			delete(known, name)
			delete(ids, name)
		}
	}
	return id, found, err
}

// compare returns the entry with only what is still to do, and which values are
// neither those of the saving run nor those it chose. A value that is already
// the chosen one, as after an interrupted run, is no change.
func (a *planApplier) compare(e importPlanEntry, ss targetScene) (pending importPlanEntry, changed []string) {
	pending = e
	if e.Linked != ss.HasExternalID {
		if ss.HasExternalID {
			changed = append(changed, "it is linked to a metadata server now")
		} else {
			changed = append(changed, "it is no longer linked to a metadata server")
		}
	}
	if !sameServerFiles(e.Files, planServerFiles(ss)) {
		changed = append(changed, "files")
	}
	done := 0
	text := func(field string, p **planText, now string) {
		switch {
		case *p == nil || now == (*p).Was:
		case now == (*p).Set:
			*p = nil
			done++
		default:
			changed = append(changed, field)
		}
	}
	text("title", &pending.Title, ss.Title)
	text("details", &pending.Details, ss.Details)
	text("date", &pending.Date, ss.Date)

	if s := e.Studio; s != nil && studioID(ss) != s.WasID {
		if id, found, err := a.find("studio", s.Set.Name); err == nil && found && id == studioID(ss) {
			pending.Studio = nil
			done++
		} else {
			changed = append(changed, "studio")
		}
	}
	if e.URLs != nil {
		left, ok := leftToAdd(e.URLs.Was, e.URLs.Add, ss.URLs, func(u string) string { return u })
		switch {
		case !ok:
			changed = append(changed, "urls")
		case len(left) == 0:
			pending.URLs = nil
			done++
		default:
			pending.URLs = &planURLs{Was: ss.URLs, Add: left}
		}
	}
	names := func(field, kind string, p **planNames, now []string) {
		if *p == nil {
			return
		}
		left, ok := leftToAdd((*p).WasIDs, (*p).Add, now, func(n planName) string {
			id, _, _ := a.find(kind, n.Name)
			return id
		})
		switch {
		case !ok:
			changed = append(changed, field)
		case len(left) == 0:
			*p = nil
			done++
		default:
			*p = &planNames{WasIDs: now, Add: left}
		}
	}
	names("tags", "tag", &pending.Tags, ss.TagIDs())
	names("performers", "performer", &pending.Performers, ss.PerformerIDs())
	if e.Organized && ss.Organized {
		pending.Organized = false
		done++
	}

	if c := e.Cover; c != nil {
		// The server does not say whose cover it has. If another field was
		// written, this plan was applied before, and the cover with it.
		problem := ""
		switch {
		case c.Stored != nil && !*c.Stored:
			if ss.HasCover {
				problem = "it has a cover now"
			}
		case c.SceneUpdatedAt != ss.UpdatedAt:
			problem = "it was edited, so its cover may be another"
		}
		switch {
		case problem == "":
		case done > 0:
			pending.Cover = nil
		default:
			changed = append(changed, problem)
		}
	}
	return pending, changed
}

// leftToAdd returns the additions that are not in now. ok is false when now is
// not the list the plan started from plus some of its additions.
func leftToAdd[T any](was []string, add []T, now []string, id func(T) string) (left []T, ok bool) {
	have := idSet(now)
	for _, w := range was {
		if !have[w] {
			return nil, false
		}
	}
	known := idSet(was)
	for _, a := range add {
		if key := id(a); key != "" && have[key] {
			known[key] = true
		} else {
			left = append(left, a)
		}
	}
	for _, n := range now {
		if !known[n] {
			return nil, false
		}
	}
	return left, true
}

// sameServerFiles compares the primary file, and the others in any order.
func sameServerFiles(a, b []planServerFile) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 {
		return true
	}
	sorted := func(files []planServerFile) []planServerFile {
		out := slices.Clone(files[1:])
		slices.SortFunc(out, func(x, y planServerFile) int {
			if c := strings.Compare(x.Name, y.Name); c != 0 {
				return c
			}
			return int(max(-1, min(1, x.Size-y.Size)))
		})
		return out
	}
	return a[0] == b[0] && slices.Equal(sorted(a), sorted(b))
}

// fill turns an entry into what push takes: a scene with only the planned
// values, and options that allow only these fields.
func (e importPlanEntry) fill(o importOpts) (match.MergedScene, importOpts) {
	m := match.MergedScene{Sources: map[string]match.FieldSource{}}
	if e.Title != nil {
		m.Title = e.Title.Set
	}
	if e.Details != nil {
		m.Description = e.Details.Set
	}
	if e.Date != nil {
		m.Date, _ = time.Parse(time.DateOnly, e.Date.Set)
	}
	if e.Studio != nil {
		m.Studio = e.Studio.Set.Name
	}
	if e.URLs != nil {
		m.URLs = e.URLs.Add
	}
	for _, n := range e.Tags.add() {
		m.Tags = append(m.Tags, n.Name)
	}
	for _, n := range e.Performers.add() {
		m.Performers = append(m.Performers, n.Name)
	}
	if e.Cover != nil {
		m.Thumbnail = e.Cover.URL
	}
	for _, c := range e.Conflicts {
		m.Sources[c.Field] = match.FieldSource{Site: c.Kept, Discarded: c.Dropped}
	}
	o.organized, o.setCover = e.Organized, e.Cover != nil
	o.allowedFields = map[string]bool{}
	for _, f := range e.fields() {
		o.allowedFields[f] = true
	}
	return m, o
}
