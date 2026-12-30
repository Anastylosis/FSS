package cmd

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/models"
)

// catSetup puts scenes of one store and a library on both servers.
func catSetup(t *testing.T, scenes []models.Scene, videos ...catVideo) *config.Config {
	t.Helper()
	t.Setenv("FSS_STASH_API_KEY", "")
	t.Setenv("FSS_COVE_API_TOKEN", "")
	dir := t.TempDir()
	stores := map[string][]models.Scene{}
	for _, sc := range scenes {
		stores[sc.StudioURL] = append(stores[sc.StudioURL], sc)
	}
	for u, list := range stores {
		writeScenesFile(t, dir, fmt.Sprint(len(u), list[0].SiteID, ".json"), u, list)
	}
	for i := range videos {
		videos[i].performers = []string{"Jane Roe"}
	}
	lib := catLibrary{people: []catPerson{{name: "Jane Roe"}}, videos: videos}
	return &config.Config{
		OutDir: dir, CreatorsDir: t.TempDir(),
		Stash: config.StashConfig{URL: newCatStash(t, lib).URL},
		Cove:  config.CoveConfig{URL: newCatCove(t, lib).srv.URL, APIToken: coveTestToken},
	}
}

func byJane(server string) catalogOpts {
	return catalogOpts{server: server, src: sourceOpts{performers: []string{"Jane Roe"}}}
}

func wantGaps(t *testing.T, c *config.Config, want ...string) {
	t.Helper()
	for _, server := range catServers {
		res, err := catalogGapsCore(t.Context(), c, catalogGapsOpts{catalogOpts: byJane(server)})
		if err != nil {
			t.Fatal(err)
		}
		wantLines(t, server, brief(res), want)
	}
}

func TestCatalogOneStoreSellsTwo(t *testing.T) {
	c := catSetup(t, []models.Scene{
		catScene(catShop, "1001", "Custom Video", "2020-01-01", 0),
		catScene(catShop, "1002", "Custom Video", "2021-01-01", 0),
		catScene(catShop, "1003", "Custom Video", "2022-01-01", 0),
		catScene(catShop, "1011", "Garden Party", "2020-01-01", 1200),
		catScene(catShop, "1012", "Garden Party", "2021-01-01", 1500),
	},
		catVideo{id: 1, title: "Mine", file: "a.mp4", date: "2022-01-01", duration: 900, urls: []string{catShop + "/1003/renamed"}},
		catVideo{id: 2, title: "Garden Party", file: "b.mp4", date: "2021-01-01", duration: 1500})
	wantGaps(t, c,
		"missing Garden Party [] ()",
		"uncertain Custom Video [] (1) same_title",
		"uncertain Custom Video [] (1) same_title",
		"owned Custom Video [1] ()",
		"owned Garden Party [2] ()")
	for _, server := range catServers {
		res, err := catalogDatesCore(t.Context(), c, catalogDatesOpts{catalogOpts: byJane(server), oneDay: true})
		if err != nil || res.Counts.Compared != 2 || len(res.Videos) != 0 {
			t.Errorf("%s, dates: %+v, %v", server, res, err)
		}
	}
}

// Two formats of one clip are one work, but the video names one of them.
func TestCatalogDatesTakeTheListingOfTheVideo(t *testing.T) {
	c := catSetup(t, []models.Scene{
		catScene(catShop, "1001", "Garden Party", "2020-01-01", 600),
		catScene(catShop, "1002", "Garden Party", "2022-01-01", 600),
	}, catVideo{id: 1, title: "Garden Party", file: "a.mp4", date: "2022-01-01", duration: 600, urls: []string{catShop + "/1002/x"}},
		catVideo{id: 2, title: "Garden Party", file: "b.mp4", date: "2022-01-01", duration: 600})
	for _, server := range catServers {
		res, err := catalogDatesCore(t.Context(), c, catalogDatesOpts{catalogOpts: byJane(server)})
		if err != nil || len(res.Videos) != 1 || res.Videos[0].ID != "2" || res.Videos[0].Earliest != "2020-01-01" {
			t.Errorf("%s: %+v, %v", server, res, err)
		}
	}
}

func TestCatalogTitlesWithEmojiAndShortFileNames(t *testing.T) {
	c := catSetup(t, []models.Scene{
		catScene(catShop, "1001", "Garden Party ❤️", "2020-01-01", 600),
		catScene(catShop, "1002", "庭のパーティー", "2020-01-01", 700),
		catScene(catShop, "1003", "Halloween", "2020-01-01", 800),
	},
		catVideo{id: 1, title: "Garden Party", file: "a.mp4", duration: 600},
		catVideo{id: 2, file: "庭のパーティー.mp4", duration: 700},
		catVideo{id: 3, file: "Jane Roe - Halloween.mp4", duration: 800})
	wantGaps(t, c, "uncertain Halloween [] (3) short_name", "owned Garden Party ❤️ [1] ()", "owned 庭のパーティー [2] ()")
}

func TestCatalogSimilarTitles(t *testing.T) {
	c := catSetup(t, []models.Scene{
		catScene(catShop, "1001", "Garden Party 2", "2020-01-01", 600),
		catScene(catShop, "1002", "Winter Walk Part 1", "2020-01-01", 700),
		catScene(catClips, "9002", "Winter Walk (Part 1 of 2)", "2020-01-01", 700),
	},
		catVideo{id: 1, title: "Garden Party Part 2", file: "a.mp4", duration: 600},
		catVideo{id: 2, title: "Winter Walk Part 1", file: "b.mp4", duration: 700})
	wantGaps(t, c,
		"uncertain Garden Party 2 [] (1) similar_title",
		"uncertain Winter Walk (Part 1 of 2) [] (2) similar_title",
		"owned Winter Walk Part 1 [2] ()")
}

func TestCatalogStoresKnowsProfilePages(t *testing.T) {
	const scraped = "https://www.manyvids.com/Profile/1000001/jane-eyre/Store/Videos"
	c := catSetup(t, []models.Scene{{ID: "5", SiteID: "manyvids", StudioURL: scraped, URL: "https://www.manyvids.com/Video/5/x", Title: "Garden Party"}},
		catVideo{id: 1, title: "a", file: "a.mp4", urls: []string{
			"https://manyvids.com/Profile/1000001/Jane-Eyre/", "https://www.manyvids.com/Profile/1000002/hester/About",
			"https://iwantclips.com/store/327", "https://iwantclips.com/store/328/hester/",
		}},
		catVideo{id: 2, title: "b", file: "b.mp4", urls: []string{"https://www.manyvids.com/Profile/1000002/hester/Store/Videos", scraped}})
	for _, server := range catServers {
		res, err := catalogStoresCore(t.Context(), c, catalogStoresOpts{catalogOpts: catalogOpts{server: server}, minVideos: 1})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, g := range res.Performers[0].Pages {
			got = append(got, strings.TrimSpace(fmt.Sprintf("%s %s %s %d %s%s", g.Status, g.Scraper, g.URL, g.OnVideos, g.StoredAs, g.ScrapeURL)))
		}
		slices.Sort(got)
		wantLines(t, server, got, []string{
			"scraped manyvids https://manyvids.com/Profile/1000001/Jane-Eyre/ 2 " + scraped,
			"supported iwantclips https://iwantclips.com/store/328/hester/ 1",
			"supported manyvids https://www.manyvids.com/Profile/1000002/hester/Store/Videos 2",
			"unsupported iwantclips https://iwantclips.com/store/327 1",
		})
	}

	c = catSetup(t, []models.Scene{{ID: "5", SiteID: "manyvids", StudioURL: scraped, Title: "Garden Party"}},
		catVideo{id: 1, title: "a", file: "a.mp4", urls: []string{"https://www.manyvids.com/Profile/1000002/hester"}})
	res, err := catalogStoresCore(t.Context(), c, catalogStoresOpts{catalogOpts: catalogOpts{server: "cove"}, minVideos: 1})
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	renderPerformerStores(&b, res)
	if want := "supported    https://www.manyvids.com/Profile/1000002/hester  (manyvids, scrape https://www.manyvids.com/Profile/1000002/hester/Store/Videos)"; !strings.Contains(b.String(), want) {
		t.Errorf("no %q in\n%s", want, b.String())
	}
}
