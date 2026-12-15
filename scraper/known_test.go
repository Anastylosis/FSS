package scraper

import "testing"

func TestListOptsKnown(t *testing.T) {
	bare := ListOpts{KnownIDs: map[string]bool{"5": true}}
	if !bare.Known("a", "5") || !bare.Known("b", "5") || bare.Known("a", "6") {
		t.Error("without KnownScenes, Known must match the bare ID on any site")
	}
	keyed := ListOpts{
		KnownIDs:    map[string]bool{"5": true},
		KnownScenes: map[SceneKey]bool{{SiteID: "a", ID: "5"}: true},
	}
	if !keyed.Known("a", "5") || keyed.Known("b", "5") {
		t.Error("with KnownScenes, another site's scene with the same ID must not be known")
	}
	if (ListOpts{KnownScenes: map[SceneKey]bool{}}).Known("a", "5") {
		t.Error("an empty KnownScenes knows nothing")
	}
}
