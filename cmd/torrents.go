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

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/internal/torrent"
	"github.com/Anastylosis/FSS/internal/torrentscene"
	"github.com/Anastylosis/FSS/match"
)

// What identify and the server imports share for --torrents.

// addTorrentsFlag registers --torrents. It is a StringArray because folder and
// torrent names often hold commas.
func addTorrentsFlag(cmd *cobra.Command) {
	cmd.Flags().StringArray("torrents", nil,
		"use the metadata in .torrent files instead of FSS scenes, or to complete those of an explicit --json, --dir or --db: a folder, searched recursively, or one file (repeatable; no tracker is contacted)")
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

func checkTorrentFlags(paths, storeFlags []string, src sourceOpts) error {
	for _, p := range paths {
		if p == "" {
			return errors.New("--torrents needs a folder or a .torrent file")
		}
	}
	// Without a value, each of these would fall back to a source nobody named.
	empty := map[string]bool{"json": len(src.jsonFiles) == 0, "dir": src.dir == "", "db": src.db != nil && *src.db == ""}
	filter := ""
	for _, name := range storeFlags {
		noValue, isSource := empty[name]
		switch {
		case isSource && noValue:
			return fmt.Errorf("--%s needs a value when it is combined with --torrents", name)
		case !isSource && filter == "":
			filter = name
		}
	}
	if filter != "" && !namesSource(src) {
		return fmt.Errorf("--%s only applies to stored scenes: with --torrents, it needs --json, --dir or --db", filter)
	}
	return nil
}

// namesSource reports whether o itself says where stored scenes are, so that
// the configured out_dir is not needed.
func namesSource(o sourceOpts) bool {
	return len(o.jsonFiles) > 0 || o.dir != "" || o.db != nil
}

// loadStored reads the stored scenes to join with torrents. It gives nil when o
// names no source.
func loadStored(c *config.Config, o sourceOpts, w io.Writer) (*torrentscene.Stored, sceneSource, error) {
	if !namesSource(o) {
		return nil, sceneSource{}, nil
	}
	scenes, src, err := loadScenesTo(c, o, w)
	if err != nil {
		return nil, src, err
	}
	return torrentscene.NewStored(scenes), src, nil
}

// loadStoredAndSaved is loadStored that also returns the torrent data in the
// database of o, nil when there is none.
func loadStoredAndSaved(c *config.Config, o sourceOpts, w io.Writer) (*torrentscene.Stored, sceneSource, *torrentscene.Saved, error) {
	if !namesSource(o) {
		return nil, sceneSource{}, nil, nil
	}
	scenes, src, saved, err := loadWithSaved(c, o, w)
	if err != nil {
		return nil, src, nil, err
	}
	if len(scenes) == 0 {
		return nil, src, saved, nil
	}
	return torrentscene.NewStored(scenes), src, saved, nil
}

// joinedJSON says where the fields of one scene came from. It is empty unless
// torrents are combined with stored scenes.
type joinedJSON struct {
	StoredMatch string   `json:"storedMatch,omitempty"`
	StoredNote  string   `json:"storedNote,omitempty"`
	FromStored  []string `json:"fromStored,omitempty"`
	FromTorrent []string `json:"fromTorrent,omitempty"`

	sites []string
}

var joinedFields = []string{"title", "details", "date", "urls", "tags", "performers", "studio", "cover"}

// newJoined sorts the fields that has names by their source.
func newJoined(out torrentscene.Outcome, has func(field string) bool) joinedJSON {
	j := joinedJSON{StoredMatch: string(out.Stored), StoredNote: out.StoredNote}
	if out.Stored != "" {
		j.sites = out.Scene.Sites
	}
	for _, field := range joinedFields {
		switch {
		case !has(field):
		case out.FromTorrent[field]:
			j.FromTorrent = append(j.FromTorrent, field)
		default:
			j.FromStored = append(j.FromStored, field)
		}
	}
	return j
}

// sceneHas reports which fields of a scene are filled.
func sceneHas(m *match.MergedScene) func(field string) bool {
	set := map[string]bool{
		"title": m.Title != "", "details": m.Description != "", "date": !m.Date.IsZero(),
		"urls": len(m.URLs) > 0, "tags": len(m.Tags)+len(m.Categories) > 0,
		"performers": len(m.Performers) > 0, "studio": m.Studio != "", "cover": m.Thumbnail != "",
	}
	return func(field string) bool { return set[field] }
}

func (j joinedJSON) render(w io.Writer) {
	if len(j.FromStored) > 0 {
		how := ""
		if j.StoredMatch == string(torrentscene.StoredByTitle) {
			how = ", found by the torrent's title"
		}
		_, _ = fmt.Fprintf(w, "             from the stored scene (%s%s): %s\n", strings.Join(j.sites, " + "), how, strings.Join(j.FromStored, ", "))
	}
	if len(j.FromTorrent) > 0 {
		_, _ = fmt.Fprintf(w, "             from the torrent: %s\n", strings.Join(j.FromTorrent, ", "))
	}
	if j.StoredNote != "" {
		_, _ = fmt.Fprintf(w, "             a stored scene was not used: %s\n", j.StoredNote)
	}
}

// methodLabel names how a video was recognised.
func methodLabel(method string) string {
	if method == "" {
		return "STORED" // no torrent has it
	}
	return strings.ToUpper(method)
}

// loadTorrentSet reads the torrents. The source is set on an error too.
func loadTorrentSet(ctx context.Context, w io.Writer, paths, storeFlags []string, stored sourceOpts) (*torrent.Set, sceneSource, []torrentProblemJSON, error) {
	src := sceneSource{kind: "torrents", desc: hideInfohash(strings.Join(paths, ", "))}
	if err := checkTorrentFlags(paths, storeFlags, stored); err != nil {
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
