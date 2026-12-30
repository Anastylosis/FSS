package cmd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Anastylosis/FSS/identify"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/internal/videoext"
	"github.com/Anastylosis/FSS/match"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/nfo"
)

// The --save-plan and --apply-plan half of `fss identify`. Applying is an
// ordinary identify.RunContext whose Lookup answers from the plan, so the files
// are written by the same code. All of this works on plans as values; only
// identifyCore knows files.

type identifyPlanFile struct {
	planHeader
	Directory string              `json:"directory"`
	Source    scenesSource        `json:"source"`
	Options   identifyPlanOptions `json:"options"`
	Entries   []identifyPlanEntry `json:"entries"`
	// NotMatched is every other video, for the report.
	NotMatched []identifyPlanOther `json:"notMatched"`
}

type identifyPlanOptions struct {
	Source             planSource `json:"source"`
	Force              bool       `json:"force,omitempty"`
	NoReport           bool       `json:"noReport,omitempty"`
	Poster             bool       `json:"poster,omitempty"`
	PosterAllowPrivate bool       `json:"posterAllowPrivate,omitempty"`
	PerformersFrom     string     `json:"performersFrom,omitempty"`
}

type identifyPlanEntry struct {
	ID   string `json:"id"`   // see planFileID
	File string `json:"file"` // relative to the directory, with forward slashes

	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
	// NFO is the .nfo that --force replaces, or null if there was none.
	NFO *planNFO `json:"nfo"`
	// Poster is the one that --force with --poster replaces.
	Poster *planPoster `json:"poster,omitempty"`

	Scene planScene `json:"scene"`
	// TorrentThumbnail keeps the link out of error messages.
	TorrentThumbnail bool `json:"torrentThumbnail,omitempty"`

	// The rest is only shown.
	Confidence          string               `json:"confidence"`
	Sources             []identifySourceJSON `json:"sources,omitempty"`
	Method              string               `json:"method,omitempty"`
	Reason              string               `json:"reason,omitempty"`
	PossiblePerformers  []string             `json:"possiblePerformers,omitempty"`
	AmbiguousPerformers []string             `json:"ambiguousPerformers,omitempty"`
	joinedJSON
}

type planNFO struct {
	SHA256 string `json:"sha256"`
}

type planPoster struct {
	Name string `json:"name"`
	planNFO
}

// planScene is the content of the .nfo.
type planScene struct {
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Date        string   `json:"date,omitempty"`
	URLs        []string `json:"urls,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Categories  []string `json:"categories,omitempty"`
	Performers  []string `json:"performers,omitempty"`
	Studio      string   `json:"studio,omitempty"`
	Thumbnail   string   `json:"thumbnail,omitempty"`
	Sites       []string `json:"sites,omitempty"`
}

type identifyPlanOther struct {
	File                string   `json:"file"`
	Status              string   `json:"status"` // unmatched, ambiguous or skipped
	Reason              string   `json:"reason,omitempty"`
	Method              string   `json:"method,omitempty"`
	PossiblePerformers  []string `json:"possiblePerformers,omitempty"`
	AmbiguousPerformers []string `json:"ambiguousPerformers,omitempty"`
	joinedJSON
}

// planFileID is short enough to type, and the same in every run.
func planFileID(rel string) string {
	sum := sha256.Sum256([]byte(rel))
	return hex.EncodeToString(sum[:8])
}

// checkPlanPath accepts only a path as FindVideos gives it below its directory.
func checkPlanPath(rel string) error {
	if !utf8.ValidString(rel) || strings.ContainsRune(rel, 0) || path.Clean(rel) != rel || filepath.ToSlash(rel) != rel ||
		!filepath.IsLocal(filepath.FromSlash(rel)) || !videoext.Is(path.Ext(rel)) {
		return fmt.Errorf("file %q is not a video below the directory", rel)
	}
	return nil
}

func (s planScene) merged() match.MergedScene {
	m := match.MergedScene{
		Title: s.Title, Description: s.Description, URLs: s.URLs, Tags: s.Tags, Categories: s.Categories,
		Performers: s.Performers, Studio: s.Studio, Thumbnail: s.Thumbnail, Sites: s.Sites,
	}
	if s.Date != "" {
		m.Date, _ = time.Parse(time.DateOnly, s.Date)
	}
	return m
}

var sha256Re = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (p *identifyPlanFile) validate() error {
	if !filepath.IsAbs(p.Directory) {
		return fmt.Errorf("directory %q", p.Directory)
	}
	ids, sidecars := map[string]bool{}, map[string]bool{}
	for i, e := range p.Entries {
		if err := checkPlanPath(e.File); err != nil {
			return fmt.Errorf("entry %d: %w", i+1, err)
		}
		if e.ID != planFileID(e.File) || ids[e.ID] {
			return fmt.Errorf("entry %d: id %q is not that of %q, or is there twice", i+1, e.ID, e.File)
		}
		ids[e.ID] = true
		sidecar := strings.TrimSuffix(e.File, path.Ext(e.File))
		if runtime.GOOS == "windows" {
			sidecar = strings.ToLower(sidecar)
		}
		if sidecars[sidecar] {
			return fmt.Errorf("entry %s: another one writes the same .nfo", e.ID)
		}
		sidecars[sidecar] = true
		if err := e.validate(); err != nil {
			return fmt.Errorf("entry %s: %w", e.ID, err)
		}
	}
	for i, o := range p.NotMatched {
		if err := checkPlanPath(o.File); err != nil {
			return fmt.Errorf("notMatched %d: %w", i+1, err)
		}
		if !slices.Contains([]string{"unmatched", "ambiguous", "skipped"}, o.Status) {
			return fmt.Errorf("notMatched %d: status %q", i+1, o.Status)
		}
	}
	return nil
}

func (e identifyPlanEntry) validate() error {
	switch {
	case e.Size < 0 || e.Modified.IsZero():
		return errors.New("size or modification time")
	case e.NFO != nil && !sha256Re.MatchString(e.NFO.SHA256):
		return errors.New("checksum of the .nfo")
	case e.Poster != nil && !sha256Re.MatchString(e.Poster.SHA256):
		return errors.New("checksum of the poster")
	case strings.TrimSpace(e.Scene.Title) == "":
		return errors.New("no title")
	case e.Confidence != "exact" && e.Confidence != "substring":
		return fmt.Errorf("confidence %q", e.Confidence)
	}
	if e.Scene.Date != "" {
		if _, err := time.Parse(time.DateOnly, e.Scene.Date); err != nil {
			return fmt.Errorf("date %q", e.Scene.Date)
		}
	}
	return nil
}

// addIdentifyPlan puts the plan of a finished dry run into res, and gives the
// files that are in it their id.
func addIdentifyPlan(o identifyOpts, res *identifyResultJSON, torrentCover map[string]bool) {
	p := &identifyPlanFile{
		planHeader: newPlanHeader("identify"), Directory: res.absDir, Source: res.Source,
		Options: identifyPlanOptions{
			Source: newPlanSource(o.src, o.torrents), Force: o.force, NoReport: o.noReport,
			Poster: o.poster, PosterAllowPrivate: o.posterAllowPrivate,
		},
		Entries: []identifyPlanEntry{}, NotMatched: []identifyPlanOther{},
	}
	if o.performersFrom != nil {
		p.Options.PerformersFrom = *o.performersFrom
	}
	leave := func(file string, err error) {
		fmt.Fprintf(os.Stderr, "warning: %s is not in the plan: %v\n", file, err)
	}
	for i, r := range res.raw {
		f := &res.Files[i]
		if err := checkPlanPath(f.File); err != nil {
			leave(f.File, errors.New("its name cannot be stored"))
			continue
		}
		if f.Status != "matched" {
			reason := r.Reason
			if r.Skipped {
				reason = r.SkipReason
			}
			p.NotMatched = append(p.NotMatched, identifyPlanOther{
				File: f.File, Status: f.Status, Reason: reason, Method: r.Method,
				PossiblePerformers: r.PossiblePerformers, AmbiguousPerformers: r.AmbiguousPerformers, joinedJSON: f.joinedJSON,
			})
			continue
		}
		info, err := os.Stat(r.VideoPath)
		if err != nil {
			leave(f.File, unreadableVideo(err))
			continue
		}
		sidecar, _, err := readNFO(r.NFOPath)
		if err != nil {
			leave(f.File, err)
			continue
		}
		m := r.Scene
		e := identifyPlanEntry{
			ID: planFileID(f.File), File: f.File, Size: info.Size(), Modified: info.ModTime().UTC(), NFO: sidecar,
			Scene: planScene{
				Title: m.Title, Description: m.Description, URLs: m.URLs, Tags: m.Tags, Categories: m.Categories,
				Performers: m.Performers, Studio: m.Studio, Sites: m.Sites,
			},
			TorrentThumbnail: torrentCover[r.VideoPath], Confidence: f.Confidence, Sources: f.Sources,
			Method: r.Method, Reason: r.Reason,
			PossiblePerformers: r.PossiblePerformers, AmbiguousPerformers: r.AmbiguousPerformers, joinedJSON: f.joinedJSON,
		}
		if !m.Date.IsZero() {
			e.Scene.Date = m.Date.Format(time.DateOnly)
		}
		if link, ok := planCoverLink(m.Thumbnail, e.TorrentThumbnail); ok {
			e.Scene.Thumbnail = link
		} else {
			f.NotInPlan = []string{"cover"}
			fmt.Fprintf(os.Stderr, "warning: the cover of %s is not in the plan: its link comes from a torrent and may be personal; a run with --apply and without a plan uses it\n", f.File)
		}
		if o.poster && o.force {
			if e.Poster, err = readPoster(r.VideoPath); err != nil {
				leave(f.File, fmt.Errorf("its poster cannot be read: %w", unwrapPath(err)))
				continue
			}
		}
		p.Entries = append(p.Entries, e)
		f.ID = e.ID
	}
	res.madePlan, res.Plan = p, p.info(len(p.Entries))
}

// readPoster describes the poster beside a video, or nil if there is none.
func readPoster(videoPath string) (*planPoster, error) {
	name := identify.ExistingPoster(videoPath)
	if name == "" {
		return nil, nil
	}
	f, err := os.Open(filepath.Join(filepath.Dir(videoPath), name))
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return nil, err
	}
	return &planPoster{name, planNFO{hex.EncodeToString(sum.Sum(nil))}}, nil
}

func samePoster(videoPath string, was *planPoster) bool {
	now, err := readPoster(videoPath)
	return err == nil && (now == nil || was != nil && *now == *was)
}

// readNFO describes what is at the path of an .nfo: nil for nothing. The data
// is that of a regular file.
func readNFO(name string) (*planNFO, []byte, error) {
	info, err := os.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	var data []byte
	switch {
	case err != nil:
	case info.Mode()&fs.ModeSymlink != 0:
		// Writing replaces the link, not what it leads to.
		var target string
		target, err = os.Readlink(name)
		sum := sha256.Sum256([]byte("link\x00" + target))
		return &planNFO{hex.EncodeToString(sum[:])}, nil, err
	case !info.Mode().IsRegular():
		return nil, nil, errors.New("its .nfo is not a file")
	default:
		data, err = os.ReadFile(name)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("reading its .nfo: %w", unwrapPath(err))
	}
	sum := sha256.Sum256(data)
	return &planNFO{hex.EncodeToString(sum[:])}, data, nil
}

func unwrapPath(err error) error {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err
	}
	return err
}

// identifyPlanApplier is the Lookup of a run from a plan.
type identifyPlanApplier struct {
	dir     string
	poster  bool
	entries map[string]*identifyPlanEntry // by path
	skipped map[string]planSkip
}

type planSkip struct{ status, reason string }

func (a *identifyPlanApplier) Lookup(_ context.Context, videoPath string) (identify.Found, error) {
	e := a.entries[videoPath]
	if skip := a.check(videoPath, e); skip.status != "" {
		a.skipped[videoPath] = skip
		return identify.Found{}, errors.New(skip.reason)
	}
	merged := e.Scene.merged()
	return identify.Found{
		Status: identify.FoundScene, Scene: &merged, Method: e.Method, Reason: e.Reason,
		PossiblePerformers: e.PossiblePerformers, AmbiguousPerformers: e.AmbiguousPerformers,
		ScrapedCover: !e.TorrentThumbnail, KeepPoster: a.poster && !samePoster(videoPath, e.Poster),
	}, nil
}

// skip says why the run left an entry out. It is zero for one that was not.
func (a *identifyPlanApplier) skip(r identify.Result, e *identifyPlanEntry) planSkip {
	if !r.Skipped {
		return planSkip{}
	}
	skip, known := a.skipped[r.VideoPath]
	if !known { // there is an .nfo, so it was not asked
		if skip = a.check(r.VideoPath, e); skip.status == "" {
			skip = planSkip{"changed", r.SkipReason}
		}
		a.skipped[r.VideoPath] = skip
	}
	return skip
}

// check compares an entry with the disk. The zero planSkip means go ahead.
func (a *identifyPlanApplier) check(videoPath string, e *identifyPlanEntry) planSkip {
	changed := func(what string) planSkip {
		return planSkip{"changed", "changed since the plan was made: " + what}
	}
	if _, plain := planFolder(a.dir, path.Dir(e.File)); !plain {
		return changed("its folder is gone or a link")
	}
	info, err := os.Stat(videoPath)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return changed("the video is gone")
	case err != nil:
		return changed("the video cannot be read: " + unwrapPath(err).Error())
	case !info.Mode().IsRegular():
		return changed("the video is no longer a file")
	case info.Size() != e.Size:
		return changed("the size of the video")
	case !info.ModTime().Equal(e.Modified):
		return changed("the modification time of the video")
	}

	now, data, err := readNFO(strings.TrimSuffix(videoPath, filepath.Ext(videoPath)) + ".nfo")
	if err != nil {
		return changed(err.Error())
	}
	if now == nil {
		if e.NFO != nil {
			return changed("the .nfo is gone")
		}
		return planSkip{}
	}
	want, err := nfo.Marshal(nfo.FromMergedScene(e.Scene.merged()))
	if err != nil {
		return planSkip{} // writing says so
	}
	same := bytes.Equal(withoutThumb(data), withoutThumb(want))
	if e.NFO != nil && *now == *e.NFO {
		// It can hold the same already without a run of this plan. Then only a
		// picture is left to do.
		if a.poster && e.Scene.Thumbnail != "" {
			same = same && hasLocalThumb(data)
		} else {
			same = bytes.Equal(data, want)
		}
		if same {
			return planSkip{"alreadyApplied", "the .nfo already holds this"}
		}
		return planSkip{}
	}
	switch {
	case same:
		return planSkip{"alreadyApplied", "the .nfo already holds this"}
	case e.NFO == nil:
		return changed("there is an .nfo now")
	}
	return changed("the .nfo")
}

var thumbRe = lazyre.New(`(?m)^  <thumb aspect="poster">([^<]*)</thumb>\n`)

// withoutThumb drops the picture, which depends on whether one could be fetched.
func withoutThumb(data []byte) []byte { return thumbRe.Regexp().ReplaceAll(data, nil) }

func hasLocalThumb(data []byte) bool {
	m := thumbRe.Regexp().FindSubmatch(data)
	return m != nil && len(m[1]) > 0 && !bytes.Contains(m[1], []byte("://"))
}

// planFolder walks from dir down to rel, a slash path. plain means that every
// folder on the way is one, and no link; outside, that a link leads out of dir.
func planFolder(dir, rel string) (outside, plain bool) {
	if rel == "." {
		return false, true
	}
	at := dir
	for part := range strings.SplitSeq(rel, "/") {
		at = filepath.Join(at, part)
		info, err := os.Lstat(at)
		if err != nil {
			return false, false
		}
		if info.Mode().Type() == fs.ModeDir {
			continue
		}
		root, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return false, false
		}
		leadsTo, err := filepath.EvalSymlinks(at)
		if err != nil {
			return false, false
		}
		inside, err := filepath.Rel(root, leadsTo)
		return err != nil || !filepath.IsLocal(inside), false
	}
	return false, true
}

// applyIdentifyPlan is runIdentifyCore for a plan. Of o it reads only apply, only,
// noReport and posterAllowPrivate. It does not change the plan.
func applyIdentifyPlan(ctx context.Context, o identifyOpts, absDir string, w io.Writer) (*identifyResultJSON, error) {
	file := o.planned
	if err := checkPlan(file, "identify"); err != nil {
		return nil, withCode(codeInvalidArgs, err)
	}
	entries, err := pickEntries(o.only, file.Entries, func(e identifyPlanEntry) string { return e.ID })
	if err != nil {
		return nil, err
	}
	if resolved, rerr := filepath.EvalSymlinks(absDir); !samePath(absDir, file.Directory) && (rerr != nil || !samePath(resolved, file.Directory)) {
		return nil, withCode(codeInvalidArgs, fmt.Errorf("--apply-plan: the plan was made for %s, not for %s", file.Directory, absDir))
	}
	if info, err := os.Stat(absDir); err != nil || !info.IsDir() {
		return nil, withCode(codeInvalidArgs, fmt.Errorf("%s is not a directory", absDir))
	}

	a := &identifyPlanApplier{dir: absDir, poster: file.Options.Poster, entries: map[string]*identifyPlanEntry{}, skipped: map[string]planSkip{}}
	videos := make([]string, len(entries))
	folders := map[string]bool{}
	for i := range entries {
		e := &entries[i]
		if dir := path.Dir(e.File); !folders[dir] {
			folders[dir] = true
			if outside, _ := planFolder(absDir, dir); outside {
				return nil, withCode(codeInvalidArgs, fmt.Errorf("--apply-plan: %s leads outside of %s", dir, absDir))
			}
		}
		videos[i] = filepath.Join(absDir, filepath.FromSlash(e.File))
		a.entries[videos[i]] = e
	}
	_, _ = fmt.Fprintf(w, "Plan of %s with %d .nfo files to write, %d to look at\n", file.CreatedAt.Format(time.DateTime+" UTC"), len(file.Entries), len(entries))
	if file.Options.PosterAllowPrivate && !o.posterAllowPrivate && file.Options.Poster {
		fmt.Fprintln(os.Stderr, "warning: the plan was saved with --poster-allow-private, which a plan cannot grant: pass it here too, or posters on private addresses are refused")
	}

	run := identify.Options{
		Apply: o.apply, Force: file.Options.Force, Poster: file.Options.Poster, PosterAllowPrivate: o.posterAllowPrivate, Lookup: a,
	}
	var results []identify.Result
	if o.onFile == nil {
		results = identify.RunContext(ctx, videos, nil, run)
	} else {
		// No two entries write the same .nfo, so they do not need one run.
		for i := range videos {
			for _, r := range identify.RunContext(ctx, videos[i:i+1], nil, run) {
				results = append(results, r)
				o.onFile(entries[i], r, a.skip(r, &entries[i]))
			}
		}
	}
	for i := range results {
		r, e := &results[i], &entries[i]
		if r.Skipped {
			continue
		}
		r.Confidence = match.MatchExact
		if e.Confidence == "substring" {
			r.Confidence = match.MatchSubstring
		}
		for _, s := range e.Sources {
			r.Matched = append(r.Matched, models.Scene{StudioURL: s.StudioURL, ID: s.SceneID, Title: s.Title, URL: s.URL})
		}
	}
	planned := len(results)
	if o.only == nil {
		for _, other := range file.NotMatched {
			v := filepath.Join(absDir, filepath.FromSlash(other.File))
			videos = append(videos, v)
			if ctx.Err() == nil {
				results = append(results, other.result(v))
			}
		}
	}

	o.force, o.poster, o.noReport = file.Options.Force, file.Options.Poster, o.noReport || file.Options.NoReport
	res := buildIdentifyResult(absDir, sceneSource{kind: file.Source.Kind, desc: file.Source.Path}, o, videos, results)
	res.raw, res.absDir, res.poster = results, absDir, o.poster
	res.Plan = file.info(len(file.Entries))
	var report []identify.Result
	for i, r := range results {
		f := &res.Files[i]
		if i >= planned {
			f.joinedJSON = file.NotMatched[i-planned].joinedJSON
			report = append(report, r)
			continue
		}
		e := entries[i]
		f.ID, f.joinedJSON = e.ID, e.joinedJSON
		f.sites = e.Scene.Sites
		if !r.Skipped {
			report = append(report, r)
			continue
		}
		skip := a.skip(r, &e)
		f.Status, f.SkipReason, res.raw[i].SkipReason = skip.status, skip.reason, skip.reason
		res.Stats.Skipped--
		if skip.status == "alreadyApplied" {
			res.Stats.AlreadyApplied++
			continue
		}
		res.Stats.Changed++
		report = append(report, res.raw[i])
	}
	if res.Stats.Matched+res.Stats.Failed == 0 {
		o.noReport = true // nothing was written
	}
	return finishIdentify(ctx, res, report, o)
}

func (n identifyPlanOther) result(videoPath string) identify.Result {
	r := identify.Result{
		VideoPath: videoPath, Confidence: match.MatchNone, Method: n.Method, Reason: n.Reason,
		PossiblePerformers: n.PossiblePerformers, AmbiguousPerformers: n.AmbiguousPerformers,
	}
	switch n.Status {
	case "ambiguous":
		r.Confidence = match.MatchAmbiguous
	case "skipped":
		r.Skipped, r.SkipReason, r.Reason = true, n.Reason, ""
	}
	return r
}
