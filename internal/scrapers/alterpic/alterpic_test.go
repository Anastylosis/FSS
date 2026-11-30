package alterpic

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
		"https://alterpic.com":                 true,
		"https://www.alterpic.com/123-a-scene": true,
		"https://alterpic.com/videos":          true,
		"https://www.fetishclinic.com/":        true,
		"https://example.com":                  false,
	} {
		if got := s.MatchesURL(url); got != want {
			t.Errorf("MatchesURL(%q) = %v, want %v", url, got, want)
		}
	}
}

func TestBuildScene(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<html><head><meta property="og:description" content="Desc."/></head><body>
<script>self.__next_f.push([1,"keywords\":\"Anna Rose, Amarantha LaBlanche, Maddix, Elise Graves, Zara DuRose, Mistress Sandra, Valentina Fetish Doll, Adreena Winters, Dirty Mary, Lady Arrakis, Solo, Fetish\""])</script></body></html>`))
	}))
	defer ts.Close()

	s := New()
	s.mm.Client = ts.Client()
	s.mm.SiteBase = ts.URL
	scene, err := s.mm.BuildScene(context.Background(), ts.URL, mymemberutil.APIVideo{
		ID: 7, Title: "A Scene", IsPublished: true, PublishDate: "2026-04-01T12:00:00.000000Z", Duration: 600,
	})
	if err != nil {
		t.Fatal(err)
	}
	if scene.SiteID != "alterpic" || scene.Studio != "Alterpic" || scene.Description != "Desc." {
		t.Errorf("scene = %+v", scene)
	}
	if want := []string{"Anna Rose", "Amarantha LaBlanche", "Maddix", "Elise Graves", "Zara DuRose", "Mistress Sandra", "Valentina Fetish Doll", "Adreena Winters", "Dirty Mary", "Lady Arrakis"}; !reflect.DeepEqual(scene.Performers, want) {
		t.Errorf("Performers = %v, want %v", scene.Performers, want)
	}
}
