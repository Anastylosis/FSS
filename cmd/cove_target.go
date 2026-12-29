package cmd

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	cove "github.com/Anastylosis/cove-go"
)

// coveTarget adapts a cove-go client to pushTarget. base is the server URL
// video links are built on.
type coveTarget struct {
	c    *cove.Client
	base string
}

var _ pushTarget = coveTarget{}

func newCoveTarget(c *cove.Client, base string) coveTarget {
	return coveTarget{c: c, base: strings.TrimSuffix(base, "/")}
}

// coveRefusal is a call the adapter refused before sending anything.
type coveRefusal struct{ err error }

func (e *coveRefusal) Error() string { return e.err.Error() }
func (e *coveRefusal) Unwrap() error { return e.err }

func refuse(format string, args ...any) error {
	return &coveRefusal{fmt.Errorf(format, args...)}
}

func coveID(s string) (int, error) {
	id, err := strconv.Atoi(s)
	if err != nil || id <= 0 {
		return 0, refuse("%q is not a Cove id", s)
	}
	return id, nil
}

func coveIDs(ss []string) ([]int, error) {
	out := make([]int, 0, len(ss))
	for _, s := range ss {
		id, err := coveID(s)
		if err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, nil
}

func (coveTarget) Label() string { return "Cove" }

func (coveTarget) Noun() string { return "videos" }

func (t coveTarget) SceneURL(id string) string { return t.base + "/video/" + id }

// errCoveToken marks a 401/403 on the authenticated probe.
var errCoveToken = errors.New("the API token is missing or invalid")

func (t coveTarget) Ping(ctx context.Context) error {
	_, err := t.Probe(ctx)
	return err
}

// Probe reads the anonymous status, then makes one authenticated call: Status
// answers without a token, so on its own it cannot prove the token works.
func (t coveTarget) Probe(ctx context.Context) (*cove.Status, error) {
	st, err := t.c.Status(ctx)
	if err != nil {
		return nil, err
	}
	if _, _, err := t.c.FindVideos(ctx, cove.VideoFilter{}, cove.ListOptions{PerPage: 1}); err != nil {
		var he *cove.HTTPError
		if errors.As(err, &he) && (he.StatusCode == 401 || he.StatusCode == 403) {
			return st, fmt.Errorf("%w (HTTP %d); set cove.api_token, FSS_COVE_API_TOKEN or --api-token", errCoveToken, he.StatusCode)
		}
		return st, err
	}
	return st, nil
}

// DefiniteRefusal: a 4xx, a 404 or 409 however it arrived, or a call the
// adapter refused before sending. Transport errors and 5xx may have landed.
func (coveTarget) DefiniteRefusal(err error) bool {
	var r *coveRefusal
	if errors.As(err, &r) {
		return true
	}
	if errors.Is(err, cove.ErrNotFound) || errors.Is(err, cove.ErrConflict) {
		return true
	}
	var he *cove.HTTPError
	return errors.As(err, &he) && he.StatusCode >= 400 && he.StatusCode < 500
}

// videoFilter resolves the names in f to Cove's ids.
func (t coveTarget) videoFilter(ctx context.Context, f sceneFilter) (cove.VideoFilter, error) {
	vf := cove.VideoFilter{PathIncludes: f.PathContains, HasRemoteID: f.HasExternalID}
	if f.PerformerName != "" {
		p, err := t.c.FindPerformerByName(ctx, f.PerformerName)
		if errors.Is(err, cove.ErrNotFound) {
			return vf, &unknownFilterNameError{fmt.Errorf("performer %q not found (a performer with a disambiguation is not matched)", f.PerformerName)}
		}
		if err != nil {
			return vf, err
		}
		vf.PerformerIDs = []int{p.ID}
	}
	if f.StudioName != "" {
		s, err := t.c.FindStudioByName(ctx, f.StudioName)
		if errors.Is(err, cove.ErrNotFound) {
			return vf, &unknownFilterNameError{fmt.Errorf("studio %q not found", f.StudioName)}
		}
		if err != nil {
			return vf, err
		}
		vf.StudioIDs = []int{s.ID}
	}
	return vf, nil
}

func (t coveTarget) ListScenesPage(ctx context.Context, f sceneFilter, offset, limit int) ([]targetScene, int, error) {
	vf, err := t.videoFilter(ctx, f)
	if err != nil {
		return nil, 0, err
	}
	videos, total, err := fetchWindow(offset, limit, func(page, perPage int) ([]cove.Video, int, error) {
		return t.c.FindVideos(ctx, vf, cove.ListOptions{Page: page, PerPage: perPage})
	})
	if err == nil {
		err = checkFilePaths(videos)
	}
	if err != nil {
		return nil, total, err
	}
	out := make([]targetScene, len(videos))
	for i := range videos {
		out[i] = fromCoveVideo(&videos[i], nil)
	}
	return out, total, nil
}

func (t coveTarget) ListScenes(ctx context.Context, f sceneFilter, top int, progress func(fetched, total int)) ([]targetScene, int, error) {
	vf, err := t.videoFilter(ctx, f)
	if err != nil {
		return nil, 0, err
	}
	var videos []cove.Video
	var total int
	if top > 0 && top <= cove.MaxPerPage {
		videos, total, err = t.c.FindVideos(ctx, vf, cove.ListOptions{PerPage: top})
	} else {
		// One page holds at most MaxPerPage, so a larger top reads them all.
		videos, err = t.c.FindAllVideos(ctx, vf, progress)
		total = len(videos)
		if top > 0 && len(videos) > top {
			videos = videos[:top]
		}
	}
	if err != nil {
		return nil, total, err
	}
	if err := checkFilePaths(videos); err != nil {
		return nil, total, err
	}
	var names map[int]string
	if len(videos) > 0 {
		if names, err = t.c.TagNames(ctx); err != nil {
			return nil, total, fmt.Errorf("loading tag names: %w", err)
		}
	}
	out := make([]targetScene, len(videos))
	for i := range videos {
		out[i] = fromCoveVideo(&videos[i], names)
	}
	return out, total, nil
}

// checkFilePaths fails when Cove withheld file paths: filename matching would
// see no files and quietly match nothing.
func checkFilePaths(videos []cove.Video) error {
	for i := range videos {
		for _, f := range videos[i].Files {
			if f.Path == "" && f.Basename == "" {
				return fmt.Errorf("%w: the API token has no permission to read files, and matching by filename needs file paths; give the token file access in Cove", cove.ErrNoFilePaths)
			}
		}
	}
	return nil
}

func (t coveTarget) GetScene(ctx context.Context, id string) (targetScene, bool, error) {
	n, err := coveID(id)
	if err != nil {
		return targetScene{}, false, err
	}
	v, err := t.c.GetVideo(ctx, n)
	if errors.Is(err, cove.ErrNotFound) {
		return targetScene{}, false, nil
	}
	if err != nil {
		return targetScene{}, false, err
	}
	return fromCoveVideo(v, nil), true, nil
}

func (coveTarget) CoverStored(_ context.Context, s targetScene) (bool, error) {
	return s.HasCover, nil
}

func (t coveTarget) ListPerformers(ctx context.Context, progress func(fetched, total int)) ([]targetPerformer, error) {
	list, err := completeList(ctx, "performers", func(p cove.Performer) string { return strconv.Itoa(p.ID) }, progress,
		func(progress func(fetched, total int)) ([]cove.Performer, error) {
			return coveList(progress, func(o cove.ListOptions) ([]cove.Performer, int, error) {
				return t.c.FindPerformers(ctx, cove.PerformerFilter{}, o)
			})
		})
	if err != nil {
		return nil, err
	}
	out := make([]targetPerformer, len(list))
	for i, p := range list {
		out[i] = targetPerformer{ID: strconv.Itoa(p.ID), Name: p.Name, Disambiguation: deref(p.Disambiguation), Aliases: p.Aliases, URLs: p.URLs}
	}
	return out, nil
}

func (t coveTarget) ListStudios(ctx context.Context) ([]targetStudio, error) {
	list, err := completeList(ctx, "studios", func(s cove.Studio) string { return strconv.Itoa(s.ID) }, nil,
		func(progress func(fetched, total int)) ([]cove.Studio, error) {
			return coveList(progress, func(o cove.ListOptions) ([]cove.Studio, int, error) {
				return t.c.FindStudios(ctx, cove.StudioFilter{}, o)
			})
		})
	if err != nil {
		return nil, err
	}
	out := make([]targetStudio, len(list))
	for i, s := range list {
		out[i] = targetStudio{targetEntity{ID: strconv.Itoa(s.ID), Name: s.Name}, s.Aliases}
	}
	return out, nil
}

// coveList reads every page as cove-go's FindAll calls do, and also reports the
// total, which those keep to themselves.
func coveList[T any](progress func(fetched, total int), find func(cove.ListOptions) ([]T, int, error)) ([]T, error) {
	var out []T
	for page := 1; ; page++ {
		items, total, err := find(cove.ListOptions{Page: page})
		if err != nil {
			return nil, err
		}
		out = append(out, items...)
		progress(len(out), total)
		if len(items) == 0 || len(out) >= total {
			return out, nil
		}
	}
}

// nonBlank drops a blank value: Cove reads one as "clear the field", and a
// merged empty value means "nothing to say", not "erase".
func nonBlank(s *string) *string {
	if s == nil || strings.TrimSpace(*s) == "" {
		return nil
	}
	return s
}

// UpdateScene writes the scalar fields, then the cover. A cover failure comes
// back as a coverUploadError, since the scalars have landed by then.
func (t coveTarget) UpdateScene(ctx context.Context, u sceneUpdate) error {
	id, err := coveID(u.ID)
	if err != nil {
		return err
	}
	if len(u.URLs)+len(u.TagIDs)+len(u.PerformerIDs) > 0 {
		return refuse("cove: lists change through the add and remove calls, not UpdateScene")
	}
	vu := cove.VideoUpdate{
		Title:     nonBlank(u.Title),
		Details:   nonBlank(u.Details),
		Date:      nonBlank(u.Date),
		Organized: u.Organized,
	}
	if u.StudioID != nil {
		sid, err := coveID(*u.StudioID)
		if err != nil {
			return err
		}
		vu.StudioID = &sid
	}
	if vu.Title != nil || vu.Details != nil || vu.Date != nil || vu.Organized != nil || vu.StudioID != nil {
		if _, err := t.c.UpdateVideo(ctx, id, vu); err != nil {
			if u.CoverImage != nil {
				return &coverPendingError{err}
			}
			return err
		}
	}
	if u.CoverImage == nil {
		return nil
	}
	data, mime, err := decodeDataURI(*u.CoverImage)
	if err != nil {
		return &coverUploadError{err}
	}
	if err := t.c.SetEntityImage(ctx, cove.KindVideo, id, bytes.NewReader(data), mime); err != nil {
		return &coverUploadError{err}
	}
	return nil
}

func decodeDataURI(uri string) ([]byte, string, error) {
	rest, ok := strings.CutPrefix(uri, "data:")
	if !ok {
		return nil, "", errors.New("cover is not a data URI")
	}
	meta, payload, ok := strings.Cut(rest, ",")
	mime, isB64 := strings.CutSuffix(meta, ";base64")
	if !ok || !isB64 || mime == "" {
		return nil, "", errors.New("cover is not a base64 data URI")
	}
	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return nil, "", fmt.Errorf("decoding cover: %w", err)
	}
	return data, mime, nil
}

var coveClearable = map[string]cove.VideoField{
	"title":     cove.FieldTitle,
	"date":      cove.FieldDate,
	"studio_id": cove.FieldStudio,
	"details":   cove.FieldDetails,
}

func (t coveTarget) ClearSceneFields(ctx context.Context, id string, fields ...string) error {
	n, err := coveID(id)
	if err != nil {
		return err
	}
	vf := make([]cove.VideoField, 0, len(fields))
	for _, f := range fields {
		c, ok := coveClearable[f]
		if !ok {
			return refuse("cove: cannot clear field %q", f)
		}
		vf = append(vf, c)
	}
	if len(vf) == 0 {
		return nil
	}
	_, err = t.c.ClearVideoFields(ctx, n, vf...)
	return err
}

// withIDs converts a scene id and entity ids and skips the call when there is
// nothing to change.
func (t coveTarget) withIDs(sceneID string, ids []string, call func(int, ...int) error) error {
	if len(ids) == 0 {
		return nil
	}
	n, err := coveID(sceneID)
	if err != nil {
		return err
	}
	in, err := coveIDs(ids)
	if err != nil {
		return err
	}
	return call(n, in...)
}

func (t coveTarget) withURLs(sceneID string, urls []string, call func(int, ...string) error) error {
	if len(urls) == 0 {
		return nil
	}
	n, err := coveID(sceneID)
	if err != nil {
		return err
	}
	return call(n, urls...)
}

func (t coveTarget) AddSceneURLs(ctx context.Context, urls []string, sceneID string) error {
	return t.withURLs(sceneID, urls, func(id int, u ...string) error { return t.c.AddVideoURLs(ctx, id, u...) })
}

func (t coveTarget) RemoveSceneURLs(ctx context.Context, urls []string, sceneID string) error {
	return t.withURLs(sceneID, urls, func(id int, u ...string) error { return t.c.RemoveVideoURLs(ctx, id, u...) })
}

func (t coveTarget) AddSceneTags(ctx context.Context, tagIDs []string, sceneID string) error {
	return t.withIDs(sceneID, tagIDs, func(id int, ids ...int) error { return t.c.AddVideoTags(ctx, id, ids...) })
}

func (t coveTarget) RemoveSceneTags(ctx context.Context, tagIDs []string, sceneID string) error {
	return t.withIDs(sceneID, tagIDs, func(id int, ids ...int) error { return t.c.RemoveVideoTags(ctx, id, ids...) })
}

func (t coveTarget) AddScenePerformers(ctx context.Context, perfIDs []string, sceneID string) error {
	return t.withIDs(sceneID, perfIDs, func(id int, ids ...int) error { return t.c.AddVideoPerformers(ctx, id, ids...) })
}

func (t coveTarget) RemoveScenePerformers(ctx context.Context, perfIDs []string, sceneID string) error {
	return t.withIDs(sceneID, perfIDs, func(id int, ids ...int) error { return t.c.RemoveVideoPerformers(ctx, id, ids...) })
}

// found turns a lookup into pushTarget's (id, found, err); no match is not an
// error.
func found(id func() int, err error) (string, bool, error) {
	if errors.Is(err, cove.ErrNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return strconv.Itoa(id()), true, nil
}

func (t coveTarget) FindTag(ctx context.Context, name string) (string, bool, error) {
	tag, err := t.c.FindTagByName(ctx, name)
	return found(func() int { return tag.ID }, err)
}

func (t coveTarget) FindTagByAlias(ctx context.Context, alias string) (string, bool, error) {
	tag, err := t.c.FindTagByAlias(ctx, alias)
	return found(func() int { return tag.ID }, err)
}

func (t coveTarget) FindPerformer(ctx context.Context, name string) (string, bool, error) {
	p, err := t.c.FindPerformerByName(ctx, name)
	return found(func() int { return p.ID }, err)
}

func (t coveTarget) FindStudio(ctx context.Context, name string) (string, bool, error) {
	s, err := t.c.FindStudioByName(ctx, name)
	return found(func() int { return s.ID }, err)
}

// adopt settles a create that got 409: someone made the entity meanwhile, so
// its id comes back with errEntityExists. If it cannot be found either, the
// conflict stands.
func adopt(conflict error, finds ...func() (string, bool, error)) (string, error) {
	for _, find := range finds {
		if id, ok, err := find(); err == nil && ok {
			return id, errEntityExists
		}
	}
	return "", conflict
}

func (t coveTarget) CreateTag(ctx context.Context, name string) (string, error) {
	tag, err := t.c.CreateTag(ctx, cove.TagCreate{Name: name})
	if errors.Is(err, cove.ErrConflict) {
		return adopt(err,
			func() (string, bool, error) { return t.FindTag(ctx, name) },
			func() (string, bool, error) { return t.FindTagByAlias(ctx, name) })
	}
	if err != nil {
		return "", err
	}
	return strconv.Itoa(tag.ID), nil
}

func (t coveTarget) CreatePerformer(ctx context.Context, name string) (string, error) {
	p, err := t.c.CreatePerformer(ctx, cove.PerformerCreate{Name: name})
	if errors.Is(err, cove.ErrConflict) {
		return adopt(err, func() (string, bool, error) { return t.FindPerformer(ctx, name) })
	}
	if err != nil {
		return "", err
	}
	return strconv.Itoa(p.ID), nil
}

func (t coveTarget) CreateStudio(ctx context.Context, name string) (string, error) {
	s, err := t.c.CreateStudio(ctx, cove.StudioCreate{Name: name})
	if errors.Is(err, cove.ErrConflict) {
		return adopt(err, func() (string, bool, error) { return t.FindStudio(ctx, name) })
	}
	if err != nil {
		return "", err
	}
	return strconv.Itoa(s.ID), nil
}

func (t coveTarget) withID(id string, call func(int) error) error {
	n, err := coveID(id)
	if err != nil {
		return err
	}
	return call(n)
}

func (t coveTarget) DeleteTag(ctx context.Context, id string) error {
	return t.withID(id, func(n int) error { return t.c.DeleteTag(ctx, n) })
}

func (t coveTarget) DeletePerformer(ctx context.Context, id string) error {
	return t.withID(id, func(n int) error { return t.c.DeletePerformer(ctx, n) })
}

func (t coveTarget) DeleteStudio(ctx context.Context, id string) error {
	return t.withID(id, func(n int) error { return t.c.DeleteStudio(ctx, n) })
}

// named turns a by-id read into pushTarget's (name, aliases, found, err).
func named(get func(int) (string, []string, error), id string) (string, []string, bool, error) {
	n, err := coveID(id)
	if err != nil {
		return "", nil, false, err
	}
	name, aliases, err := get(n)
	if errors.Is(err, cove.ErrNotFound) {
		return "", nil, false, nil
	}
	if err != nil {
		return "", nil, false, err
	}
	return name, aliases, true, nil
}

func (t coveTarget) TagKept(ctx context.Context, id, name string) (string, error) {
	st, found, err := t.inspectCreated(ctx, entityKey{kind: "tag", id: id})
	if err != nil || !found {
		return "", err
	}
	return st.keepReason(name), nil
}

func (t coveTarget) GetTag(ctx context.Context, id string) (string, []string, bool, error) {
	return named(func(n int) (string, []string, error) {
		tag, err := t.c.GetTag(ctx, n)
		if err != nil {
			return "", nil, err
		}
		return tag.Name, tag.Aliases, nil
	}, id)
}

func (t coveTarget) GetPerformer(ctx context.Context, id string) (string, []string, bool, error) {
	return named(func(n int) (string, []string, error) {
		p, err := t.c.GetPerformer(ctx, n)
		if err != nil {
			return "", nil, err
		}
		return p.Name, p.Aliases, nil
	}, id)
}

func (t coveTarget) GetStudio(ctx context.Context, id string) (string, []string, bool, error) {
	return named(func(n int) (string, []string, error) {
		s, err := t.c.GetStudio(ctx, n)
		if err != nil {
			return "", nil, err
		}
		return s.Name, s.Aliases, nil
	}, id)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// fromCoveVideo builds the view. A list result has only tag ids, named from
// tagNames; an id missing there keeps an empty name rather than being dropped,
// so the id diff stays right. A disambiguated performer is shown as
// "Name (Disambiguation)": it is another person than a plain "Name".
func fromCoveVideo(v *cove.Video, tagNames map[int]string) targetScene {
	out := targetScene{
		ID:            strconv.Itoa(v.ID),
		Title:         deref(v.Title),
		Details:       deref(v.Details),
		Date:          deref(v.Date),
		URLs:          v.URLs,
		Organized:     v.Organized,
		HasExternalID: v.HasRemoteID(),
		HasCover:      v.ImagePath != nil,
		IsClip:        v.ParentVideoID != nil,
	}
	if !v.UpdatedAt.IsZero() {
		out.UpdatedAt = v.UpdatedAt.UTC().Format(time.RFC3339Nano)
	}
	if v.StudioID != nil {
		out.Studio = &targetEntity{ID: strconv.Itoa(*v.StudioID), Name: deref(v.StudioName)}
	}
	if len(v.Tags) > 0 {
		out.Tags = make([]targetEntity, len(v.Tags))
		for i, t := range v.Tags {
			out.Tags[i] = targetEntity{ID: strconv.Itoa(t.ID), Name: t.Name}
		}
	} else if len(v.TagIDs) > 0 {
		out.Tags = make([]targetEntity, len(v.TagIDs))
		for i, id := range v.TagIDs {
			out.Tags[i] = targetEntity{ID: strconv.Itoa(id), Name: tagNames[id]}
		}
	}
	if len(v.Performers) > 0 {
		out.Performers = make([]targetEntity, len(v.Performers))
		for i, p := range v.Performers {
			name := p.Name
			if d := deref(p.Disambiguation); d != "" {
				name += " (" + d + ")"
			}
			out.Performers[i] = targetEntity{ID: strconv.Itoa(p.ID), Name: name}
		}
	}
	if pf := v.PrimaryFile(); pf != nil {
		// The primary file first: the import matches on Files[0].
		out.Files = append(out.Files, targetFile{Path: pf.Path, Basename: pf.Basename, Duration: pf.Duration, Size: pf.Size})
		for _, f := range v.Files {
			if f.ID != pf.ID {
				out.Files = append(out.Files, targetFile{Path: f.Path, Basename: f.Basename, Duration: f.Duration, Size: f.Size})
			}
		}
	}
	return out
}
