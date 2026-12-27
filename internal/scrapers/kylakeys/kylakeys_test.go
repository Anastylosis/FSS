package kylakeys

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/mymemberutil"
)

func TestMatchesURL(t *testing.T) {
	s := New()
	for url, want := range map[string]bool{
		"https://kylakeys.com":                             true,
		"https://www.kylakeys.com/291-swinger-couple-swap": true,
		"https://kylakeys.com/models":                      true,
		"https://kylakeys.com.example.com":                 false,
		"https://example.com":                              false,
	} {
		if got := s.MatchesURL(url); got != want {
			t.Errorf("MatchesURL(%q) = %v, want %v", url, got, want)
		}
	}
}

func TestBuildScene(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<html><head><meta property="og:description" content="Desc."/></head><body>
<script>self.__next_f.push([1,"keywords\":\"Kyla Keys, Kyla Keys, Luna Sapphire, VR Hotwife, Curvy, Foursomes, Hotwife, Foursomes\""])</script></body></html>`))
	}))
	defer ts.Close()

	s := New()
	s.mm.Client = ts.Client()
	s.mm.SiteBase = ts.URL
	scene, err := s.mm.BuildScene(context.Background(), ts.URL, mymemberutil.APIVideo{
		ID: 425, ContentMappingID: 291, Title: "Swinger Couple Swap", IsPublished: true, PublishDate: "2026-12-17T13:30:11.000000Z", Duration: 600,
	})
	if err != nil {
		t.Fatal(err)
	}
	if scene.SiteID != "kylakeys" || scene.Studio != "Kyla Keys" || scene.Description != "Desc." {
		t.Errorf("scene = %+v", scene)
	}
	if want := []string{"Kyla Keys", "Luna Sapphire", "VR Hotwife"}; !reflect.DeepEqual(scene.Performers, want) {
		t.Errorf("Performers = %v, want %v", scene.Performers, want)
	}
	if want := []string{"Curvy", "Foursomes", "Hotwife"}; !reflect.DeepEqual(scene.Tags, want) {
		t.Errorf("Tags = %v, want %v", scene.Tags, want)
	}
}
