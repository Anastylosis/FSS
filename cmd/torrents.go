package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/internal/torrent"
)

// What identify and the server imports share for --torrents.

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

func checkTorrentFlags(paths, storeFlags []string) error {
	for _, p := range paths {
		if p == "" {
			return errors.New("--torrents needs a folder or a .torrent file")
		}
	}
	for _, name := range storeFlags {
		switch name {
		case "json", "dir", "db":
			return fmt.Errorf("--torrents cannot be combined with --%s yet", name)
		default:
			return fmt.Errorf("--%s only applies to FSS scenes, which --torrents does not use", name)
		}
	}
	return nil
}

// loadTorrentSet reads the torrents. The source is set on an error too.
func loadTorrentSet(ctx context.Context, w io.Writer, paths, storeFlags []string) (*torrent.Set, sceneSource, []torrentProblemJSON, error) {
	src := sceneSource{kind: "torrents", desc: hideInfohash(strings.Join(paths, ", "))}
	if err := checkTorrentFlags(paths, storeFlags); err != nil {
		return nil, src, nil, withCode(codeInvalidArgs, err)
	}

	_, _ = fmt.Fprintf(w, "Loading torrents... from %s\n", src)
	set, bad, err := torrent.Load(ctx, paths)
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
	return set, src, problems, nil
}

var hashRunRe = lazyre.New(`[0-9A-Fa-f]{40,}|[A-Z2-7]{32,}`)

// hideInfohash replaces what may be an infohash in a path: some clients name
// torrent files by it.
func hideInfohash(s string) string {
	return hashRunRe.Regexp().ReplaceAllString(s, "<infohash>")
}

type hiddenHashError struct{ err error }

func (e *hiddenHashError) Error() string { return hideInfohash(e.err.Error()) }
func (e *hiddenHashError) Unwrap() error { return e.err }

// renderReasonNote prints the part of a reason that the method does not say.
func renderReasonNote(w io.Writer, method, reason string) {
	_, note, ok := strings.Cut(reason, "; ")
	if method == string(torrent.MethodSize) {
		note, ok = reason, true
	}
	if ok {
		_, _ = fmt.Fprintf(w, "             %s\n", note)
	}
}

func renderPerformersToCheck(w io.Writer, possible, ambiguous []string) {
	if len(possible) > 0 {
		_, _ = fmt.Fprintf(w, "             possible performers, not written: %s\n", strings.Join(possible, ", "))
	}
	if len(ambiguous) > 0 {
		_, _ = fmt.Fprintf(w, "             ambiguous performers, not written: %s\n", strings.Join(ambiguous, ", "))
	}
}
