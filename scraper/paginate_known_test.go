package scraper

import (
	"context"
	"slices"
	"testing"

	"github.com/Anastylosis/FSS/models"
)

func onSite(site, id string) models.Scene { return models.Scene{ID: id, SiteID: site} }

// twoPages serves page 1 and records whether page 2 was asked for.
func twoPages(page1 []models.Scene, fetched2 *bool) func(context.Context, int) (PageResult, error) {
	return func(_ context.Context, page int) (PageResult, error) {
		if page == 1 {
			return PageResult{Scenes: page1}, nil
		}
		*fetched2 = true
		return PageResult{Scenes: []models.Scene{onSite("a", "p2")}, Done: true}, nil
	}
}

func resultIDs(rs []SceneResult) []string {
	var ids []string
	for _, r := range rs {
		if r.Kind == KindScene {
			ids = append(ids, r.Scene.SiteID+"/"+r.Scene.ID)
		}
	}
	return ids
}

// The cmd layer withholds KnownIDs on a studio spanning several sites, so
// KnownScenes alone must stop the walk.
func TestPaginate_knownScenesWithoutKnownIDs(t *testing.T) {
	opts := ListOpts{KnownScenes: map[SceneKey]bool{{SiteID: "b", ID: "2"}: true}}
	var fetched2 bool
	got := runPaginate(t, opts, twoPages([]models.Scene{onSite("a", "1"), onSite("b", "2"), onSite("a", "3")}, &fetched2))
	if ids := resultIDs(got); !slices.Equal(ids, []string{"a/1", "a/3"}) {
		t.Errorf("scenes = %v, want the page without the stored one", ids)
	}
	if fetched2 || countKind(got, KindStoppedEarly) != 1 || got[len(got)-1].Kind != KindStoppedEarly {
		t.Errorf("fetched page 2 = %v, results %+v; want StoppedEarly last and no page 2", fetched2, got)
	}
}

func TestPaginate_knownScenesIsKeyedOnTheScenesSiteID(t *testing.T) {
	opts := ListOpts{
		KnownIDs:    map[string]bool{"2": true},
		KnownScenes: map[SceneKey]bool{{SiteID: "b", ID: "2"}: true},
	}
	var fetched2 bool
	got := runPaginate(t, opts, twoPages([]models.Scene{onSite("a", "1"), onSite("a", "2")}, &fetched2))
	if ids := resultIDs(got); !slices.Equal(ids, []string{"a/1", "a/2", "a/p2"}) || !fetched2 || countKind(got, KindStoppedEarly) != 0 {
		t.Errorf("scenes = %v, page 2 = %v, results %+v; another site's ID must not be known", ids, fetched2, got)
	}
}

func TestPaginate_knownIDsOnly(t *testing.T) {
	opts := ListOpts{KnownIDs: map[string]bool{"2": true}}
	var fetched2 bool
	got := runPaginate(t, opts, twoPages([]models.Scene{onSite("a", "1"), onSite("b", "2")}, &fetched2))
	if ids := resultIDs(got); !slices.Equal(ids, []string{"a/1"}) || fetched2 || countKind(got, KindStoppedEarly) != 1 {
		t.Errorf("scenes = %v, page 2 = %v, results %+v", ids, fetched2, got)
	}
}

// A scene with no SiteID still matches KnownIDs by bare ID, as it always did.
func TestPaginate_emptySiteIDFallsBackToKnownIDs(t *testing.T) {
	opts := ListOpts{
		KnownIDs:    map[string]bool{"2": true},
		KnownScenes: map[SceneKey]bool{{SiteID: "a", ID: "2"}: true},
	}
	var fetched2 bool
	got := runPaginate(t, opts, twoPages([]models.Scene{onSite("a", "1"), {ID: "2"}}, &fetched2))
	if ids := resultIDs(got); !slices.Equal(ids, []string{"a/1"}) || fetched2 {
		t.Errorf("scenes = %v, page 2 = %v", ids, fetched2)
	}
}
