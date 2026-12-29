package torrentmeta

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Anastylosis/FSS/internal/names"
	"github.com/Anastylosis/FSS/internal/scaletest"
	"github.com/Anastylosis/FSS/internal/torrent"
)

func day(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return t
}

func dateString(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format("2006-01-02")
}

func fixNow(t *testing.T) {
	old := now
	now = func() time.Time { return day("2026-12-20") }
	t.Cleanup(func() { now = old })
}

func TestTitles(t *testing.T) {
	created := day("2026-12-20")
	tests := []struct {
		name, title, tags string
		want              string
		studio, date      string
		performers        string
		possible          string
	}{
		{"studio name title", "[Quillfeather] Hester Prynne - The Scarlet Thread (2026-04-15) [1080p, HEVC, x265]", "hester.prynne quillfeather.test",
			"The Scarlet Thread", "Quillfeather", "2026-04-15", "Hester Prynne", ""},
		{"studio title name", "[Quillfeather] The Scarlet Thread - Hester Prynne - 2026-08-24 - 1080p", "hester.prynne",
			"The Scarlet Thread", "Quillfeather", "2026-08-24", "Hester Prynne", ""},
		{"studio date prefix", "Quillfeather - 26.06.23 - Hester Prynne - The Scarlet Thread - 1080p {Group}", "hester.prynne group",
			"The Scarlet Thread", "Quillfeather", "2026-06-23", "Hester Prynne", ""},
		{"bars", "[Quillfeather] 2026.12.19 | Hester Prynne and Roger Chilling | The Scarlet Thread! (1080p)", "hester.prynne roger.chilling",
			"The Scarlet Thread!", "Quillfeather", "2026-12-19", "Hester Prynne, Roger Chilling", ""},
		{"store with name", "[ManyVids: Hester Prynne] Hester Prynne - The Scarlet Thread (2025-03-21) (1080p)", "hester.prynne manyvids.com",
			"The Scarlet Thread", "Hester Prynne", "2025-03-21", "Hester Prynne", ""},
		{"quotes and month", `Quillfeather - Hester Prynne & Roger Chilling - "The Scarlet Thread" (July 13, 2025) [2160p]`, "hester.prynne roger.chilling quillfeather.test",
			"The Scarlet Thread", "Quillfeather", "2025-07-13", "Hester Prynne, Roger Chilling", ""},
		{"no studio", "Hester Prynne - The Scarlet Thread [1080p]", "hester.prynne manyvids.com",
			"The Scarlet Thread", "", "", "Hester Prynne", ""},
		{"site tag", "The Scarlet Thread [1080p]", "quillfeather.test blonde", "The Scarlet Thread", "quillfeather", "", "", ""},
		{"two site tags", "The Scarlet Thread", "quillfeather.test inkwell.test", "The Scarlet Thread", "", "", "", ""},
		{"site word at the end", "The Scarlet Thread QuillFeather 1080p", "quillfeather.test inkwell.test", "The Scarlet Thread", "QuillFeather", "", "", ""},
		{"site and network", "[Quillfeather / Inkwell.test] The Scarlet Thread", "", "The Scarlet Thread", "Quillfeather", "", "", ""},
		{"year and store after the resolution", "The Scarlet Thread - 1080p 2021 OnlyFans Exclusive", "", "The Scarlet Thread", "", "", "", ""},
		{"store without an encoding", "The Scarlet Thread 2021 OnlyFans Exclusive", "", "The Scarlet Thread 2021 OnlyFans Exclusive", "", "", "", ""},
		{"words after the resolution", "The Scarlet Thread 1080p OnlyFans Letters", "", "The Scarlet Thread 1080p OnlyFans Letters", "", "", "", ""},
		{"store", "[OnlyFans] The Scarlet Thread", "onlyfans.com", "The Scarlet Thread", "", "", "", ""},
		{"store with dash", "[OF-HesterPrynne] The Scarlet Thread", "", "The Scarlet Thread", "HesterPrynne", "", "", ""},
		{"category prefix", "[Threesome] The Scarlet Thread", "threesome", "The Scarlet Thread", "", "", "", ""},
		{"code prefix", "[ABCD-123] The Scarlet Thread", "", "ABCD-123 The Scarlet Thread", "", "", "", ""},
		{"studio of category words", "[Mom Wants Yarn] The Scarlet Thread", "mom.wants.yarn", "The Scarlet Thread", "Mom Wants Yarn", "", "", ""},

		{"names without separators", "[Quillfeather] The Scarlet Thread - Hester Prynne Roger Chilling - 2026-08-24", "hester.prynne roger.chilling",
			"The Scarlet Thread", "Quillfeather", "2026-08-24", "Hester Prynne, Roger Chilling", ""},
		{"one name in brackets", "[Quillfeather] The Scarlet Thread [Hester Prynne]", "hester.prynne", "The Scarlet Thread", "Quillfeather", "", "Hester Prynne", ""},
		{"title in brackets", "[Quillfeather] Hester Prynne, Roger Chilling (The Scarlet Thread)", "hester.prynne roger.chilling",
			"The Scarlet Thread", "Quillfeather", "", "Hester Prynne, Roger Chilling", ""},
		{"feat", "The Scarlet Thread feat. Hester Prynne", "hester.prynne", "The Scarlet Thread", "", "", "Hester Prynne", ""},
		{"repeated name", "[Quillfeather] Hester Prynne - The Scarlet Thread - Hester Prynne", "hester.prynne",
			"The Scarlet Thread", "Quillfeather", "", "Hester Prynne", ""},
		{"single name with age", "[Quillfeather] Hester (51) - The Scarlet Thread", "hester", "The Scarlet Thread", "Quillfeather", "", "Hester", ""},
		{"part of a longer tag", "[Quillfeather] Hester - The Scarlet Thread", "hester hester.prynne",
			"Hester - The Scarlet Thread", "Quillfeather", "", "", "Hester"},
		{"unknown name in a list", "[Quillfeather] Hester Prynne, Pearl Prynne - The Scarlet Thread", "hester.prynne",
			"The Scarlet Thread", "Quillfeather", "", "Hester Prynne", "Pearl Prynne"},
		{"no known name", "[Quillfeather] Hester Prynne - The Scarlet Thread", "blonde", "Hester Prynne - The Scarlet Thread", "Quillfeather", "", "", ""},
		{"shouted name", "[Quillfeather] HESTER PRYNNE - THE SCARLET THREAD", "hester.prynne", "THE SCARLET THREAD", "Quillfeather", "", "Hester Prynne", ""},
		{"accents", "[Quillfeather] Zoë Ångström - The Scarlet Thread", "zoe.angstrom", "The Scarlet Thread", "Quillfeather", "", "Zoë Ångström", ""},

		{"category as first part", "[Quillfeather] Big Tits - The Scarlet Thread", "big.tits", "Big Tits - The Scarlet Thread", "Quillfeather", "", "", ""},
		{"category as last part", "[Quillfeather] The Scarlet Thread - Step Sister - 2026-08-24", "step.sister",
			"The Scarlet Thread - Step Sister", "Quillfeather", "2026-08-24", "", ""},
		{"one-word category", "[Quillfeather] Anal - The Scarlet Thread", "anal", "Anal - The Scarlet Thread", "Quillfeather", "", "", ""},
		{"title is a tag", "Hester Prynne - A Scarlet Thread", "hester.prynne a.scarlet.thread", "A Scarlet Thread", "", "", "Hester Prynne", ""},
		{"name or title", "Hester Prynne - Scarlet Thread - The Final Stitch", "hester.prynne scarlet.thread",
			"Hester Prynne - Scarlet Thread - The Final Stitch", "", "", "", "Hester Prynne, Scarlet Thread"},
		{"only a tag", "[Quillfeather] Scarlet Thread", "scarlet.thread", "Scarlet Thread", "Quillfeather", "", "", "Scarlet Thread"},
		{"site is no performer", "Quill Feather - The Scarlet Thread", "quill.feather quillfeather.test", "The Scarlet Thread", "Quill Feather", "", "", ""},
		{"category surname", "Hester Bondage - The Scarlet Thread", "hester.bondage", "Hester Bondage - The Scarlet Thread", "", "", "", "Hester Bondage"},

		{"bare year", "[Quillfeather] The Scarlet Thread 2024 [1080p]", "", "The Scarlet Thread 2024", "Quillfeather", "", "", ""},
		{"parts survive", "[Quillfeather] 101 Threads (Part 2) (1080p)", "", "101 Threads (Part 2)", "Quillfeather", "", "", ""},
		{"number at the end", "[Quillfeather] Scarlet Thread 28 [720p x265]", "", "Scarlet Thread 28", "Quillfeather", "", "", ""},
		{"future date", "[Quillfeather] The Scarlet Thread (2027-04-15)", "", "The Scarlet Thread", "Quillfeather", "", "", ""},
		{"one word left", "[Quillfeather] Hester Prynne - Thread [1080p]", "hester.prynne",
			"[Quillfeather] Hester Prynne - Thread [1080p]", "Quillfeather", "", "Hester Prynne", ""},
		{"release name", "Quillfeather.26.06.23.Hester.Prynne.Scarlet.Thread.XXX.1080p.MP4-GRP", "hester.prynne",
			"Scarlet Thread", "Quillfeather", "2026-06-23", "Hester Prynne", ""},
		{"link in the title", "The Scarlet Thread https://tracker.test/t/1?key=secret", "", "The Scarlet Thread", "", "", "", ""},
		{"no spaces between words", "[Quillfeather] 緋色の糸 - Hester Prynne", "hester.prynne", "緋色の糸", "Quillfeather", "", "Hester Prynne", ""},
		{"starred note", "[Quillfeather] The Scarlet Thread ~ Hester Prynne ***HIGH BITRATE*** [1080p]", "hester.prynne", "The Scarlet Thread", "Quillfeather", "", "Hester Prynne", ""},
		{"site and network without brackets", "Quillfeather.test / Inkwell - The Scarlet Thread", "", "The Scarlet Thread", "Quillfeather", "", "", ""},

		{"comma after a leading name", "Quillfeather - 26.06.23 - Hester Prynne, Pearl Chill in Some Long Title - 1080p", "hester.prynne pearl.chill quillfeather.test",
			"Hester Prynne, Pearl Chill in Some Long Title", "Quillfeather", "2026-06-23", "Hester Prynne, Pearl Chill", ""},
		{"plus between names", "[Quillfeather] Hester Prynne + Roger Chill - The Scarlet Thread", "hester.prynne roger.chill", "The Scarlet Thread", "Quillfeather", "", "Hester Prynne, Roger Chill", ""},
		{"plus without tags for both", "[Quillfeather] The Scarlet Thread - Roger Chill: Hester Prynne. - 2026-10-01", "hester.prynne roger.chill", "The Scarlet Thread", "Quillfeather", "2026-10-01", "Roger Chill, Hester Prynne", ""},
		{"exclamation mark", "[Quillfeather] Hester Prynne! - The Scarlet Thread", "hester.prynne", "The Scarlet Thread", "Quillfeather", "", "Hester Prynne", ""},
		{"at sign", "[Quillfeather] @Hester Prynne - The Scarlet Thread", "hester.prynne", "The Scarlet Thread", "Quillfeather", "", "Hester Prynne", ""},
		{"initial", "[Quillfeather] Pearl C. - The Scarlet Thread", "pearl.c", "The Scarlet Thread", "Quillfeather", "", "Pearl C.", ""},
		{"possible name with punctuation", "[Quillfeather] Hester Prynne, Pearl Chill! - The Scarlet Thread", "hester.prynne", "The Scarlet Thread", "Quillfeather", "", "Hester Prynne", "Pearl Chill"},
		{"studio with punctuation", "[Quillfeather:] The Scarlet Thread", "", "The Scarlet Thread", "Quillfeather", "", "", ""},
		{"with a short with", "[Quillfeather] Hester Prynne w/ Roger Chill - The Scarlet Thread", "hester.prynne roger.chill", "The Scarlet Thread", "Quillfeather", "", "Hester Prynne, Roger Chill", ""},
		{"title with a short with", "[Quillfeather] Evening Tea w/ Roger Chill - The Scarlet Thread", "roger.chill", "Evening Tea w/ Roger Chill - The Scarlet Thread", "Quillfeather", "", "", ""},

		{"upscaler and studio", "[Dimmes Lab] Hester Prynne - The Scarlet Thread", "dimmes.lab ai.enhanced hester.prynne quillfeather.test", "The Scarlet Thread", "quillfeather", "", "Hester Prynne", ""},
		{"upscaled by the studio", "[Quillfeather Gold] Hester Prynne - The Scarlet Thread", "ai.enhanced hester.prynne quillfeather.test", "The Scarlet Thread", "Quillfeather Gold", "", "Hester Prynne", ""},
		{"upscaled, no other site", "[Dimmes Lab] The Scarlet Thread", "upscale manyvids.com", "The Scarlet Thread", "Dimmes Lab", "", "", ""},
		{"second bracket is the site", "[Dimmes Lab][Quillfeather] The Scarlet Thread", "quillfeather.test", "The Scarlet Thread", "Quillfeather", "", "", ""},
		{"site and resolution at the end", "The Scarlet Thread - Hester Prynne [Quillfeather 4K]", "hester.prynne quillfeather.test", "The Scarlet Thread", "Quillfeather", "", "Hester Prynne", ""},
		{"date with dashes and a month", "[Quillfeather] The Scarlet Thread (Oct-14-2023)", "", "The Scarlet Thread", "Quillfeather", "", "", ""},
		{"two names in brackets", "[Quillfeather] [Hester Prynne + Roger Chill] The Scarlet Thread", "hester.prynne roger.chill", "The Scarlet Thread", "Quillfeather", "", "Hester Prynne, Roger Chill", ""},
		{"unknown host", "[tracker.example] The Scarlet Thread", "", "The Scarlet Thread", "", "", "", ""},
		{"store and handle", "[OnlyFans @hesterp] The Scarlet Thread", "", "The Scarlet Thread", "hesterp", "", "", ""},
		{"short store and name", "[OF Hester Prynne] The Scarlet Thread", "", "The Scarlet Thread", "Hester Prynne", "", "", ""},
		{"no store", "[Of Mice] The Scarlet Thread", "", "The Scarlet Thread", "Of Mice", "", "", ""},
		{"store and note", "[OnlyFans Leaked] The Scarlet Thread", "", "The Scarlet Thread", "", "", "", ""},
		{"site is the last word of a phrase", "Trouble in Paradise", "paradise.test", "Trouble in Paradise", "paradise", "", "", ""},

		{"bracket with words and date", "[Quillfeather] The Scarlet Thread (Part 2, 2019-01-02)", "", "The Scarlet Thread (Part 2)", "Quillfeather", "2019-01-02", "", ""},
		{"day of filming", "[Quillfeather] The Scarlet Thread (Filmed 2019-01-02)", "", "The Scarlet Thread", "Quillfeather", "", "", ""},
		{"day of release", "[Quillfeather] The Scarlet Thread (Released 2019-01-02)", "", "The Scarlet Thread", "Quillfeather", "2019-01-02", "", ""},
		{"date in a sentence", "[Quillfeather] Tribute to May 4, 1990 march", "", "Tribute to May 4, 1990 march", "Quillfeather", "", "", ""},
		{"date in a sentence and a real one", "[Quillfeather] Countdown to December 25, 2024 - Hester Prynne (2024-12-20)", "hester.prynne",
			"Countdown to December 25, 2024", "Quillfeather", "2024-12-20", "Hester Prynne", ""},
		{"function word before a bracket", "[Quillfeather] The Thread You Wish For (2025-10-18)", "", "The Thread You Wish For", "Quillfeather", "2025-10-18", "", ""},

		{"city", "[Quillfeather] New York - The Scarlet Thread", "new.york", "New York - The Scarlet Thread", "Quillfeather", "", "", "New York"},
		{"ordinary words", "[Quillfeather] Summer Camp - The Scarlet Thread", "summer.camp", "Summer Camp - The Scarlet Thread", "Quillfeather", "", "", "Summer Camp"},
		{"ordinary words at the end", "The Scarlet Thread - Studio Sessions", "studio.sessions", "The Scarlet Thread - Studio Sessions", "", "", "", "Studio Sessions"},
		{"city as a first name", "[Quillfeather] Paris Prynne - The Scarlet Thread", "paris.prynne", "The Scarlet Thread", "Quillfeather", "", "Paris Prynne", ""},
		{"city and season as a name", "[Quillfeather] Vienna Summer - The Scarlet Thread", "vienna.summer", "The Scarlet Thread", "Quillfeather", "", "Vienna Summer", ""},
		{"empty", "", "", "", "", "", "", ""},
		{"only brackets", "[[[(((", "", "[[[(((", "", "", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := FromTorrent(torrent.Meta{Title: tt.title, Tags: strings.Fields(tt.tags)}, created, nil)
			got := []string{f.Title, f.Studio, dateString(f.Date), strings.Join(f.Performers, ", "), strings.Join(f.Possible, ", ")}
			want := []string{tt.want, tt.studio, tt.date, tt.performers, tt.possible}
			if !slices.Equal(got, want) {
				t.Errorf("got  %q\nwant %q", got, want)
			}
		})
	}
}

func TestNotesAreNoStudio(t *testing.T) {
	for _, note := range []string{"Leaked", "Uncut", "Pack", "Part 2", "Season 2", "January 2025", "English Subs", "AI Upscale", "AI Upscaled 4K",
		"Remastered 4K", "Batch 3", "Full Pack", "Uncensored"} {
		f := FromTorrent(torrent.Meta{Title: "[" + note + "] The Scarlet Thread"}, day("2026-12-20"), nil)
		if f.Studio != "" || f.Title != "The Scarlet Thread" {
			t.Errorf("%s: studio %q, title %q", note, f.Studio, f.Title)
		}
		f, ok := FromFileName("["+note+"] The Scarlet Thread.mp4", []string{"[" + note + "] Many Videos"}, nil)
		if f.Studio != "" || ok {
			t.Errorf("file %s: studio %q, %v", note, f.Studio, ok)
		}
	}
	for _, studio := range []string{"The Pack Of Quills", "New Thread", "English Quill", "May Prynne"} {
		if f := FromTorrent(torrent.Meta{Title: "[" + studio + "] The Scarlet Thread"}, time.Time{}, nil); f.Studio != studio {
			t.Errorf("%s: studio %q", studio, f.Studio)
		}
	}
}

func TestKnownNames(t *testing.T) {
	known := names.New([]names.Person{
		{Name: "Hester Prynne", Aliases: []string{"Scarlet Hester", "Pearl Mother"}},
		{Name: "Hope"},
		{Name: "Anna Bell", Aliases: []string{"Shared Alias"}},
		{Name: "Anna Lee", Aliases: []string{"Shared Alias"}},
		{Name: "Dimmes Bondage"},
		{Name: "Una Roe", Aliases: []string{"Scarlet Thread", "Angel", "Nurse", "Red Hair"}},
	})
	tests := []struct {
		name, title, tags               string
		performers, possible, ambiguous string
	}{
		{"alias as tag", "[Quillfeather] Scarlet Hester - Some Long Title", "scarlet.hester", "Hester Prynne", "", ""},
		{"alias without tag", "[Quillfeather] Pearl Mother - Some Long Title", "", "Hester Prynne", "", ""},
		{"inside the title", "[Quillfeather] An Evening With Hester Prynne", "", "Hester Prynne", "", ""},
		{"position", "[Quillfeather] Hope - Some Long Title", "", "Hope", "", ""},
		{"word in the title", "[Quillfeather] The Last Hope Of Spring", "", "", "Hope", ""},
		{"title is a name", "[Quillfeather] Hope - Hester Prynne", "hester.prynne", "Hester Prynne", "Hope", ""},
		{"shared", "[Quillfeather] Shared Alias - Some Long Title", "shared.alias", "", "", "Shared Alias"},
		{"only a tag", "[Quillfeather] Some Long Title", "hester.prynne", "Hester Prynne", "", ""},
		{"category word in a known name", "Dimmes Bondage - Some Long Title", "dimmes.bondage", "Dimmes Bondage", "", ""},

		{"title with an article", "[Quillfeather] Hester Prynne - The Scarlet Thread", "", "Hester Prynne", "Una Roe", ""},
		{"title segment", "[Quillfeather] Hester Prynne - Scarlet Thread", "", "Hester Prynne", "Una Roe", ""},
		{"title segment after a performer the server lacks", "[Quillfeather] Ada Vale - Scarlet Thread", "ada.vale", "Ada Vale", "Una Roe", ""},
		{"title segment before the tagged performer", "[Quillfeather] Scarlet Thread - Hester Prynne", "hester.prynne", "Hester Prynne", "Una Roe", ""},
		{"whole title", "[Quillfeather] Scarlet Thread", "", "", "Una Roe", ""},
		{"whole title with an article", "[Quillfeather] The Scarlet Thread", "", "", "Una Roe", ""},
		{"whole title and a tag", "[Quillfeather] Scarlet Thread", "scarlet.thread", "Una Roe", "", ""},
		{"whole release title", "Quillfeather.26.04.15.Scarlet.Thread.XXX.1080p", "", "", "Una Roe", ""},
		{"list as the whole title", "[Quillfeather] Hester Prynne & Scarlet Thread", "", "Hester Prynne, Una Roe", "", ""},
		{"performer after the title", "[Quillfeather] Some Long Title - Hester Prynne", "", "Hester Prynne", "", ""},
		{"repeated name", "Hester Prynne - Some Long Title - Hester Prynne", "", "Hester Prynne", "", ""},
		{"category in the title", "[Quillfeather] Hester Prynne - Red Hair Adventure", "red.hair", "Hester Prynne", "Una Roe", ""},
		{"word as a tag", "[Quillfeather] Hester Prynne - Some Long Title", "angel nurse", "Hester Prynne", "Una Roe", ""},
		{"word in performer position", "[Quillfeather] Hester Prynne, Angel - Some Long Title", "", "Hester Prynne, Una Roe", "", ""},
		{"word before the performer", "[Quillfeather] Nurse - Hester Prynne", "", "Hester Prynne", "Una Roe", ""},
		{"phrase before the performer", "[Quillfeather] Scarlet Thread - Hester Prynne", "", "Hester Prynne", "Una Roe", ""},
		{"phrase after someone unknown", "[Quillfeather] Ada Vale - Scarlet Thread", "", "", "Una Roe", ""},
		{"category in performer position", "[Quillfeather] Red Hair - Some Long Title", "", "", "Una Roe", ""},
		{"alias in performer position", "[Quillfeather] Scarlet Thread - Some Long Title", "", "Una Roe", "", ""},
		{"two that only the server knows", "[Quillfeather] Hester Prynne - Una Roe", "", "", "Hester Prynne, Una Roe", ""},
		{"word after the performer", "[Quillfeather] Hester Prynne - Angel", "", "Hester Prynne", "Una Roe", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := FromTorrent(torrent.Meta{Title: tt.title, Tags: strings.Fields(tt.tags)}, time.Time{}, known)
			got := []string{strings.Join(f.Performers, ", "), strings.Join(f.Possible, ", "), strings.Join(f.Ambiguous, ", ")}
			want := []string{tt.performers, tt.possible, tt.ambiguous}
			if !slices.Equal(got, want) {
				t.Errorf("got  %q\nwant %q", got, want)
			}
		})
	}
}

// A name that only the server knows may be ordinary words of a title.
func TestKnownNamesInsideATitle(t *testing.T) {
	known := names.New([]names.Person{
		{Name: "Summer Rain"}, {Name: "Candy Cane"}, {Name: "Hope"},
		{Name: "Una Roe", Aliases: []string{"Lucky Star"}},
	})
	const file = true
	tests := []struct {
		title, tags          string
		file                 bool
		performers, possible string
	}{
		{"[Quillfeather] Hester Prynne - Caught in Summer Rain", "hester.prynne", false, "Hester Prynne", "Summer Rain"},
		{"[Quillfeather] Hester Prynne - Summer Rain Falls Again", "hester.prynne", false, "Hester Prynne", "Summer Rain"},
		{"[Quillfeather] Hester Prynne - Sucking on Candy Cane Treats", "hester.prynne", false, "Hester Prynne", "Candy Cane"},
		{"[Quillfeather] Hester Prynne - My Lucky Star Tonight", "hester.prynne", false, "Hester Prynne", "Una Roe"},
		{"[Quillfeather] Caught in Summer Rain - Hester Prynne", "hester.prynne", false, "Hester Prynne", "Summer Rain"},
		{"Quillfeather.26.04.15.Hester.Prynne.Caught.In.Summer.Rain.XXX.1080p", "hester.prynne", false, "Hester Prynne", "Summer Rain"},
		{"[Quillfeather] Summer Rain - An Evening With Candy Cane", "", false, "Summer Rain", "Candy Cane"},

		{"[Quillfeather] Hester Prynne - Sucking on Candy Cane Treats", "hester.prynne candy.cane", false, "Hester Prynne, Candy Cane", ""},
		{"[Quillfeather] Hester Prynne - My Lucky Star Tonight", "hester.prynne lucky.star", false, "Hester Prynne, Una Roe", ""},
		{"[Quillfeather] Hester Prynne - My Lucky Star Tonight", "hester.prynne una.roe", false, "Hester Prynne, Una Roe", ""},
		{"[Quillfeather] Summer Rain - Summer Rain Falls Again", "", false, "Summer Rain", ""},

		{"[Quillfeather] An Evening With Candy Cane", "", false, "Candy Cane", ""},
		{"[Quillfeather] My Lucky Star Tonight", "", false, "", "Una Roe"},
		{"[Quillfeather] Born Under Lucky Star Skies", "", false, "", "Una Roe"},
		{"[Quillfeather] Una Roe Finds Her Lucky Star", "", false, "Una Roe", ""},
		{"[Quillfeather] Hope - An Evening With Candy Cane", "", false, "Hope, Candy Cane", ""},

		{"[Quillfeather] Hester Prynne - Caught in Summer Rain.mp4", "hester.prynne", file, "Hester Prynne", "Summer Rain"},
		{"[Quillfeather] Hester Prynne - An Evening With Candy Cane.mp4", "hester.prynne candy.cane", file, "Hester Prynne, Candy Cane", ""},
		{"[Quillfeather] My Lucky Star Tonight.mp4", "", file, "", "Una Roe"},
	}
	for _, tt := range tests {
		tags := strings.Fields(tt.tags)
		f := FromTorrent(torrent.Meta{Title: tt.title, Tags: tags}, time.Time{}, known)
		if tt.file {
			f, _ = FromFileName(tt.title, tags, known)
		}
		if got, possible := strings.Join(f.Performers, ", "), strings.Join(f.Possible, ", "); got != tt.performers || possible != tt.possible {
			t.Errorf("%q %q: got %q, possible %q", tt.title, tt.tags, got, possible)
		}
	}
}

func TestDates(t *testing.T) {
	fixNow(t)
	tests := []struct{ title, created, want string }{
		{"A Title 2026-04-15", "2026-05-01", "2026-04-15"},
		{"A Title 2026.04.15", "2026-05-01", "2026-04-15"},
		{"A Title (April 5, 2026)", "2026-05-01", "2026-04-05"},
		{"A Title (Apr 05, 2026)", "2026-05-01", "2026-04-05"},
		{"A Title (Sept 5th, 2025)", "2026-05-01", "2025-09-05"},
		{"A Title 26.04.15", "2026-05-01", "2026-04-15"},
		{"A Title 2026-04.15", "2026-05-01", ""},
		{"A Title 26-04-15", "2026-05-01", ""},
		{"A Title 2026-02-30", "2026-05-01", ""},
		{"A Title 2026-17-01", "2026-05-01", ""},
		{"A Title 1901-01-01", "2026-05-01", ""},
		{"A Title 2026", "2026-05-01", ""},
		{"A Title 12026-04-15", "2026-05-01", ""},
		{"A Title 2026-04-155", "2026-05-01", ""},
		// one day for time zones, no more
		{"A Title 2026-05-02", "2026-05-01", "2026-05-02"},
		{"A Title 2026-05-03", "2026-05-01", ""},
		// 13 June 2023 is nearer to the torrent than 23 June 2013
		{"A Title 13.06.23", "2023-07-01", ""},
		{"A Title 13.06.23", "2026-07-01", ""},
		{"A Title 23.06.13", "2023-07-01", "2023-06-13"},
		{"A Title 23.06.26", "2026-07-01", ""},
		{"A Title 26.06.23", "2026-07-01", "2026-06-23"},
		{"A Title 15.31.23", "2026-07-01", ""},
		{"A Title 98.06.12", "2026-07-01", ""},
		// part of a longer number
		{"A Title Part 2.24.10.12", "2026-05-01", ""},
		{"A Title v1.20.10.12 cut", "2026-05-01", ""},
		{"A Title 24.10.12.14", "2026-05-01", ""},
		{"A Title 24.10.12.", "2026-05-01", "2024-10-12"},
		{"Quillfeather2.26.04.15.A.Title", "2026-05-01", "2026-04-15"},
		// two dates
		{"A Title 2026-04-15 (2026.04.15)", "2026-05-01", "2026-04-15"},
		{"A Title 2026-04-15 / 2026-04-16", "2026-05-01", ""},
		{"A Title 2026-04-15 (2027-04-16)", "2026-05-01", ""},
		// without a creation date
		{"A Title 2026-04-15", "", "2026-04-15"},
		{"A Title 2027-04-15", "", ""},
		{"A Title 26.04.15", "", ""},
		{"A Title 22.04.31", "", ""},
		{"A Title 19.12.27", "", "2019-12-27"},
		{"A Title 26.04.30", "", "2026-04-30"},
		{"Quillfeather.26.04.15.A.Title", "", "2026-04-15"},
	}
	for _, tt := range tests {
		var created time.Time
		if tt.created != "" {
			created = day(tt.created)
		}
		f := FromTorrent(torrent.Meta{Title: tt.title}, created, nil)
		if got := dateString(f.Date); got != tt.want {
			t.Errorf("%q, created %s: got %q, want %q", tt.title, tt.created, got, tt.want)
		}
		if strings.HasPrefix(tt.title, "A Title") && !strings.HasPrefix(f.Title, "A Title") {
			t.Errorf("%q: title %q", tt.title, f.Title)
		}
	}
}

func TestTags(t *testing.T) {
	f := FromTorrent(torrent.Meta{
		Title: "[Inkwell] Hester Prynne - The Scarlet Thread {Grp}",
		Tags: []string{"big.tits", "Big.Tits", "1080p", "1920x1080", "x265.reencode", "h.265", "mp4", "60.fps", "4k", "hester.prynne", "hester",
			"inkwell.test", "inkwell", "onlyfans.com", "2026", "2026.11", "roger.chilling", "grp", "doggy.style", "69", "solo", "", "..."},
	}, time.Time{}, nil)
	want := []string{"big tits", "doggy style", "69", "solo"}
	if !slices.Equal(f.Tags, want) {
		t.Errorf("got %q, want %q", f.Tags, want)
	}
}

func TestCover(t *testing.T) {
	tests := map[string]string{
		"https://img.test/a.jpg":       "https://img.test/a.jpg",
		" http://img.test/a.jpg?x=1 ":  "http://img.test/a.jpg",
		"HTTPS://img.test/a.jpg":       "https://img.test/a.jpg",
		"https://me:pw@img.test/a.jpg": "",
		"ftp://img.test/a.jpg":         "",
		"file:///etc/passwd":           "",
		"javascript:alert(1)":          "",
		"//img.test/a.jpg":             "",
		"https:///a.jpg":               "",
		"https://img.test/%zz":         "",
		"":                             "",
	}
	for in, want := range tests {
		if got := coverURL(in); got != want {
			t.Errorf("coverURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDuration(t *testing.T) {
	tests := []struct {
		text  string
		sec   int
		exact bool
	}{
		{"Duration: 01:02:03", 3723, true},
		{"Duration: 1:02:03.456", 3723, true},
		{"[b]Length:[/b] 45 min", 2700, false},
		{"Runtime 1h 2m 3s", 3723, true},
		{"Duration                                 : 25 min 13 s", 1513, true},
		{"Duration : 1 h 2 min", 3720, false},
		{"Duration: 27min42sec", 1662, true},
		{"Length: 12 minutes 12 seconds", 732, true},
		{"Duration: 1 hour, 10 minutes, 48 secs.", 4248, true},
		{"Length..........: 28 minutes", 1680, false},
		{"Duration[img]https://img.test/i.png[/img]\n[b]00:28:14[/b]", 1694, true},
		{"Duration: 51:30", 3090, true},
		{"Duration: 05:30 min", 330, true},
		{"Duration: 01:30 h", 5400, false},
		{"Duration: 01:30", 0, false}, // minutes or hours
		{"Duration: 25:99", 0, false},
		{"Duration: 25 min 13 s\nDuration: 25 min 14 s", 1513, true},
		{"Duration: 25 min\nLength: 25:13", 1513, true},
		{"Duration: 25 min 13 s\nDuration: 12 min 1 s", 0, false},
		{"Source duration : 40 min 1 s\nDuration : 25 min 13 s", 1513, true},
		{"Duration_LastFrame : 12 s", 0, false},
		{"Duration: 1533.44", 0, false},
		{"Duration: 45 MB", 0, false},
		{"25:13", 0, false},
		{"she took the length of it for 5 min", 0, false},
	}
	for _, tt := range tests {
		f := FromTorrent(torrent.Meta{Description: tt.text}, time.Time{}, nil)
		if f.DurationSec != tt.sec || f.DurationExact != tt.exact {
			t.Errorf("%q: got %d %v, want %d %v", tt.text, f.DurationSec, f.DurationExact, tt.sec, tt.exact)
		}
	}
}

func TestDescription(t *testing.T) {
	const (
		one  = "Hester is sent to the market with a list that she cannot read, and nobody there wants to help her."
		two  = "She meets a stranger who offers to teach her the letters, but he asks for something in return."
		long = one + "\n\n" + two
	)
	tests := []struct{ name, in, want string }{
		{"plain", one, one},
		{"paragraphs", one + "\n\n" + two, long},
		{"heading", "[b]Description[/b]\nHester goes to the market.\n[b]Screenshots[/b]\n" + one, "Hester goes to the market."},
		{"heading and text on a line", "[size=4][b]Description:[/b][/size] " + one, one},
		{"custom heading tag", "[details]\nStudio: Quillfeather\n[plot]\n" + one + "\n[screens]\n[img]https://img.test/1.jpg[/img]", one},
		{"spelled heading", "D E S C R I P T I O N\n" + one + "\nS C R E E N S\n" + two + two, one},
		{"details for want of better", "[b]Details[/b]\nHester goes to the market.\n[b]Screens[/b]", "Hester goes to the market."},
		{"longest block", two + "\n[img]https://img.test/1.jpg[/img]\n" + long, long},
		{"nested", "[center][size=3][color=#fff][b]" + one + "[/b][/color][/size][/center]", one},
		{"unclosed", "[center][size=3][b][i]" + one + "[/size]", one},
		{"broken tags", "[size=3 [b" + "\n" + one, one},
		{"tag that appears later", "[[b]b]" + one + "[[/b]/b]", one},
		{"link text stays", "Watch [url=https://site.test/hester]Hester Prynne[/url] as she goes to the market and tries to read the list.",
			"Watch Hester Prynne as she goes to the market and tries to read the list."},
		{"link as text", one + " [url=https://site.test]https://site.test[/url]", one},
		{"sentence with a link", one + " See more of it at www.site.test today! " + two, one + " " + two},
		{"bare domain", one + "\nQuillfeather.test", one},
		{"newer domain ending", one + "\nfree on quillfeather.today", one},
		{"quality label", one + "\nVideo Quality: HDRip", one},
		{"bare domain in a sentence", one + " Only on quillfeather.test for now. " + two, one + " " + two},
		{"unusual domain with a path", one + "\nshort.example/abc and more", one},
		{"disguised domain", one + "\nGo to quillfeather[.]com or quillfeather dot com", one},
		{"split link", one + "\nht[b]tps://site[/b].test/x", one},
		{"zero width in a link", one + "\nhtt\u200bps://site.test/x", one},
		{"entity in a link", one + "\nhttps&#58;//site.test/x", one},
		{"entities", "Hester &amp; Pearl go to the market with a list that they can&#39;t read, and nobody helps.",
			"Hester & Pearl go to the market with a list that they can't read, and nobody helps."},
		{"html", "<p>" + one + "</p><br/>" + "<div>" + two + "</div><a href=\"https://site.test/\">here</a>", long},
		{"quote and spoiler", "[quote]" + one + "[/quote][spoiler=Screens][img]https://img.test/1.jpg[/img][/spoiler]", one},
		{"table", "[table][tr][td][img]https://img.test/1.jpg[/img][/td][td]" + one + "[/td][/tr][/table]", one},
		{"uploader's words", one + "\nPlease seed after you finish, and look at my other uploads if you want to see more of her.", one},
		{"missing space", "That is the end.It was a long day for her and for all of the others.", "That is the end.It was a long day for her and for all of the others."},
		{"brackets that are no tag", "[Scene 2] " + one, "[Scene 2] " + one},
		{"no function words", "Blowjob Cowgirl Missionary Facial Stockings Blonde Brunette Redhead Tattoo Piercing Solo Lesbian Fetish", ""},
		{"tag list", "blowjob, cowgirl, reverse cowgirl, doggy style, missionary, facial, stockings, high heels, blonde", ""},
		{"links only", "[url=https://a.test/1][img]https://a.test/1.jpg[/img][/url]\nhttps://b.test/2\nwww.c.test", ""},
		{"links under a heading", "Links\n[url=https://a.test/1]Full size screenshot of the whole video in the best of qualities for you[/url]", ""},
		{"screenshots", "[b]Screenshots[/b]\n[thumb]https://a.test/1.jpg[/thumb]\n[imgnm]https://a.test/2.jpg[/imgnm]", ""},
		{"mediainfo", "[mediainfo]General\nComplete name                            : /home/me/The Scarlet Thread of the Old Town.mp4\n" +
			"Format                                   : MPEG-4\nDuration                                 : 25 min 13 s\n" +
			"Encoding settings                        : cabac=1 / ref=3 / deblock=1:0:0 / me=hex and the rest of it\n\nVideo\nCodec ID : avc1[/mediainfo]", ""},
		{"empty", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := FromTorrent(torrent.Meta{Description: tt.in}, time.Time{}, nil).Description
			if got != tt.want {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestDescriptionRepeatsNoOtherField(t *testing.T) {
	const text = "Hester is sent to the market with a list that she cannot read, and nobody there wants to help her."
	f := FromTorrent(torrent.Meta{
		Title:       "[Quillfeather] Hester Prynne & Roger Chilling - The Scarlet Thread",
		Tags:        []string{"hester.prynne", "roger.chilling"},
		Description: "Quillfeather\nThe Scarlet Thread\nHester Prynne, Roger Chilling\nNovember 2, 2025\n[Quillfeather] 2025-11-02 - The Scarlet Thread - VR\nPart one\n" + text,
	}, time.Time{}, nil)
	if f.Description != text {
		t.Errorf("got %q", f.Description)
	}
}

func TestDescriptionIsCapped(t *testing.T) {
	s := strings.Repeat("Hester goes to the märket and she is not in a hurry. ", 1000)
	got := describe(cleanText(stripMarkup(s)), func(string) bool { return false })
	if n := utf8.RuneCountInString(got); n > maxOutput || n < maxOutput/2 {
		t.Errorf("%d runes", n)
	}
	if !strings.HasSuffix(got, "hurry.") {
		t.Errorf("ends with %q", got[len(got)-20:])
	}
}

// A scan that starts over at every byte would show in the first, and in the
// second, which also runs all the patterns.
func TestHostileInputIsFast(t *testing.T) {
	units := []string{"[", "[[b]", "[img]", "[img]x", "[url=", "[url= a", "[/", "[b", "<a ", "<", "&", "a.", "a,", "Duration ",
		"Duration: ", ":", "A ", "\n", "[b]Plot[/b]", "&#91;", "\u0301", "%25", "&amp;", "passkey ", "a@", "[url=[1]", "a/ ", "//", "ab1", "a . ", "0a1b ", "0a1b2c3d\n", "passkey\n"}
	for _, unit := range units {
		scaletest.Linear(t, fmt.Sprintf("markup %q", unit), maxDescription/8, func(n int) func() {
			s := strings.Repeat(unit, n/len(unit))
			return func() { stripMarkup(s) }
		})
		scaletest.Linear(t, fmt.Sprintf("fields %q", unit), 512, func(n int) func() {
			s := strings.Repeat(unit, n/len(unit))
			return func() {
				FromTorrent(torrent.Meta{Title: s, Description: s, CoverURL: s, Tags: []string{s, s}}, time.Time{}, nil)
				FromFileName(s, []string{s}, nil)
			}
		})
	}
}

func TestFileNames(t *testing.T) {
	fixNow(t)
	pack := []string{"[Quillfeather] Hester Prynne - 23 Videos (2026-01-02) [1080p]", "hester.prynne", "roger.chilling", "big.tits", "inkwell.test", "blonde"}
	known := names.New([]names.Person{{Name: "Pearl Prynne", Aliases: []string{"Little Pearl"}}})
	tests := []struct {
		name, file   string
		hints        []string
		title        string
		studio, date string
		performers   string
		ok           bool
	}{
		{"name and title", "Hester Prynne - The Scarlet Thread.mp4", pack, "The Scarlet Thread", "", "", "Hester Prynne", true},
		{"release", "Quillfeather.26.05.23.Hester.Prynne.The.Scarlet.Thread.XXX.1080p.MP4-GRP.mp4", pack,
			"Hester Prynne The Scarlet Thread", "Quillfeather", "2026-05-23", "Hester Prynne", true},
		{"release of names only", "Quillfeather.26.05.23.Hester.Prynne.And.Roger.Chilling.1080p-GRP.mp4", pack,
			"", "Quillfeather", "2026-05-23", "Hester Prynne, Roger Chilling", false},
		{"underscores and id", "1234567_Hester Prynne_The-Scarlet-Thread.mp4", pack, "The Scarlet Thread", "", "", "Hester Prynne", true},
		{"underscores only", "Hester_Prynne_-_The_Scarlet_Thread_720p.mkv", pack, "The Scarlet Thread", "", "", "Hester Prynne", true},
		{"plus signs", "Hester+Prynne+-+The+Scarlet+Thread.mp4", pack, "The Scarlet Thread", "", "", "Hester Prynne", true},
		{"run together", "[ManyVids] hesterprynne - The Scarlet Thread 2020-01-07.mp4", pack, "The Scarlet Thread", "", "2020-01-07", "Hester Prynne", true},
		{"site from the pack", "Inkwell - The Scarlet Thread.mp4", pack, "The Scarlet Thread", "Inkwell", "", "", true},
		{"studio from the pack title", "Quillfeather - The Scarlet Thread.mp4", pack, "The Scarlet Thread", "Quillfeather", "", "", true},
		{"bracket with a hint", "[Inkwell] The Scarlet Thread.mp4", pack, "The Scarlet Thread", "Inkwell", "", "", true},
		{"bracket without a hint", "[Inkwell] The Scarlet Thread.mp4", nil, "The Scarlet Thread", "", "", "", false},
		{"first name in brackets", "[Anna] The Scarlet Thread.mp4", nil, "The Scarlet Thread", "", "", "", false},
		{"bracket like a studio", "[Quill And Thread] The Scarlet Thread.mp4", nil, "The Scarlet Thread", "Quill And Thread", "", "", true},
		{"note in brackets", "[Batch 3] The Scarlet Thread At Sea.mp4", nil, "The Scarlet Thread At Sea", "", "", "", false},
		{"site nobody confirms", "[tracker.example] Hester Prynne - The Scarlet Thread.mp4", pack, "The Scarlet Thread", "", "", "Hester Prynne", true},
		{"known ending nobody confirms", "[SomeTracker.test] The Scarlet Thread.mp4", nil, "The Scarlet Thread", "", "", "", false},
		{"hash", "The Scarlet Thread (2024-10-12) [" + hash40 + "].mp4", nil, "The Scarlet Thread", "", "2024-10-12", "", true},
		{"hash and underscores", "The_Scarlet_Thread_2024-10-12_" + hash40 + ".mp4", nil, "The Scarlet Thread", "", "2024-10-12", "", true},
		{"dotted end", "Hester Prynne - The Scarlet Thread.720p.x265.mkv", pack, "The Scarlet Thread", "", "", "Hester Prynne", true},
		{"known alias", "Little Pearl - The Scarlet Thread.mp4", nil, "The Scarlet Thread", "", "", "Pearl Prynne", true},
		{"unknown name", "Arthur Dimmes - The Scarlet Thread.mp4", pack, "Arthur Dimmes - The Scarlet Thread", "", "", "", false},
		{"title only", "The Scarlet Thread.mp4", pack, "The Scarlet Thread", "", "", "", false},
		{"no title", "Hester Prynne - 2026-01-02 - 1234567890.mp4", pack, "Hester Prynne", "", "2026-01-02", "", false},
		{"one word", "Hester Prynne - Thread.mp4", pack, "Thread", "", "", "Hester Prynne", false},
		{"number", "0123.mp4", pack, "0123", "", "", "", false},
		{"category", "Big Tits - The Scarlet Thread.mp4", pack, "Big Tits - The Scarlet Thread", "", "", "", false},
		{"empty", "", pack, "", "", "", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, ok := FromFileName(tt.file, tt.hints, known)
			got := []string{f.Title, f.Studio, dateString(f.Date), strings.Join(f.Performers, ", ")}
			want := []string{tt.title, tt.studio, tt.date, tt.performers}
			if !slices.Equal(got, want) || ok != tt.ok {
				t.Errorf("got  %q %v\nwant %q %v", got, ok, want, tt.ok)
			}
			if f.Description != "" || f.CoverURL != "" || f.Tags != nil || f.DurationSec != 0 {
				t.Errorf("fields of the pack: %+v", f)
			}
		})
	}
}

func checkFields(t *testing.T, f Fields) {
	t.Helper()
	low := strings.ToLower(f.Description)
	for _, bad := range []string{"[url", "[img", "http://", "https://", "www.", string(mark)} {
		if strings.Contains(low, bad) {
			t.Errorf("description contains %q: %q", bad, f.Description)
		}
	}
	if utf8.RuneCountInString(f.Description) > maxOutput {
		t.Error("description is too long")
	}
	text := append([]string{f.Title, f.Studio, f.Description}, f.Performers...)
	text = append(append(append(text, f.Tags...), f.Possible...), f.Ambiguous...)
	for _, s := range text {
		if !utf8.ValidString(s) {
			t.Errorf("invalid UTF-8: %q", s)
		}
	}
	for _, s := range text {
		if unsafe(s) {
			t.Errorf("unsafe: %q", s)
		}
	}
	if f.CoverURL != "" && coverURL(f.CoverURL) != f.CoverURL {
		t.Errorf("unsafe cover: %q", f.CoverURL)
	}
}

// checkClean cleans m and checks what would be stored of it.
func checkClean(t *testing.T, m torrent.Meta) {
	t.Helper()
	c := Clean(m)
	for _, s := range append([]string{c.Title, c.Description}, c.Tags...) {
		if unsafe(s) || !utf8.ValidString(s) {
			t.Errorf("stored text %q", s)
		}
	}
	for _, line := range strings.Split(c.Description, "\n") {
		if hasLink(line) {
			t.Errorf("stored line %q", line)
		}
	}
	if c.CoverURL != "" && coverURL(c.CoverURL) != c.CoverURL {
		t.Errorf("stored cover %q", c.CoverURL)
	}
	if again := Clean(c); !reflect.DeepEqual(again, c) {
		t.Errorf("cleaned twice: %+v, want %+v", again, c)
	}
}

func FuzzDescription(f *testing.F) {
	for _, s := range []string{
		"[b]Description[/b]\nHester goes to the market with a list that she cannot read, and nobody helps her.",
		"[url=https://a.test][img]https://a.test/1.jpg[/img][/url] [size=3][b", "[[b]url=x]ht[i]tps://a.test[/i]",
		"D E T A I L S\nDuration : 25 min 13 s", "&#91;url&#93; <a href=x>", "\xff[\xfe]",
		"Hester goes to the market and she reads [url=https://trk.test/t?id=[1]&passkey=K]the rest[/url] of it to all of them.",
	} {
		f.Add(s)
	}
	for _, s := range leaks {
		f.Add("Hester goes to the market with a list that she cannot read, and " + s + " helps her with it.")
	}
	f.Fuzz(func(t *testing.T, s string) {
		checkFields(t, FromTorrent(torrent.Meta{Description: s}, time.Time{}, nil))
		checkClean(t, torrent.Meta{Description: s})
	})
}

func FuzzTitle(f *testing.F) {
	f.Add("[Quillfeather] Hester Prynne - The Scarlet Thread (2026-04-15) [1080p]", "hester.prynne quillfeather.test", int64(1770000000))
	f.Add("Quillfeather.26.05.23.Hester.Prynne.XXX.1080p.MP4-GRP.mp4", "hester.prynne", int64(0))
	f.Add("1234567_Hester Prynne_The-Scarlet-Thread.mp4", "[Quill] pack", int64(0))
	f.Add("[A: B] C feat. D (E) | \xff {G", "a b c", int64(-1))
	for _, s := range leaks {
		f.Add("[Quillfeather] Hester Prynne - The Scarlet "+s+" Thread", "hester.prynne "+s, int64(0))
	}
	known := names.New([]names.Person{{Name: "Hester Prynne", Aliases: []string{"Hope"}}, {Name: "Hope"}})
	f.Fuzz(func(t *testing.T, title, tags string, created int64) {
		var when time.Time
		if created != 0 {
			when = time.Unix(created, 0)
		}
		list := strings.Fields(tags)
		checkClean(t, torrent.Meta{Title: title, Tags: list, CoverURL: title})
		for _, k := range []*names.Matcher{nil, known} {
			got := FromTorrent(torrent.Meta{Title: title, Tags: list, CoverURL: title}, when, k)
			checkFields(t, got)
			file, ok := FromFileName(title, list, k)
			checkFields(t, file)
			if file.Description != "" || file.CoverURL != "" || file.Tags != nil {
				t.Errorf("fields of the pack: %+v", file)
			}
			if ok && countWords(file.Title) < 2 {
				t.Errorf("accepted the title %q", file.Title)
			}
		}
	})
}

func TestStudioFromSite(t *testing.T) {
	for _, tt := range []struct {
		title, tag, studio string
		fromSite           bool
	}{
		{"[Quillfeather] The Scarlet Thread", "quillfeather.com", "Quillfeather", false},
		{"The Scarlet Thread", "quillfeather.com", "quillfeather", true},
		{"The Scarlet Thread", "blonde", "", false},
	} {
		f := FromTorrent(torrent.Meta{Title: tt.title, Tags: []string{tt.tag}}, time.Time{}, nil)
		if f.Studio != tt.studio || f.StudioFromSite != tt.fromSite {
			t.Errorf("%s with %s: studio %q, from a site tag: %v", tt.title, tt.tag, f.Studio, f.StudioFromSite)
		}
	}
}
