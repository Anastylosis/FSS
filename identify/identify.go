// Package identify scans a directory of video files, matches each filename
// against previously scraped FSS scene metadata, and writes Kodi-style .nfo
// sidecar files for the matches. It is the engine behind `fss identify`.
package identify

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/mediafetch"
	"github.com/Anastylosis/FSS/internal/videoext"
	"github.com/Anastylosis/FSS/internal/videoprobe"
	"github.com/Anastylosis/FSS/match"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/nfo"
)

// Result holds the outcome of matching a single video file against the scene
// index, or of asking Options.Lookup about it.
type Result struct {
	VideoPath string
	NFOPath   string
	// Confidence is MatchExact for every match that Options.Lookup made.
	Confidence match.MatchConfidence
	Scene      *match.MergedScene
	// Matched holds the stored scenes merged into Scene, so a caller can name
	// them by studio URL and ID. Empty unless a scene matched.
	Matched []models.Scene
	// Undecided holds the stored scenes that fit an ambiguous file.
	Undecided  []models.Scene
	Skipped    bool
	SkipReason string

	// Failed is set when the scene matched but writing the NFO failed;
	// WriteError holds the cause. A failed result is not Skipped.
	Failed     bool
	WriteError error

	// The next four come from Options.Lookup and are empty without it; see
	// Found. Reason is empty for a skipped file, which has SkipReason.
	Method              string
	Reason              string
	PossiblePerformers  []string
	AmbiguousPerformers []string

	// PosterPath is the downloaded poster file, set only with Options.Poster.
	PosterPath string
	// PosterError records why a poster could not be saved. The NFO is still
	// written — a missing poster does not fail the identification.
	PosterError error
}

// Options controls the identify run behaviour.
type Options struct {
	Apply    bool
	Force    bool
	NoReport bool

	// Poster downloads each matched scene's thumbnail to a `-poster` file
	// beside the video and points the NFO at it. Off by default: it is a
	// network fetch per scene against the same hosts a scrape rate-limits.
	//
	// Without it, a scene's thumbnail stays a remote URL — and scraped CDN
	// URLs are frequently signed and short-lived, so the link is often dead
	// by the time a media manager follows it.
	Poster bool

	// PosterAllowPrivate permits poster URLs resolving to private or loopback
	// addresses, for locally-hosted media. See mediafetch.ValidateURL.
	PosterAllowPrivate bool

	// Lookup, when set, decides which scene each video is. The scene index is
	// then not used and may be nil, and ffprobe is not run.
	Lookup Lookup
}

// Lookup finds the scene of a video by other means than its file name and a
// scene index.
type Lookup interface {
	// Lookup is called once per video, and not for one that is skipped because
	// of its .nfo. An error means that this video could not be examined: it is
	// skipped with the error as the reason, unless ctx has ended.
	Lookup(ctx context.Context, videoPath string) (Found, error)
}

// FoundStatus is the kind of answer a Lookup gives.
type FoundStatus string

// The answers. Any other value, the empty one included, means FoundNothing.
const (
	FoundNothing   FoundStatus = "unmatched"
	FoundScene     FoundStatus = "matched"
	FoundAmbiguous FoundStatus = "ambiguous" // several scenes fit
	FoundUnusable  FoundStatus = "skipped"   // recognised, but too little is known to write an .nfo
)

// Found is what a Lookup says about one video.
type Found struct {
	Status FoundStatus
	// Scene is used only with FoundScene. One without a title gets no .nfo.
	Scene *match.MergedScene
	// Method names how the video was recognised, and Reason explains the
	// status. Both are short texts to show to the user.
	Method, Reason string
	// PossiblePerformers may be in the video, and AmbiguousPerformers are names
	// that several people share. They are reported and never written.
	PossiblePerformers, AmbiguousPerformers []string
	// Undecided are the stored scenes that fit, with FoundAmbiguous.
	Undecided []models.Scene
	// KeepName reserves the name of the .nfo for this video even when no scene
	// is found, so that a later one with the same name is skipped, as in a run
	// without a Lookup.
	KeepName bool
	// ScrapedCover says that the cover link of Scene comes from a scraped
	// studio. Otherwise it is private: errors do not show it, and do not advise
	// to scrape the studio again.
	ScrapedCover bool
	// KeepPoster leaves a poster that is there alone, also with Options.Force.
	KeepPoster bool
}

// FindVideos recursively lists all video files under dir. An entry below dir
// that cannot be read is skipped with a warning on stderr; symlinked
// directories inside the tree are not followed. dir itself may be a symlink to
// a directory; returned paths still start with dir as given.
func FindVideos(dir string) ([]string, error) {
	root := dir
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		root = resolved
	}
	var videos []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == root {
				return err
			}
			fmt.Fprintf(os.Stderr, "warning: skipping %s: %v\n", path, err)
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if videoext.Is(filepath.Ext(path)) {
			if rel, rerr := filepath.Rel(root, path); rerr == nil {
				path = filepath.Join(dir, rel)
			}
			videos = append(videos, path)
		}
		return nil
	})
	return videos, err
}

// Run matches each video against the scene index and optionally writes NFO
// sidecar files. It is RunContext with a background context.
func Run(videos []string, idx *match.SceneIndex, opts Options) []Result {
	return RunContext(context.Background(), videos, idx, opts)
}

// RunContext is Run with cancellation, which Options.Poster needs since it
// performs network fetches.
func RunContext(ctx context.Context, videos []string, idx *match.SceneIndex, opts Options) []Result {
	var results []Result
	client := httpx.NewClient(30 * time.Second)

	claimed := map[string]string{}
	for _, vpath := range videos {
		if ctx.Err() != nil {
			break
		}
		basename := filepath.Base(vpath)
		nfoPath := nfoPathFor(vpath)

		if first, dup := claimed[nfoPath]; dup {
			results = append(results, Result{
				VideoPath:  vpath,
				NFOPath:    nfoPath,
				Confidence: match.MatchNone,
				Skipped:    true,
				SkipReason: fmt.Sprintf("same NFO name as %s", filepath.Base(first)),
			})
			continue
		}
		// With a Lookup, a video that is nothing must not keep the name from one
		// that is found, unless the Lookup says so.
		if opts.Lookup == nil {
			claimed[nfoPath] = vpath
		}

		if !opts.Force {
			if _, err := os.Stat(nfoPath); err == nil {
				claimed[nfoPath] = vpath
				results = append(results, Result{
					VideoPath:  vpath,
					NFOPath:    nfoPath,
					Confidence: match.MatchNone,
					Skipped:    true,
					SkipReason: "nfo exists",
				})
				continue
			}
		}

		r := Result{VideoPath: vpath, NFOPath: nfoPath}
		scrapedCover, keepPoster := opts.Lookup == nil, false
		if opts.Lookup != nil {
			found, err := opts.Lookup.Lookup(ctx, vpath)
			if err != nil && ctx.Err() != nil {
				break
			}
			r.setFound(found, err)
			scrapedCover, keepPoster = found.ScrapedCover, found.KeepPoster
			if found.KeepName {
				claimed[nfoPath] = vpath
			}
		} else {
			mr := idx.Match(basename, videoprobe.Duration(ctx, vpath))
			r.Confidence, r.Undecided = mr.Confidence, mr.Undecided
			if mr.Confidence != match.MatchNone && mr.Confidence != match.MatchAmbiguous {
				merged := match.MergeScenes(mr.Scenes, time.Time{})
				r.Scene, r.Matched = &merged, mr.Scenes
			}
		}
		if r.Scene == nil {
			results = append(results, r)
			continue
		}
		claimed[nfoPath] = vpath
		merged := *r.Scene

		if opts.Apply {
			posterRef := ""
			if opts.Poster && merged.Thumbnail != "" {
				existing := ExistingPoster(vpath)
				ref, err := existing, error(nil)
				if existing == "" || opts.Force && !keepPoster {
					link := merged.Thumbnail
					if !scrapedCover {
						link, _, _ = strings.Cut(link, "#") // never sent, but it would be logged
					}
					ref, err = savePoster(ctx, client, vpath, link, opts.PosterAllowPrivate)
					if !scrapedCover {
						err = mediafetch.HideURL(err, link)
					}
					if errors.Is(err, errExpired) && scrapedCover {
						err = fmt.Errorf("%w — re-scrape the studio for a fresh URL", err)
					}
					if err == nil && existing != "" && existing != ref {
						_ = os.Remove(filepath.Join(filepath.Dir(vpath), existing))
					}
				}
				if err != nil {
					r.PosterError = err
				} else {
					posterRef = ref
					r.PosterPath = filepath.Join(filepath.Dir(vpath), ref)
				}
			}
			if err := writeNFO(nfoPath, merged, posterRef, opts.Poster); err != nil {
				r.Failed = true
				r.WriteError = err
			}
		}

		results = append(results, r)
	}

	return results
}

// setFound records the answer of a Lookup.
func (r *Result) setFound(f Found, err error) {
	r.Confidence = match.MatchNone
	if err != nil {
		r.Skipped, r.SkipReason = true, err.Error()
		return
	}
	r.Method, r.Reason = f.Method, f.Reason
	r.PossiblePerformers, r.AmbiguousPerformers = f.PossiblePerformers, f.AmbiguousPerformers
	switch {
	case f.Status == FoundAmbiguous:
		r.Confidence, r.Undecided = match.MatchAmbiguous, f.Undecided
	case f.Status == FoundUnusable:
		r.Skipped, r.SkipReason, r.Reason = true, f.Reason, ""
	case f.Status == FoundScene && f.Scene != nil:
		if strings.TrimSpace(f.Scene.Title) == "" {
			r.Skipped, r.SkipReason, r.Reason = true, "no title found", ""
			return
		}
		r.Confidence, r.Scene = match.MatchExact, f.Scene
	}
}

// Stats aggregates identify results into counts.
type Stats struct {
	Total     int
	Matched   int
	Unmatched int
	Ambiguous int
	Skipped   int
	// Failed counts matched files whose NFO could not be written.
	Failed int
}

// Summarize tallies results into matched/unmatched/ambiguous/skipped counts.
func Summarize(results []Result) Stats {
	var s Stats
	s.Total = len(results)
	for _, r := range results {
		switch {
		case r.Failed:
			s.Failed++
		case r.Skipped:
			s.Skipped++
		case r.Confidence == match.MatchNone:
			s.Unmatched++
		case r.Confidence == match.MatchAmbiguous:
			s.Ambiguous++
		default:
			s.Matched++
		}
	}
	return s
}

// WriteReport writes an fss-report.txt listing unmatched and skipped files.
func WriteReport(dir string, results []Result) error {
	var sb strings.Builder
	sb.WriteString("# FSS Identify Report\n")
	fmt.Fprintf(&sb, "# Generated: %s\n\n", time.Now().UTC().Format(time.RFC3339))

	var unmatched, ambiguous, skipped, failed []string
	for _, r := range results {
		rel, _ := filepath.Rel(dir, r.VideoPath)
		if rel == "" {
			rel = r.VideoPath
		}
		withReason := rel
		if r.Reason != "" {
			withReason = fmt.Sprintf("%s (%s)", rel, r.Reason)
		}
		if r.Failed {
			failed = append(failed, fmt.Sprintf("%s (%v)", rel, r.WriteError))
		} else if r.Skipped {
			skipped = append(skipped, fmt.Sprintf("%s (%s)", rel, r.SkipReason))
		} else if r.Confidence == match.MatchAmbiguous {
			ambiguous = append(ambiguous, withReason)
		} else if r.Confidence == match.MatchNone {
			unmatched = append(unmatched, withReason)
		}
	}

	section := func(title string, files []string) {
		if len(files) == 0 {
			return
		}
		fmt.Fprintf(&sb, "## %s (%d)\n", title, len(files))
		for _, f := range files {
			sb.WriteString(f + "\n")
		}
		sb.WriteString("\n")
	}
	section("Unmatched", unmatched)
	section("Ambiguous", ambiguous)
	section("Skipped", skipped)
	section("Failed", failed)

	if len(unmatched)+len(ambiguous)+len(skipped)+len(failed) == 0 {
		return nil
	}

	return writeShared(filepath.Join(dir, "fss-report.txt"), []byte(sb.String()))
}

// sharedFileMode is the sidecar mode before the umask.
const sharedFileMode = 0o644

// writeShared writes atomically with mode 0644 less the umask: a media server
// reading the sidecars usually runs as another user.
func writeShared(path string, data []byte) error {
	var f *os.File
	var err error
	for i := 0; i < 100; i++ {
		tmp := fmt.Sprintf("%s.%d.tmp", path, time.Now().UnixNano()+int64(i))
		f, err = os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, sharedFileMode)
		if !os.IsExist(err) {
			break
		}
	}
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

func nfoPathFor(videoPath string) string {
	ext := filepath.Ext(videoPath)
	return videoPath[:len(videoPath)-len(ext)] + ".nfo"
}

// writeNFO renders the NFO, resolving what `<thumb>` should point at:
//
//   - posterRef set — a downloaded file, present by definition;
//   - posterWanted but no ref — the download was tried and failed, which
//     proves the remote URL is dead, so no thumb at all;
//   - otherwise — whatever FromMergedScene decides, which keeps the remote
//     URL unless its signed expiry has already passed.
func writeNFO(path string, m match.MergedScene, posterRef string, posterWanted bool) error {
	mov := nfo.FromMergedScene(m)
	switch {
	case posterRef != "":
		mov.Thumbnails = []nfo.Thumb{{Aspect: "poster", URL: posterRef}}
	case posterWanted:
		mov.Thumbnails = nil
	}
	data, err := nfo.Marshal(mov)
	if err != nil {
		return fmt.Errorf("marshalling NFO: %w", err)
	}
	return writeShared(path, data)
}

// ExistingPoster returns the name of a `<basename>-poster.*` file already
// beside videoPath, or "".
func ExistingPoster(videoPath string) string {
	base := filepath.Base(videoPath)
	base = base[:len(base)-len(filepath.Ext(base))]
	for _, ext := range []string{".jpg", ".png", ".webp", ".avif", ".gif"} {
		name := base + "-poster" + ext
		if _, err := os.Stat(filepath.Join(filepath.Dir(videoPath), name)); err == nil {
			return name
		}
	}
	return ""
}

// posterExtensions maps the content types worth saving to a file extension.
// Anything else is refused rather than written under a misleading name.
var posterExtensions = map[string]string{
	"image/jpeg": ".jpg",
	"image/png":  ".png",
	"image/webp": ".webp",
	"image/avif": ".avif",
	"image/gif":  ".gif",
}

var errExpired = errors.New("thumbnail URL signature expired")

// savePoster downloads thumbURL next to videoPath as `<basename>-poster.<ext>`,
// the local-artwork convention Kodi, Jellyfin and Emby all recognise. It
// returns the bare filename, which is what goes in the NFO.
func savePoster(ctx context.Context, client *http.Client, videoPath, thumbURL string, allowPrivate bool) (string, error) {
	if mediafetch.Expired(thumbURL, time.Now()) {
		return "", errExpired
	}
	asset, err := mediafetch.Fetch(ctx, client, thumbURL, allowPrivate)
	if err != nil {
		return "", err
	}

	mediaType := asset.ContentType
	if i := strings.IndexByte(mediaType, ';'); i >= 0 {
		mediaType = mediaType[:i]
	}
	ext, ok := posterExtensions[strings.ToLower(strings.TrimSpace(mediaType))]
	if !ok {
		return "", fmt.Errorf("unexpected content type %q — not writing a poster", asset.ContentType)
	}

	base := filepath.Base(videoPath)
	base = base[:len(base)-len(filepath.Ext(base))]
	name := base + "-poster" + ext
	if err := writeShared(filepath.Join(filepath.Dir(videoPath), name), asset.Data); err != nil {
		return "", fmt.Errorf("writing poster: %w", err)
	}
	return name, nil
}
