package sexover50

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
		"https://sexover50.com":                 true,
		"https://www.sexover50.com/123-a-scene": true,
		"https://sexover50.com/videos":          true,
		"https://example.com":                   false,
	} {
		if got := s.MatchesURL(url); got != want {
			t.Errorf("MatchesURL(%q) = %v, want %v", url, got, want)
		}
	}
}

func TestBuildScene(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<html><head><meta property="og:description" content="Desc."/></head><body>
<script>self.__next_f.push([1,"keywords\":\"Autumn Cooper, Camilla Creampie, Anna Lynx, Blake Duvet, Silas Stone, Anna Kovachenko, Mr Creampie, Lily Kink, Sexy Marghot, Nicole DuPapillon, Miss Sexy Saigon, Pink Infanity, Laith Larson, Solo, Fetish\""])</script></body></html>`))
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
	if scene.SiteID != "sexover50" || scene.Studio != "Sex Over 50" || scene.Description != "Desc." {
		t.Errorf("scene = %+v", scene)
	}
	if want := []string{"Autumn Cooper", "Camilla Creampie", "Anna Lynx", "Blake Duvet", "Silas Stone", "Anna Kovachenko", "Mr Creampie", "Lily Kink", "Sexy Marghot", "Nicole DuPapillon", "Miss Sexy Saigon", "Pink Infanity", "Laith Larson"}; !reflect.DeepEqual(scene.Performers, want) {
		t.Errorf("Performers = %v, want %v", scene.Performers, want)
	}
}
