package testutil

import (
	"testing"

	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

// KnownRoundTrip runs a scraper three times against the same offline server
// and checks its known-scene handling in the form a multi-site studio gets:
// KnownScenes built from the emitted scenes' own SiteID and ID, KnownIDs nil.
//
// Run 1 takes opts as given and must emit scenes. Run 2 knows all of them and
// must emit none and report StoppedEarly. Run 3 knows only the first-emitted
// one and must not re-emit it, must report StoppedEarly, must emit nothing
// run 1 did not, and must still emit something: with a fixture of two or
// more cards per page that is the rest of the stored scene's page. It returns run 1's scenes so the caller can go on to
// assert on its server's request counts.
func KnownRoundTrip(t testing.TB, run func(scraper.ListOpts) (<-chan scraper.SceneResult, error), opts scraper.ListOpts) []models.Scene {
	t.Helper()
	collect := func(name string, o scraper.ListOpts) ([]models.Scene, bool) {
		ch, err := run(o)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		scenes, stopped, errs := drain(ch)
		for _, err := range errs {
			t.Errorf("%s: unexpected error: %v", name, err)
		}
		return scenes, stopped
	}
	key := func(sc models.Scene) scraper.SceneKey { return scraper.SceneKey{SiteID: sc.SiteID, ID: sc.ID} }

	opts.KnownIDs, opts.KnownScenes = nil, nil
	first, _ := collect("first run", opts)
	if len(first) == 0 {
		t.Fatal("first run emitted no scenes")
	}
	all := make(map[scraper.SceneKey]bool, len(first))
	for _, sc := range first {
		all[key(sc)] = true
	}

	opts.KnownScenes = all
	again, stopped := collect("all known", opts)
	for _, sc := range again {
		t.Errorf("all known: re-emitted stored scene %s/%s", sc.SiteID, sc.ID)
	}
	if !stopped {
		t.Error("all known: no StoppedEarly")
	}

	one := key(first[0])
	opts.KnownScenes = map[scraper.SceneKey]bool{one: true}
	rest, stopped := collect("one known", opts)
	for _, sc := range rest {
		switch k := key(sc); {
		case k == one:
			t.Errorf("one known: re-emitted stored scene %s/%s", sc.SiteID, sc.ID)
		case !all[k]:
			t.Errorf("one known: emitted %s/%s, which the first run did not", sc.SiteID, sc.ID)
		}
	}
	if !stopped {
		t.Error("one known: no StoppedEarly")
	}
	if len(first) > 1 && len(rest) == 0 {
		t.Error("one known: nothing emitted beside the stored scene; the walk stopped at it, or its page holds no other card")
	}
	return first
}
