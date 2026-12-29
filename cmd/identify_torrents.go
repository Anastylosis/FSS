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

	"github.com/Anastylosis/FSS/identify"
	"github.com/Anastylosis/FSS/internal/torrentscene"
)

// loadTorrents reads the torrents of o. The source is set on an error too.
func loadTorrents(ctx context.Context, w io.Writer, o identifyOpts) (identify.Lookup, sceneSource, []torrentProblemJSON, error) {
	set, src, problems, err := loadTorrentSet(ctx, w, o.torrents, o.storeFlags)
	if err != nil {
		return nil, src, problems, err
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
