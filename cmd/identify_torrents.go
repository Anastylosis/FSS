package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/Anastylosis/FSS/identify"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/internal/torrent"
	"github.com/Anastylosis/FSS/internal/torrentscene"
)

// addTorrentsFlag registers --torrents. It is a StringArray because folder and
// torrent names often hold commas.
func addTorrentsFlag(cmd *cobra.Command) {
	cmd.Flags().StringArray("torrents", nil,
		"use the metadata in .torrent files instead of FSS scenes: a folder, searched recursively, or one file (repeatable; no tracker is contacted)")
}

// torrentsFrom reads --torrents, and which flags given with it only concern
// stored scenes.
func torrentsFrom(cmd *cobra.Command) (paths, storeFlags []string) {
	// GetStringArray would hide an empty value, and the run would then quietly
	// use the stored scenes.
	if v, ok := cmd.Flags().Lookup("torrents").Value.(pflag.SliceValue); ok {
		paths = v.GetSlice()
	}
	for _, name := range []string{
		"json", "dir", "db",
		"from-studio", "from-performer", "from-creator", "creators-dir", "include-deleted",
	} {
		if cmd.Flags().Changed(name) {
			storeFlags = append(storeFlags, name)
		}
	}
	return paths, storeFlags
}

func checkTorrentFlags(o identifyOpts) error {
	for _, p := range o.torrents {
		if p == "" {
			return errors.New("--torrents needs a folder or a .torrent file")
		}
	}
	for _, name := range o.storeFlags {
		switch name {
		case "json", "dir", "db":
			return fmt.Errorf("--torrents cannot be combined with --%s yet", name)
		default:
			return fmt.Errorf("--%s only applies to FSS scenes, which --torrents does not use", name)
		}
	}
	return nil
}

// loadTorrents reads the torrents of o. The source is set on an error too.
func loadTorrents(ctx context.Context, w io.Writer, o identifyOpts) (identify.Lookup, sceneSource, []torrentProblemJSON, error) {
	src := sceneSource{kind: "torrents", desc: hideInfohash(strings.Join(o.torrents, ", "))}
	if err := checkTorrentFlags(o); err != nil {
		return nil, src, nil, withCode(codeInvalidArgs, err)
	}

	_, _ = fmt.Fprintf(w, "Loading torrents... from %s\n", src)
	set, bad, err := torrent.Load(ctx, o.torrents)
	if err != nil {
		return nil, src, nil, codeSourceError(&hiddenHashError{fmt.Errorf("loading torrents: %w", err)})
	}
	var problems []torrentProblemJSON
	for _, p := range bad {
		pj := torrentProblemJSON{Path: hideInfohash(p.Path), Error: hideInfohash(p.Err.Error())}
		problems = append(problems, pj)
		fmt.Fprintf(os.Stderr, "warning: %s: %s\n", pj.Path, pj.Error)
	}
	if len(problems) > 0 {
		fmt.Fprintf(os.Stderr, "warning: skipped %d torrent file(s) or folder(s) that could not be read\n", len(problems))
	}
	if set.Len() == 0 {
		return nil, src, problems, withCode(codeError, fmt.Errorf("no usable torrent with a video found in %s", src))
	}
	return torrentLookup{torrentscene.New(set, nil)}, src, problems, nil
}

// torrentLookup lets identify ask the torrents about a video.
type torrentLookup struct{ resolver *torrentscene.Resolver }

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
	case torrentscene.StatusPack:
		found.Status = identify.FoundUnusable
	case torrentscene.StatusAmbiguous:
		found.Status = identify.FoundAmbiguous
	}
	return found, nil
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

var hexRunRe = lazyre.New(`[0-9A-Fa-f]+`)

// hideInfohash replaces what may be an infohash in a path: some clients name
// torrent files by it.
func hideInfohash(s string) string {
	return hexRunRe.ReplaceAllStringFunc(s, func(run string) string {
		if len(run) == 40 || len(run) == 64 {
			return "<infohash>"
		}
		return run
	})
}

type hiddenHashError struct{ err error }

func (e *hiddenHashError) Error() string { return hideInfohash(e.err.Error()) }
func (e *hiddenHashError) Unwrap() error { return e.err }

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
	// The method already says the first part of the reason.
	if _, note, ok := strings.Cut(r.Reason, "; "); ok {
		_, _ = fmt.Fprintf(w, "             %s\n", note)
	}
}

func renderPerformersToCheck(w io.Writer, r identify.Result) {
	if len(r.PossiblePerformers) > 0 {
		_, _ = fmt.Fprintf(w, "             possible performers, not written: %s\n", strings.Join(r.PossiblePerformers, ", "))
	}
	if len(r.AmbiguousPerformers) > 0 {
		_, _ = fmt.Fprintf(w, "             ambiguous performers, not written: %s\n", strings.Join(r.AmbiguousPerformers, ", "))
	}
}
