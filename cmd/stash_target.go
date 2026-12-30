package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	stash "github.com/Anastylosis/stash-go"
	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/httpx"
)

// keyOnCommandLine marks a key typed as --api-key, the only case worth the
// shell-history warning; an MCP client passes it over the protocol.
type stashOpts struct {
	url, apiKey      string
	keyOnCommandLine bool
}

func stashOptsFrom(cmd *cobra.Command) stashOpts {
	var o stashOpts
	o.url, _ = cmd.Flags().GetString("url")
	o.apiKey, _ = cmd.Flags().GetString("api-key")
	o.keyOnCommandLine = o.apiKey != ""
	return o
}

func stashURLFor(c *config.Config, o stashOpts) string {
	u := o.url
	if u == "" && c != nil {
		u = c.Stash.URL
	}
	warnIfRemoteStash(u)
	return u
}

func stashAPIKeyFor(c *config.Config, o stashOpts) string {
	if o.apiKey != "" {
		if !o.keyOnCommandLine {
			return o.apiKey
		}
		apiKeyFlagOnce.Do(func() {
			fmt.Fprintln(os.Stderr, "[warn] --api-key is visible in shell history and process listings; prefer FSS_STASH_API_KEY env var or stash.api_key in config.yaml")
		})
		return o.apiKey
	}
	if env := os.Getenv("FSS_STASH_API_KEY"); env != "" {
		return env
	}
	if c == nil {
		return ""
	}
	return c.Stash.APIKey
}

// stashClientFor builds the client on fss's pooled, retrying transport rather
// than the library's plain default.
func stashClientFor(c *config.Config, o stashOpts) *stash.Client {
	return stash.NewClient(stashURLFor(c, o),
		stash.WithAPIKey(stashAPIKeyFor(c, o)),
		stash.WithHTTPClient(httpx.NewGraphQLRetryClient(stashRequestTimeout)),
	)
}

// newStashTargetFor builds the Stash push target from resolved options.
func newStashTargetFor(c *config.Config, o stashOpts) stashTarget {
	return newStashTarget(stashClientFor(c, o), stashURLFor(c, o))
}

// stashTarget adapts a stash-go client to pushTarget. base is the server URL
// scene links are built on.
type stashTarget struct {
	c    *stash.Client
	base string
}

var _ pushTarget = stashTarget{}

func newStashTarget(c *stash.Client, base string) stashTarget {
	return stashTarget{c: c, base: base}
}

func (stashTarget) Label() string { return "Stash" }

func (stashTarget) Noun() string { return "scenes" }

func (t stashTarget) SceneURL(id string) string { return t.base + "/scenes/" + id }

func (t stashTarget) Ping(ctx context.Context) error { return t.c.Ping(ctx) }

func (stashTarget) DefiniteRefusal(err error) bool {
	var api *stash.APIError
	if errors.As(err, &api) {
		return true
	}
	var httpErr *stash.HTTPError
	return errors.As(err, &httpErr) && httpErr.StatusCode >= 400 && httpErr.StatusCode < 500
}

func (t stashTarget) ListScenes(ctx context.Context, f sceneFilter, top int, progress func(fetched, total int)) ([]targetScene, int, error) {
	filter := stashSceneFilter(f)
	var scenes []stash.Scene
	var total int
	var err error
	if top > 0 {
		scenes, total, err = t.c.FindScenes(ctx, filter, 1, top)
	} else {
		scenes, err = t.c.FindAllScenes(ctx, filter, progress)
		total = len(scenes)
	}
	return fromStashScenes(scenes, total, err)
}

func (t stashTarget) ListScenesPage(ctx context.Context, f sceneFilter, offset, limit int) ([]targetScene, int, error) {
	filter := stashSceneFilter(f)
	return fromStashScenes(fetchWindow(offset, limit, func(page, perPage int) ([]stash.Scene, int, error) {
		return t.c.FindScenes(ctx, filter, page, perPage)
	}))
}

func stashSceneFilter(f sceneFilter) stash.SceneFilter {
	return stash.SceneFilter{
		PerformerName: f.PerformerName,
		StudioName:    f.StudioName,
		PathContains:  f.PathContains,
		HasStashID:    f.HasExternalID,
	}
}

func fromStashScenes(scenes []stash.Scene, total int, err error) ([]targetScene, int, error) {
	if err != nil {
		if errors.Is(err, stash.ErrPerformerNotFound) || errors.Is(err, stash.ErrStudioNotFound) {
			err = &unknownFilterNameError{err}
		}
		return nil, total, err
	}
	out := make([]targetScene, len(scenes))
	for i := range scenes {
		out[i] = fromStashScene(&scenes[i])
	}
	return out, total, nil
}

func (t stashTarget) GetScene(ctx context.Context, id string) (targetScene, bool, error) {
	s, found, err := t.c.FindScene(ctx, id)
	if err != nil || !found {
		return targetScene{}, found, err
	}
	return fromStashScene(s), true, nil
}

// CoverStored uses Stash's own filter: a scene has a screenshot URL whether or
// not a cover is stored.
func (t stashTarget) CoverStored(ctx context.Context, s targetScene) (bool, error) {
	id, err := strconv.Atoi(s.ID)
	if err != nil {
		return false, fmt.Errorf("%q is not a Stash id", s.ID)
	}
	without, _, err := t.c.FindScenesSelecting(ctx, stash.SceneFilter{
		Missing:  "cover",
		Criteria: map[string]any{"id": map[string]any{"value": id, "modifier": "EQUALS"}},
	}, " id", 1, 1)
	if err != nil {
		return false, err
	}
	return len(without) != 1 || without[0].ID != s.ID, nil
}

// WithoutCover lists the scenes with no stored cover, by the same filter.
func (t stashTarget) WithoutCover(ctx context.Context) (map[string]bool, error) {
	list, err := completeList(ctx, "scenes without a cover", func(s stash.Scene) string { return s.ID }, nil,
		func(progress func(fetched, total int)) ([]stash.Scene, error) {
			return t.c.FindAllScenesSelecting(ctx, stash.SceneFilter{Missing: "cover"}, " id", 1000, progress)
		})
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(list))
	for _, s := range list {
		out[s.ID] = true
	}
	return out, nil
}

func (t stashTarget) ListPerformers(ctx context.Context, progress func(fetched, total int)) ([]targetPerformer, error) {
	list, err := completeList(ctx, "performers", func(p stash.Performer) string { return p.ID }, progress,
		func(progress func(fetched, total int)) ([]stash.Performer, error) {
			return t.c.FindAllPerformers(ctx, stash.PerformerFilter{}, progress)
		})
	if err != nil {
		return nil, err
	}
	out := make([]targetPerformer, len(list))
	for i, p := range list {
		out[i] = targetPerformer{ID: p.ID, Name: p.Name, Disambiguation: p.Disambiguation, Aliases: p.Aliases, Ignored: p.IgnoreAutoTag, URLs: p.URLs}
	}
	return out, nil
}

func (t stashTarget) ListStudios(ctx context.Context) ([]targetStudio, error) {
	list, err := completeList(ctx, "studios", func(s stash.Studio) string { return s.ID }, nil,
		func(progress func(fetched, total int)) ([]stash.Studio, error) {
			return t.c.FindAllStudios(ctx, stash.StudioFilter{}, progress)
		})
	if err != nil {
		return nil, err
	}
	out := make([]targetStudio, len(list))
	for i, s := range list {
		out[i] = targetStudio{targetEntity{ID: s.ID, Name: s.Name}, s.Aliases}
	}
	return out, nil
}

func (t stashTarget) UpdateScene(ctx context.Context, u sceneUpdate) error {
	return t.c.UpdateScene(ctx, stash.SceneUpdate{
		ID:           u.ID,
		Title:        u.Title,
		Details:      u.Details,
		Date:         u.Date,
		StudioID:     u.StudioID,
		Organized:    u.Organized,
		CoverImage:   u.CoverImage,
		URLs:         u.URLs,
		TagIDs:       u.TagIDs,
		PerformerIDs: u.PerformerIDs,
	})
}

func (t stashTarget) ClearSceneFields(ctx context.Context, id string, fields ...string) error {
	return t.c.ClearSceneFields(ctx, id, fields...)
}

func (t stashTarget) AddSceneURLs(ctx context.Context, urls []string, sceneID string) error {
	return t.c.AddSceneURLs(ctx, urls, sceneID)
}

func (t stashTarget) AddSceneTags(ctx context.Context, tagIDs []string, sceneID string) error {
	return t.c.AddSceneTags(ctx, tagIDs, sceneID)
}

func (t stashTarget) AddScenePerformers(ctx context.Context, perfIDs []string, sceneID string) error {
	return t.c.AddScenePerformers(ctx, perfIDs, sceneID)
}

func (t stashTarget) RemoveSceneURLs(ctx context.Context, urls []string, sceneID string) error {
	return t.c.RemoveSceneURLs(ctx, urls, sceneID)
}

func (t stashTarget) RemoveSceneTags(ctx context.Context, tagIDs []string, sceneID string) error {
	return t.c.RemoveSceneTags(ctx, tagIDs, sceneID)
}

func (t stashTarget) RemoveScenePerformers(ctx context.Context, perfIDs []string, sceneID string) error {
	return t.c.RemoveScenePerformers(ctx, perfIDs, sceneID)
}

func (t stashTarget) FindTag(ctx context.Context, name string) (string, bool, error) {
	return t.c.FindTagIDByName(ctx, name)
}

func (t stashTarget) FindTagByAlias(ctx context.Context, alias string) (string, bool, error) {
	return t.c.FindTagIDByAlias(ctx, alias)
}

func (t stashTarget) FindPerformer(ctx context.Context, name string) (string, bool, error) {
	return t.c.FindPerformerIDByName(ctx, name)
}

func (t stashTarget) FindStudio(ctx context.Context, name string) (string, bool, error) {
	return t.c.FindStudioIDByName(ctx, name)
}

func (t stashTarget) CreateTag(ctx context.Context, name string) (string, error) {
	return t.c.CreateTag(ctx, name)
}

func (t stashTarget) CreatePerformer(ctx context.Context, name string) (string, error) {
	return t.c.CreatePerformer(ctx, name)
}

func (t stashTarget) CreateStudio(ctx context.Context, name string) (string, error) {
	return t.c.CreateStudio(ctx, name)
}

func (t stashTarget) DeleteTag(ctx context.Context, id string) error { return t.c.DeleteTag(ctx, id) }

func (t stashTarget) DeletePerformer(ctx context.Context, id string) error {
	return t.c.DeletePerformer(ctx, id)
}

func (t stashTarget) DeleteStudio(ctx context.Context, id string) error {
	return t.c.DeleteStudio(ctx, id)
}

func (t stashTarget) TagKept(ctx context.Context, id, name string) (string, error) {
	tag, found, err := t.c.FindTag(ctx, id)
	if err != nil || !found {
		return "", err
	}
	if strings.Contains(tag.ImagePath, "default=true") {
		tag.ImagePath = "" // what Stash draws for a tag without an image
	}
	return describeEntity(tag).keepReason(name), nil
}

func (t stashTarget) GetTag(ctx context.Context, id string) (string, []string, bool, error) {
	tag, found, err := t.c.FindTag(ctx, id)
	if err != nil || !found {
		return "", nil, found, err
	}
	return tag.Name, tag.Aliases, true, nil
}

func (t stashTarget) GetPerformer(ctx context.Context, id string) (string, []string, bool, error) {
	p, found, err := t.c.FindPerformer(ctx, id)
	if err != nil || !found {
		return "", nil, found, err
	}
	return p.Name, p.Aliases, true, nil
}

func (t stashTarget) GetStudio(ctx context.Context, id string) (string, []string, bool, error) {
	s, found, err := t.c.FindStudio(ctx, id)
	if err != nil || !found {
		return "", nil, found, err
	}
	return s.Name, s.Aliases, true, nil
}

func fromStashScene(s *stash.Scene) targetScene {
	out := targetScene{
		ID:            s.ID,
		Title:         s.Title,
		Details:       s.Details,
		Date:          s.Date,
		URLs:          s.URLs,
		Organized:     s.Organized,
		HasExternalID: s.HasStashID(),
		UpdatedAt:     s.UpdatedAt,
	}
	if s.Studio != nil {
		out.Studio = &targetEntity{ID: s.Studio.ID, Name: s.Studio.Name}
	}
	if s.Tags != nil {
		out.Tags = make([]targetEntity, len(s.Tags))
		for i, t := range s.Tags {
			out.Tags[i] = targetEntity{ID: t.ID, Name: t.Name}
		}
	}
	if s.Performers != nil {
		out.Performers = make([]targetEntity, len(s.Performers))
		for i, p := range s.Performers {
			out.Performers[i] = targetEntity{ID: p.ID, Name: p.Name}
		}
	}
	if s.Files != nil {
		out.Files = make([]targetFile, len(s.Files))
		for i, f := range s.Files {
			out.Files[i] = targetFile{Path: f.Path, Basename: f.Basename, Duration: f.Duration, Size: f.Size}
		}
	}
	return out
}
