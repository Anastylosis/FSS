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
	"github.com/Anastylosis/FSS/internal/torrentscene"
)

// identifyTorrents is what a run with --torrents works from.
type identifyTorrents struct {
	lookup         identify.Lookup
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
	case len(o.torrents) == 0:
		return errors.New("--performers-from needs --torrents")
	}
	return nil
}

// loadTorrents reads the torrents of o, then the performers of the server it
// names. The source is set on an error too.
func loadTorrents(ctx context.Context, w io.Writer, c *config.Config, o identifyOpts) (identifyTorrents, error) {
	var t identifyTorrents
	set, src, problems, err := loadTorrentSet(ctx, w, o.torrents, o.storeFlags)
	t.src, t.problems = src, problems
	if err != nil {
		return t, err
	}
	if o.performersFrom == nil {
		t.lookup = torrentLookup{resolver: torrentscene.New(set, nil)}
		return t, nil
	}

	var target pushTarget
	unreachable := codeStashUnreachable
	if *o.performersFrom == "cove" {
		target, unreachable = newCoveTargetFor(c, coveOpts{}), codeCoveUnreachable
	} else {
		target = newStashTargetFor(c, stashOpts{})
	}
	if err := connectTarget(ctx, target, unreachable, w); err != nil {
		return t, err
	}
	people, err := loadKnownPerformers(ctx, target, w)
	if err != nil {
		return t, err
	}
	t.performersFrom = &performersFromJSON{Server: *o.performersFrom, Count: len(people.people)}
	t.lookup = torrentLookup{resolver: torrentscene.New(set, people.matcher), people: people}
	return t, nil
}

// torrentLookup lets identify ask the torrents about a video. people is nil
// without --performers-from.
type torrentLookup struct {
	resolver *torrentscene.Resolver
	people   *knownPerformers
}

func (l torrentLookup) Lookup(ctx context.Context, videoPath string) (identify.Found, error) {
	info, err := os.Stat(videoPath)
	if err != nil {
		return identify.Found{}, unreadableVideo(err)
	}
	if !info.Mode().IsRegular() { // opening a pipe would block
		return identify.Found{}, unreadableVideo(errors.New("not a regular file"))
	}
	out, err := l.resolver.Resolve(ctx, torrentscene.Video{
		Name: filepath.Base(videoPath),
		Size: info.Size(),
		Open: func() (io.ReadSeekCloser, error) { return os.Open(videoPath) },
	})
	if err != nil {
		if ctx.Err() != nil {
			return identify.Found{}, ctx.Err()
		}
		return identify.Found{}, unreadableVideo(err)
	}
	found := identify.Found{
		Status:              identify.FoundNothing,
		Scene:               out.Scene,
		Method:              string(out.Method),
		Reason:              out.Reason,
		PossiblePerformers:  out.Possible,
		AmbiguousPerformers: out.Ambiguous,
	}
	switch out.Status {
	case torrentscene.StatusMatched:
		found.Status = identify.FoundScene
		if l.people != nil {
			l.settle(&found)
		}
	case torrentscene.StatusPack:
		found.Status = identify.FoundUnusable
	case torrentscene.StatusAmbiguous:
		found.Status = identify.FoundAmbiguous
	}
	return found, nil
}

// settle decides about the performers as the server imports do.
func (l torrentLookup) settle(found *identify.Found) {
	names := [][]string{found.Scene.Performers, found.PossiblePerformers, found.AmbiguousPerformers}
	settled := l.people.settle(names[0], names[1], names[2])
	scene := *found.Scene
	scene.Tags = slices.DeleteFunc(slices.Clone(scene.Tags), func(tag string) bool {
		return l.people.sameAsAny(tag, names...)
	})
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
	_, _ = fmt.Fprintf(w, "  %-10s %-50s  →  %q", strings.ToUpper(r.Method), rel, r.Scene.Title)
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
