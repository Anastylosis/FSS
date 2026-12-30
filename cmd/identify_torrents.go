package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/identify"
	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/torrent"
	"github.com/Anastylosis/FSS/internal/torrentscene"
	"github.com/Anastylosis/FSS/internal/videoprobe"
	"github.com/Anastylosis/FSS/match"
	"github.com/Anastylosis/FSS/models"
)

// identifyTorrents is what a run with --torrents works from.
type identifyTorrents struct {
	lookup         *torrentLookup
	src            sceneSource
	problems       []torrentProblemJSON
	performersFrom *performersFromJSON
}

func checkPerformersFrom(o identifyOpts) error {
	switch {
	case o.performersFrom == nil:
		return nil
	case *o.performersFrom != "stash" && *o.performersFrom != "cove":
		return errors.New("--performers-from needs one of: stash, cove")
	case len(o.torrents) == 0 && o.src.db == nil:
		return errors.New("--performers-from needs --torrents")
	}
	return nil
}

// loadTorrents reads the torrents of o, then the performers of the server it
// names. The source is set on an error too.
func loadTorrents(ctx context.Context, w io.Writer, c *config.Config, o identifyOpts) (identifyTorrents, error) {
	var t identifyTorrents
	set, src, problems, err := loadTorrentSet(ctx, w, o.torrents, o.storeFlags, o.src)
	t.src, t.problems = src, problems
	if err != nil {
		return t, err
	}
	stored, storedSource, saved, err := loadStoredAndSaved(c, o.src, w)
	if err != nil {
		return t, err
	}
	lookup := &torrentLookup{stored: stored, storedSource: storedSource, saved: saved, joined: map[string]joinedVideo{}}
	err = t.finish(ctx, w, c, o, lookup, set)
	return t, err
}

// lookupSaved is loadTorrents for a run without --torrents, on a database that
// holds torrent data.
func lookupSaved(ctx context.Context, w io.Writer, c *config.Config, o identifyOpts, scenes []models.Scene, saved []*torrent.Torrent) (identifyTorrents, error) {
	var t identifyTorrents
	lookup := &torrentLookup{stored: torrentscene.NewStored(scenes), saved: saved, storedFirst: true, joined: map[string]joinedVideo{}}
	err := t.finish(ctx, w, c, o, lookup, nil)
	return t, err
}

// finish reads the performers of the server o names, and sets t.lookup.
func (t *identifyTorrents) finish(ctx context.Context, w io.Writer, c *config.Config, o identifyOpts, lookup *torrentLookup, set *torrent.Set) error {
	if o.performersFrom == nil {
		lookup.resolver = torrentscene.NewWithStored(set, lookup.saved, nil)
		t.lookup = lookup
		return nil
	}

	var target pushTarget
	unreachable := codeStashUnreachable
	if *o.performersFrom == "cove" {
		target, unreachable = newCoveTargetFor(c, coveOpts{}), codeCoveUnreachable
	} else {
		target = newStashTargetFor(c, stashOpts{})
	}
	if err := connectTarget(ctx, target, unreachable, w); err != nil {
		return err
	}
	people, err := loadKnownPerformers(ctx, target, w)
	if err != nil {
		return err
	}
	t.performersFrom = &performersFromJSON{Server: *o.performersFrom, Count: len(people.people)}
	lookup.resolver, lookup.people = torrentscene.NewWithStored(set, lookup.saved, people.matcher), people
	t.lookup = lookup
	return nil
}

// torrentLookup lets identify ask the torrents about a video. people is nil
// without --performers-from.
type torrentLookup struct {
	resolver *torrentscene.Resolver
	people   *knownPerformers

	// stored is nil unless a source of stored scenes is given. joined then says,
	// by path, what they gave.
	stored       *torrentscene.Stored
	storedSource sceneSource
	joined       map[string]joinedVideo

	// saved holds the torrents stored in the database.
	saved []*torrent.Torrent
	// torrentCover holds the videos whose cover link comes from a torrent.
	torrentCover map[string]bool
	// storedFirst: the run goes by the stored scenes, as one without torrents
	// does, and torrent data only completes them. stored is then not nil.
	storedFirst bool
}

type joinedVideo struct {
	joinedJSON
	scenes     []models.Scene
	confidence match.MatchConfidence
}

func (l *torrentLookup) Lookup(ctx context.Context, videoPath string) (identify.Found, error) {
	if l.storedFirst {
		return l.completeStored(ctx, videoPath)
	}
	info, err := os.Stat(videoPath)
	if err != nil {
		return identify.Found{}, unreadableVideo(err)
	}
	if !info.Mode().IsRegular() { // opening a pipe would block
		return identify.Found{}, unreadableVideo(errors.New("not a regular file"))
	}
	video := torrentscene.Video{
		Name: filepath.Base(videoPath),
		Size: info.Size(),
		Open: func() (io.ReadSeekCloser, error) { return os.Open(videoPath) },
	}
	if len(l.saved) > 0 {
		video.DurationSec = videoprobe.Duration(ctx, videoPath)
	}
	out, err := l.resolver.Resolve(ctx, video)
	if err != nil {
		if ctx.Err() != nil {
			return identify.Found{}, ctx.Err()
		}
		return identify.Found{}, unreadableVideo(err)
	}
	if l.stored != nil {
		if len(l.saved) == 0 {
			video.DurationSec = videoprobe.Duration(ctx, videoPath)
		}
		if ctx.Err() != nil {
			return identify.Found{}, ctx.Err()
		}
		out = l.resolver.Join(l.stored, video, out)
	}
	return l.found(videoPath, out), nil
}

// completeStored looks a video up as a run without torrents does, so one that
// cannot be read is still matched by its name.
func (l *torrentLookup) completeStored(ctx context.Context, videoPath string) (identify.Found, error) {
	video := torrentscene.Video{Name: filepath.Base(videoPath), DurationSec: videoprobe.Duration(ctx, videoPath)}
	if info, err := os.Stat(videoPath); err == nil && info.Mode().IsRegular() {
		video.Size = info.Size()
	}
	out, err := l.resolver.Resolve(ctx, video)
	if err != nil {
		return identify.Found{}, err // that of ctx
	}
	out = l.resolver.Complete(l.stored, video, out)
	if out.Method == "" {
		out.Reason = "" // no torrent has it, so there is nothing new to say
	}
	return l.found(videoPath, out), nil
}

// restoreMatches gives the results that a stored scene is part of the match a
// run without torrents reports.
func (l *torrentLookup) restoreMatches(results []identify.Result) {
	for i := range results {
		r := &results[i]
		if j := l.joined[r.VideoPath]; r.Scene != nil && len(j.scenes) > 0 {
			r.Confidence, r.Matched = j.confidence, j.scenes
		}
	}
}

func (l *torrentLookup) found(videoPath string, out torrentscene.Outcome) identify.Found {
	found := identify.Found{
		Status:              identify.FoundNothing,
		Scene:               out.Scene,
		Method:              string(out.Method),
		Reason:              out.Reason,
		PossiblePerformers:  out.Possible,
		AmbiguousPerformers: out.Ambiguous,
		Undecided:           out.Undecided,
	}
	// Otherwise the run reports what one without torrents does.
	byTorrent := !l.storedFirst || out.Method != ""
	found.KeepName = l.storedFirst && (out.Method == "" || out.Status == torrentscene.StatusUnverified)
	found.ScrapedCover = out.Stored != "" && !out.FromTorrent["cover"]
	if !found.ScrapedCover {
		if l.torrentCover == nil {
			l.torrentCover = map[string]bool{}
		}
		l.torrentCover[videoPath] = true
	}
	switch out.Status {
	case torrentscene.StatusMatched:
		found.Status = identify.FoundScene
		if l.people != nil && byTorrent {
			l.settle(&found, out.FromTorrent["tags"])
		}
	case torrentscene.StatusPack:
		found.Status = identify.FoundUnusable
	case torrentscene.StatusAmbiguous:
		found.Status = identify.FoundAmbiguous
	}
	if l.stored != nil {
		j := joinedVideo{joinedJSON: joinedJSON{StoredNote: out.StoredNote}, scenes: out.StoredScenes, confidence: out.StoredConfidence}
		if found.Scene != nil && byTorrent {
			j.joinedJSON = newJoined(out, sceneHas(found.Scene))
		}
		l.joined[videoPath] = j
	}
	return found
}

// settle decides about the performers as the server imports do. Tags of a
// torrent lose the names of people; those of a stored scene stay as they are.
func (l *torrentLookup) settle(found *identify.Found, torrentTags bool) {
	names := [][]string{found.Scene.Performers, found.PossiblePerformers, found.AmbiguousPerformers}
	settled := l.people.settle(names[0], names[1], names[2])
	scene := *found.Scene
	if torrentTags {
		scene.Tags = slices.DeleteFunc(slices.Clone(scene.Tags), func(tag string) bool {
			return l.people.sameAsAny(tag, names...)
		})
	}
	scene.Performers = nil
	for _, p := range settled.write {
		scene.Performers = append(scene.Performers, p.Name)
	}
	found.Scene, found.PossiblePerformers, found.AmbiguousPerformers = &scene, settled.possible, settled.ambiguous
}

// unreadableVideo drops the full path that an os error repeats: the result
// already names the file.
func unreadableVideo(err error) error {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		err = pathErr.Err
	}
	if errors.Is(err, torrentscene.ErrUnreadable) {
		return err
	}
	return fmt.Errorf("%w: %w", torrentscene.ErrUnreadable, err)
}

// renderLookupMatch prints a match with what a person needs to judge it.
func renderLookupMatch(w io.Writer, rel string, r identify.Result) {
	_, _ = fmt.Fprintf(w, "  %-10s %-50s  →  %q", methodLabel(r.Method), rel, r.Scene.Title)
	var about []string
	if r.Scene.Studio != "" {
		about = append(about, r.Scene.Studio)
	}
	if !r.Scene.Date.IsZero() {
		about = append(about, r.Scene.Date.Format(time.DateOnly))
	}
	if about = append(about, r.Scene.Performers...); len(about) > 0 {
		_, _ = fmt.Fprintf(w, " (%s)", strings.Join(about, ", "))
	}
	_, _ = fmt.Fprintln(w)
	renderReasonNote(w, r.Method, r.Reason)
}
