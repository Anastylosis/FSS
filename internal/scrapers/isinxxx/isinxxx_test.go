package isinxxx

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
		"https://isinxxx.com":                 true,
		"https://www.isinxxx.com/123-a-scene": true,
		"https://isinxxx.com/videos":          true,
		"https://example.com":                 false,
	} {
		if got := s.MatchesURL(url); got != want {
			t.Errorf("MatchesURL(%q) = %v, want %v", url, got, want)
		}
	}
}

func TestBuildScene(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<html><head><meta property="og:description" content="Desc."/></head><body>
<script>self.__next_f.push([1,"keywords\":\"ISiN, Kitty J, Avery Jane, Richard Mann, Eddy Jay, Dillon Cox, Cali Caleinte, Vile Vixen, Penny Archer, Randy Denmark, Jovan Jordan, Leah Lee, Jackie Ohh, Rome Major, AJ Fresh, Rico Rayes, Indiana Bones, Abbie Maley, Rob Piper, Ray Black, Valentina Nappi, Johnny King, Rocco Hardman, Alex Jones, Sailor Luna, Scotty P, Lola Fae, Lucky Fae, Bobby Adore, Nova Flame, Rebel Rhyder, Billy King, Sarah Lace, Vicious Vixen, Tiffani Madison, Kiki Cli, Alex Mac, Slim Poke, Fiji Falzz, Casi Blu, Ralph Torres, Tyla Kelly, William Strealy, Solo, Fetish\""])</script></body></html>`))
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
	if scene.SiteID != "isinxxx" || scene.Studio != "iSinXXX" || scene.Description != "Desc." {
		t.Errorf("scene = %+v", scene)
	}
	if want := []string{"ISiN", "Kitty J", "Avery Jane", "Richard Mann", "Eddy Jay", "Dillon Cox", "Cali Caleinte", "Vile Vixen", "Penny Archer", "Randy Denmark", "Jovan Jordan", "Leah Lee", "Jackie Ohh", "Rome Major", "AJ Fresh", "Rico Rayes", "Indiana Bones", "Abbie Maley", "Rob Piper", "Ray Black", "Valentina Nappi", "Johnny King", "Rocco Hardman", "Alex Jones", "Sailor Luna", "Scotty P", "Lola Fae", "Lucky Fae", "Bobby Adore", "Nova Flame", "Rebel Rhyder", "Billy King", "Sarah Lace", "Vicious Vixen", "Tiffani Madison", "Kiki Cli", "Alex Mac", "Slim Poke", "Fiji Falzz", "Casi Blu", "Ralph Torres", "Tyla Kelly", "William Strealy"}; !reflect.DeepEqual(scene.Performers, want) {
		t.Errorf("Performers = %v, want %v", scene.Performers, want)
	}
}
