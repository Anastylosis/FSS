package match

import (
	"slices"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/models"
)

func TestOneWorkInTwoStores(t *testing.T) {
	day := func(s string) time.Time {
		d, err := time.Parse(time.DateOnly, s)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	in := func(site, date string, sec int, people ...string) models.Scene {
		return models.Scene{
			ID: site + date, SiteID: site, Title: "Market Day", URL: "https://" + site + ".test/" + date,
			Date: day(date), Duration: sec, Performers: people,
		}
	}
	const hester = "Hester Prynne"
	first := in("shop", "2024-03-02", 953, hester)
	for name, tt := range map[string]struct {
		others []models.Scene
		one    bool
	}{
		"two years later":             {[]models.Scene{in("later", "2026-03-02", 953, "hester  prynne")}, true},
		"a second off":                {[]models.Scene{in("later", "2026-03-02", 955, hester)}, true},
		"four stores":                 {[]models.Scene{in("b", "2024-03-03", 953, hester), in("c", "2025-01-01", 954, hester), in("d", "2026-01-01", 952, hester)}, true},
		"whole minutes, soon":         {[]models.Scene{in("later", "2024-05-02", 960, hester)}, true},
		"whole minutes, a year later": {[]models.Scene{in("later", "2025-03-02", 960, hester)}, false},
		"rounded down":                {[]models.Scene{in("later", "2024-05-02", 900, hester)}, false},
		"another length":              {[]models.Scene{in("later", "2024-05-02", 970, hester)}, false},
		"no length":                   {[]models.Scene{in("later", "2024-05-02", 0, hester)}, false},
		"another performer":           {[]models.Scene{in("later", "2024-05-02", 953, "Pearl Prynne")}, false},
		"no performer":                {[]models.Scene{in("later", "2024-05-02", 953)}, false},
		"the same store":              {[]models.Scene{in("shop", "2024-05-02", 953, hester)}, false},
		"one of three differs":        {[]models.Scene{in("b", "2026-03-02", 953, hester), in("c", "2026-03-02", 953, "Pearl Prynne")}, false},
	} {
		scenes := append([]models.Scene{first}, tt.others...)
		for range 2 {
			slices.Reverse(scenes)
			r := BuildIndex(scenes).Match("Market Day.mp4", 953)
			if tt.one != (r.Confidence == MatchExact) || !tt.one && r.Confidence != MatchAmbiguous {
				t.Errorf("%s: %v", name, r.Confidence)
				continue
			}
			if !tt.one {
				continue
			}
			m := MergeScenes(r.Scenes, day("2025-12-31"))
			if len(m.URLs) != len(scenes) || !m.Date.Equal(first.Date) {
				t.Errorf("%s: %v %v", name, m.URLs, m.Date)
			}
		}
	}
	// Many listings, where equal ones are dropped before they are compared.
	var many []models.Scene
	for range 20 {
		many = append(many, first)
	}
	if !exactScenesAgree(append(slices.Clone(many), in("later", "2026-03-02", 953, hester))) {
		t.Error("many: not one work")
	}
	if exactScenesAgree(append(slices.Clone(many), in("later", "2026-03-02", 953, hester), in("later", "2026-03-02", 953, "Pearl Prynne"))) {
		t.Error("many: another performer is not noticed")
	}
}
