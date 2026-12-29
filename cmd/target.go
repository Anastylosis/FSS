package cmd

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// targetScene is the view of a scene the import and revert logic reads,
// independent of the server it came from.
type targetScene struct {
	ID         string
	Title      string
	Details    string
	Date       string // "2006-01-02", or partial as the server stores it
	URLs       []string
	Organized  bool
	Studio     *targetEntity
	Tags       []targetEntity
	Performers []targetEntity
	Files      []targetFile
	// HasExternalID is true when the scene is linked to a stash-box.
	HasExternalID bool
	// HasCover is true when the server holds an uploaded cover that a new
	// upload would destroy. Stash keeps no such distinction and leaves it false.
	HasCover bool
	// UpdatedAt is the server's own time of the last change, as text.
	UpdatedAt string
	// IsClip is true for a part cut from another video: its files are those of
	// the whole.
	IsClip bool
}

type targetEntity struct {
	ID, Name string
}

// targetStudio is a studio as ListStudios returns it.
type targetStudio struct {
	targetEntity
	Aliases []string
}

type targetFile struct {
	Path, Basename string
	Duration       float64
	Size           int64
}

// TagIDs returns an empty, non-nil slice when the scene has no tags.
func (s targetScene) TagIDs() []string {
	ids := make([]string, 0, len(s.Tags))
	for _, t := range s.Tags {
		ids = append(ids, t.ID)
	}
	return ids
}

func (s targetScene) PerformerIDs() []string {
	ids := make([]string, 0, len(s.Performers))
	for _, p := range s.Performers {
		ids = append(ids, p.ID)
	}
	return ids
}

func (s targetScene) PrimaryFile() *targetFile {
	if len(s.Files) == 0 {
		return nil
	}
	return &s.Files[0]
}

// sceneUpdate sets the non-nil fields and leaves the rest alone. URLs, TagIDs
// and PerformerIDs are never set: lists change through the add/remove calls.
type sceneUpdate struct {
	ID           string
	Title        *string
	Details      *string
	Date         *string
	StudioID     *string
	Organized    *bool
	CoverImage   *string // a data URI
	URLs         []string
	TagIDs       []string
	PerformerIDs []string
}

type sceneFilter struct {
	PerformerName string
	StudioName    string
	PathContains  string
	HasExternalID *bool
}

// pushTarget is a server fss pushes scene metadata into.
type pushTarget interface {
	Label() string
	// Noun is what the server calls a scene, plural: "scenes", "videos".
	Noun() string
	SceneURL(id string) string
	Ping(ctx context.Context) error
	// DefiniteRefusal is true when the server answered and said no, so the
	// write did not happen.
	DefiniteRefusal(err error) bool

	// ListScenes returns the first top scenes and the total that match, or
	// every match when top is 0, reporting progress as it pages.
	ListScenes(ctx context.Context, f sceneFilter, top int, progress func(fetched, total int)) ([]targetScene, int, error)
	// ListScenesPage returns up to limit scenes from offset on, in the order of
	// ListScenes, and the total that match. It reads no more pages than that
	// needs. Tags may lack their names.
	ListScenesPage(ctx context.Context, f sceneFilter, offset, limit int) ([]targetScene, int, error)
	GetScene(ctx context.Context, id string) (targetScene, bool, error)
	// CoverStored asks whether the server keeps any cover for s, one it made
	// itself included.
	CoverStored(ctx context.Context, s targetScene) (bool, error)
	// ListPerformers and ListStudios return all of them.
	ListPerformers(ctx context.Context, progress func(fetched, total int)) ([]targetPerformer, error)
	ListStudios(ctx context.Context) ([]targetStudio, error)
	UpdateScene(ctx context.Context, u sceneUpdate) error
	ClearSceneFields(ctx context.Context, id string, fields ...string) error

	AddSceneURLs(ctx context.Context, urls []string, sceneID string) error
	AddSceneTags(ctx context.Context, tagIDs []string, sceneID string) error
	AddScenePerformers(ctx context.Context, perfIDs []string, sceneID string) error
	RemoveSceneURLs(ctx context.Context, urls []string, sceneID string) error
	RemoveSceneTags(ctx context.Context, tagIDs []string, sceneID string) error
	RemoveScenePerformers(ctx context.Context, perfIDs []string, sceneID string) error

	FindTag(ctx context.Context, name string) (string, bool, error)
	FindTagByAlias(ctx context.Context, alias string) (string, bool, error)
	FindPerformer(ctx context.Context, name string) (string, bool, error)
	FindStudio(ctx context.Context, name string) (string, bool, error)
	// Create* may return an existing entity's id with errEntityExists when the
	// name was taken by the time it was created; that entity is not the run's.
	CreateTag(ctx context.Context, name string) (string, error)
	CreatePerformer(ctx context.Context, name string) (string, error)
	CreateStudio(ctx context.Context, name string) (string, error)
	DeleteTag(ctx context.Context, id string) error
	DeletePerformer(ctx context.Context, id string) error
	DeleteStudio(ctx context.Context, id string) error
	// TagKept says why the tag that a run created under name must stay: it is in
	// use or was changed since. It is empty for a tag that may be deleted.
	TagKept(ctx context.Context, id, name string) (reason string, err error)
	GetTag(ctx context.Context, id string) (name string, aliases []string, found bool, err error)
	GetPerformer(ctx context.Context, id string) (name string, aliases []string, found bool, err error)
	GetStudio(ctx context.Context, id string) (name string, aliases []string, found bool, err error)
}

// unknownFilterNameError marks a ListScenes failure caused by a filter naming
// a performer or studio the server does not have. Its text is the server's.
type unknownFilterNameError struct{ err error }

func (e *unknownFilterNameError) Error() string { return e.err.Error() }
func (e *unknownFilterNameError) Unwrap() error { return e.err }

// errEntityExists comes back from a Create* call, with the id, when someone
// else created the entity first.
var errEntityExists = errors.New("created meanwhile by someone else")

// coverPendingError is an UpdateScene failure in the scalar update when a
// cover was to follow: the cover was not uploaded, whatever the update did.
type coverPendingError struct{ err error }

func (e *coverPendingError) Error() string { return e.err.Error() }
func (e *coverPendingError) Unwrap() error { return e.err }

// coverUploadError is an UpdateScene failure confined to the cover: the
// scalar fields were written.
type coverUploadError struct{ err error }

func (e *coverUploadError) Error() string { return e.err.Error() }
func (e *coverUploadError) Unwrap() error { return e.err }

// singular is a target's Noun for one: "scene", "video".
func singular(t pushTarget) string { return strings.TrimSuffix(t.Noun(), "s") }

// completeList reads a whole list from a server without repeated items. A page
// that repeats one can have skipped another, so a list with fewer items than
// the server counts is read once more, and is an error if that does not help.
func completeList[T any](ctx context.Context, what string, id func(T) string, progress func(fetched, total int),
	read func(progress func(fetched, total int)) ([]T, error),
) ([]T, error) {
	var got, want int
	for range 2 {
		want = 0
		list, err := read(func(fetched, total int) {
			want = total
			if progress != nil {
				progress(fetched, total)
			}
		})
		if err != nil {
			return nil, err
		}
		seen := map[string]bool{}
		out := make([]T, 0, len(list))
		for _, item := range list {
			if !seen[id(item)] {
				seen[id(item)] = true
				out = append(out, item)
			}
		}
		if got = len(out); got >= want {
			return out, nil
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	return nil, fmt.Errorf("the server listed only %d of its %d %s, twice; try again when nothing else changes them", got, want, what)
}
