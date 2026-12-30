package scraper

import (
	"context"
	"strings"
	"testing"
)

type profileScraper struct{ id string }

func (p profileScraper) ID() string               { return p.id }
func (p profileScraper) Patterns() []string       { return nil }
func (p profileScraper) MatchesURL(u string) bool { return strings.HasSuffix(u, "/store") }
func (p profileScraper) ListScenes(context.Context, string, ListOpts) (<-chan SceneResult, error) {
	panic("not called")
}

func (p profileScraper) StoreOfProfile(u string) (identity, storeURL string) {
	name, ok := strings.CutPrefix(u, "https://"+p.id+".test/")
	if !ok {
		return "", ""
	}
	name = strings.TrimSuffix(name, "/store")
	return p.id + "/" + name, "https://" + p.id + ".test/" + name + "/store"
}

func TestStoreOfProfile(t *testing.T) {
	saved := registered
	t.Cleanup(func() { registered = saved })
	registered = []StudioScraper{profileScraper{"one"}, profileScraper{"two"}}
	for _, u := range []string{"https://two.test/jane", "https://two.test/jane/store"} {
		s, identity, storeURL := StoreOfProfile(u)
		if s == nil || s.ID() != "two" || identity != "two/jane" || storeURL != "https://two.test/jane/store" {
			t.Errorf("%s: %v %q %q", u, s, identity, storeURL)
		}
	}
	if s, identity, _ := StoreOfProfile("https://three.test/jane"); s != nil || identity != "" {
		t.Errorf("unknown site: %v %q", s, identity)
	}
}
