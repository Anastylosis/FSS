package cmd

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

// The tests of --torrents together with stored scenes.

const shopURL = "https://shop.test/quill"

// shopScene has a value for every field, none of them a torrent's.
func shopScene(id, title string) models.Scene {
	return models.Scene{
		ID: id, SiteID: "quillshop", StudioURL: shopURL, URL: shopURL + "/" + id, Title: title,
		Description: "Short.", Date: time.Date(2024, 3, 3, 0, 0, 0, 0, time.UTC), Studio: "Quill Shop",
		Thumbnail: "https://img.test/shop" + id + ".jpg", Performers: []string{"Pearl Prynne"},
		Tags: []string{"Shop Tag"}, Categories: []string{"Shop Category"}, ScrapedAt: time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC),
	}
}

// threadScene is shopScene for the video of fullTorrent.
func threadScene(id string) models.Scene {
	sc := shopScene(id, "The Scarlet Thread")
	sc.Performers = []string{"Hester Prynne", "Pearl Prynne"}
	return sc
}

func plainScene(id, title string) models.Scene {
	return models.Scene{ID: id, SiteID: "quillshop", StudioURL: shopURL, URL: shopURL + "/" + id, Title: title, ScrapedAt: time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)}
}

func putStudio(t *testing.T, dir string, scenes ...models.Scene) string {
	t.Helper()
	data, err := json.Marshal(models.StudioFile{SchemaVersion: 1, StudioURL: shopURL, SceneCount: len(scenes), Scenes: scenes})
	if err != nil {
		t.Fatal(err)
	}
	return putFile(t, dir, "shop.json", data)
}

func putDB(t *testing.T, scenes ...models.Scene) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "shop.db")
	db, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err := db.Save(store.KeyFor(shopURL), scenes); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertStudio(store.KeyFor(shopURL), models.Studio{URL: shopURL, SiteID: "quillshop", Name: "Quill Shop", AddedAt: scenes[0].ScrapedAt}); err != nil {
		t.Fatal(err)
	}
	return path
}

// joinedFixture is torrentsFixture with a stored scene for some of the videos,
// and one video that only a stored scene describes.
func joinedFixture(t *testing.T) (videos, torrents, stored string) {
	t.Helper()
	videos, torrents = torrentsFixture(t, "https://img.test/cover.jpg?token=x")
	putFile(t, videos, "Market Day.mp4", []byte("market"))
	putFile(t, videos, "Twin Title.mp4", []byte("twin"))
	thread := threadScene("1") // by title and date
	thread.Tags, thread.Categories, thread.Thumbnail = nil, nil, ""
	walk := plainScene("2", "Walk in the Forest") // a title alone
	number := plainScene("3", "0042")             // the pack rule
	first, second := plainScene("5", "Twin Title"), plainScene("6", "Twin Title")
	first.Date, second.Date = thread.Date, thread.Date.AddDate(1, 0, 0)
	return videos, torrents, putStudio(t, t.TempDir(), thread, walk, number, shopScene("4", "Market Day"), first, second)
}

func TestGoldenIdentifyJoined(t *testing.T) {
	for _, mode := range []string{"dry", "apply"} {
		for _, format := range []string{"text", "json"} {
			t.Run(mode+"/"+format, func(t *testing.T) {
				videos, torrents, stored := joinedFixture(t)
				args := []string{videos, "--torrents", torrents, "--json", stored, "--format", format}
				if mode == "apply" {
					args = append(args, "--apply")
				}
				out, stderr, err := runTorrents(t, args...)
				if err != nil || stderr != "" {
					t.Fatalf("err = %v, stderr = %q", err, stderr)
				}
				checkGolden(t, "identify.joined-"+mode+"."+format+".golden", normalizeOut(out, videos, torrents))
				if mode == "apply" && format == "text" {
					checkGolden(t, "identify.joined-apply.report.golden", normalizeOut(readText(t, videos, "fss-report.txt"), videos))
					checkGolden(t, "identify.joined-apply.exact.nfo.golden", readText(t, videos, "exact.nfo"))
					checkGolden(t, "identify.joined-apply.stored.nfo.golden", readText(t, videos, "Market Day.nfo"))
				}
			})
		}
	}
}

func TestGoldenImportJoined(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		videos, torrents, stored := joinedFixture(t)
		r = newTorrentRig(t, r.srv) // the fixture took the config away
		r.dir = torrents
		r.srv.know("tag", "Red Hair")
		for i, name := range []string{"exact.mp4", "renamed.mp4", "0042.mp4", "Market Day.mp4", "Twin Title.mp4", "unknown.mp4", "double.mp4"} {
			size := int64(3 * testPiece)
			if i == 3 || i == 4 {
				size = 6
			}
			r.srv.add(srvScene{ID: i + 1, files: []srvFile{{filepath.Join(videos, name), size, 600}}})
		}
		for _, run := range [][]string{{"dry", "text"}, {"dry", "json"}, {"apply", "text"}} {
			args := []string{"--json", stored, "--format", run[1], "--cover"}
			if run[0] == "apply" {
				args = append(args[:4], "--apply")
			}
			out, _, err := r.run(args...)
			if err != nil {
				t.Fatal(err)
			}
			checkGolden(t, fmt.Sprintf("%s_import_joined-%s.%s.golden", r.srv.name(), run[0], run[1]), normalizeOut(out, r.data, videos, torrents))
		}
	})
}

// Every source and filter reaches the stored scenes, for all three commands.
func TestJoinedSourcesAndFilters(t *testing.T) {
	scene, gone := threadScene("1"), threadScene("2")
	now := scene.ScrapedAt
	gone.DeletedAt, gone.URL = &now, shopURL+"/gone"
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.fullTorrent("")
		r.here(1, "video.mp4")
		r.srv.add(srvScene{ID: 1, files: []srvFile{far("video.mp4")}})
		dir := t.TempDir()
		file, db := putStudio(t, dir, scene, gone), putDB(t, scene, gone)
		creators := t.TempDir()
		putFile(t, creators, "pearl.yaml", []byte("name: Pearl\nstores:\n  - url: "+shopURL+"\n"))
		for _, tc := range []struct {
			args []string
			fail bool
			urls int
		}{
			{[]string{"--json", file}, false, 1},
			{[]string{"--dir", dir}, false, 1},
			{[]string{"--db=" + db}, false, 1},
			{[]string{"--json", file, "--include-deleted"}, false, 2},
			{[]string{"--db=" + db, "--from-studio", "Quill Shop"}, false, 1},
			{[]string{"--dir", dir, "--from-performer", "Pearl Prynne"}, false, 1},
			{[]string{"--dir", dir, "--from-creator", "Pearl", "--creators-dir", creators}, false, 1},
			{[]string{"--dir", dir, "--from-performer", "Nobody"}, true, 0},
			{[]string{"--db=" + db, "--from-studio", "Nowhere"}, true, 0},
		} {
			for _, server := range []bool{true, false} {
				run := r.run
				if !server {
					run = r.identify
				}
				out, stderr, err := run(tc.args...)
				if (err != nil) != tc.fail {
					t.Fatalf("%v: %v\n%s%s", tc.args, err, out, stderr)
				}
				if tc.fail {
					continue
				}
				wantIn(t, out, "from the stored scene (quillshop, found by the torrent's title): title", "Loaded "+fmt.Sprint(tc.urls)+" FSS scenes")
				if server && strings.Count(out, shopURL+"/") != tc.urls {
					t.Errorf("%v: urls in\n%s", tc.args, out)
				}
			}
		}
		same(t, "writes", r.tr.writes(), 0)
	})
}

// The configured out_dir and database are no source for a run with --torrents.
func TestTorrentsNeverLoadTheDefaultSource(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.fullTorrent("")
		r.here(1, "video.mp4")
		if err := os.Remove(filepath.Join(r.data, "broken.json")); err != nil {
			t.Fatal(err)
		}
		putStudio(t, r.data, threadScene("1"))
		r.srv.add(srvScene{ID: 1, files: []srvFile{far("video.mp4")}})
		for _, format := range []string{"text", "json"} {
			server := r.mustRun("--format", format)
			local, _, err := r.identify("--format", format)
			if err != nil {
				t.Fatal(err)
			}
			for _, out := range []string{server, local} {
				for _, s := range []string{"tored", "FSS scenes", "fromTorrent", "shop"} {
					if strings.Contains(out, s) {
						t.Errorf("%q in\n%s", s, out)
					}
				}
			}
		}
	})
}

func TestImportJoinedFillsAndReverts(t *testing.T) {
	cover := coverServer(t)
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.fullTorrent(cover.URL + "/torrent.jpg")
		r.srv.know("tag", "red hair")
		sc := threadScene("1")
		sc.Tags, sc.Categories, sc.Description, sc.Thumbnail = nil, nil, "", cover.URL+"/shop.jpg?key=SHOPKEY"
		only := shopScene("2", "Market Day")
		only.Width, only.Thumbnail = 3840, cover.URL+"/two.jpg"
		stored := putStudio(t, t.TempDir(), sc, only)
		r.srv.add(srvScene{ID: 1, files: []srvFile{r.here(1, "renamed.mp4")}})
		r.srv.add(srvScene{ID: 2, files: []srvFile{{"/server/Market Day.mp4", 5, 600}}})
		mine := srvScene{
			ID: 3, files: []srvFile{{"/server/Market Day.mp4", 5, 600}}, Title: "Mine", Details: "My words", Date: "2030-01-01",
			Studio: "My Studio", Performers: []string{"Someone Else"}, Tags: []string{"mine"}, URLs: []string{"https://mine.test"}, Cover: true,
		}
		r.srv.add(mine)
		before := []srvScene{r.srv.get(1), r.srv.get(2), r.srv.get(3)}
		args := []string{"--json", stored, "--cover", "--cover-allow-private", "--resolution-tags"}

		dry := r.mustRun(args...)
		same(t, "writes of a dry run", r.tr.writes(), 0)
		wantIn(t, dry, "from the torrent: details, tags", "STORED", `+ tag       "Shop Tag"`, "2 would match", "1 already up-to-date")
		if strings.Contains(dry, "SHOPKEY") || strings.Contains(dry, "no effect") {
			t.Errorf("dry run:\n%s", dry)
		}

		r.mustRun(append(args, "--apply")...)
		want := srvScene{
			ID: 1, Title: "The Scarlet Thread", Details: threadPlot, Date: "2024-03-03", Studio: "Quill Shop",
			Performers: []string{"Hester Prynne", "Pearl Prynne"}, Tags: []string{"fss_import", "red hair"}, URLs: []string{shopURL + "/1"}, Cover: true,
		}
		same(t, "joined scene", r.srv.get(1), want)
		want = srvScene{
			ID: 2, Title: "Market Day", Details: "Short.", Date: "2024-03-03", Studio: "Quill Shop",
			Performers: []string{"Pearl Prynne"}, Tags: []string{"fss_import", "Shop Tag", "Shop Category", "4K Available"}, URLs: []string{shopURL + "/2"}, Cover: true,
		}
		same(t, "scene without a torrent", r.srv.get(2), want)
		same(t, "filled scene", r.srv.get(3), before[2])
		if n := len(r.changelog()); n != 2 {
			t.Errorf("%d changelog entries", n)
		}

		writes := r.tr.writes()
		wantIn(t, r.mustRun(append(args, "--apply")...), "3 already up-to-date")
		same(t, "writes of a second run", r.tr.writes(), writes)

		for id := 1; id <= 2; id++ {
			if out, stderr, err := r.command("revert", fmt.Sprint(id), "--apply"); err != nil {
				t.Fatalf("%v\n%s%s", err, out, stderr)
			}
			before[id-1].Cover = true // a revert never takes a cover away
			same(t, "reverted scene", r.srv.get(id), before[id-1])
		}
	})
}

// A filled field stays, whichever it is, with and without a torrent.
func TestImportJoinedNeverChangesAFilledField(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.fullTorrent("")
		stored := putStudio(t, t.TempDir(), threadScene("1"), shopScene("2", "Market Day"))
		for i, s := range []srvScene{
			{Title: "Mine"}, {Details: "My words"}, {Date: "2030-01-01"}, {Studio: "My Studio"},
			{Performers: []string{"Someone Else"}}, {Tags: []string{"mine"}}, {URLs: []string{"https://mine.test"}},
		} {
			for j, file := range []srvFile{far("video.mp4"), {"/server/Market Day.mp4", 5, 600}} {
				s.ID, s.files = 10*i+j+1, []srvFile{file}
				r.srv.add(s)
			}
		}
		r.mustRun("--json", stored, "--apply")
		for i := range 7 {
			for j := range 2 {
				got := r.srv.get(10*i + j + 1)
				kept := []bool{
					got.Title == "Mine", got.Details == "My words", got.Date == "2030-01-01", got.Studio == "My Studio",
					slices.Equal(got.Performers, []string{"Someone Else"}),
					slices.Equal(got.Tags, []string{"mine", "fss_import"}), slices.Equal(got.URLs, []string{"https://mine.test"}),
				}
				for field, k := range kept {
					if k != (field == i) {
						t.Errorf("field %d of scene %d: %+v", field, got.ID, got)
					}
				}
			}
		}
	})
}

func TestJoinedPerformersAreSettled(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.srv.know("performer", "Pearl Dimmesdale", "Pearl Prynne")
		r.srv.know("performer", "Roger Chilling")
		r.srv.know("performer", "Roger Chilling")
		r.srv.disambiguate(r.srv.know("performer", "Anne Hibbins"), "the elder")
		sc := shopScene("1", "Market Day")
		sc.Performers = []string{"pearl  prynne", "Roger Chilling", "Anne Hibbins", "New Person"}
		sc.Tags = []string{"Roger Chilling"} // the shop's own tags stay as they are
		stored := putStudio(t, t.TempDir(), sc)
		r.fullTorrent("")
		r.srv.add(srvScene{ID: 1, files: []srvFile{{"/server/Market Day.mp4", 5, 600}}})
		wantIn(t, r.mustRun("--json", stored, "--apply"), "ambiguous performers, not written: Roger Chilling", "possible performers, not written: Anne Hibbins")
		same(t, "performers", r.srv.get(1).Performers, []string{"Pearl Dimmesdale", "New Person"})

		putFile(t, r.videos, "Market Day.mp4", []byte("x"))
		out, stderr, err := r.identify("--json", stored, "--performers-from", r.srv.name(), "--apply")
		if err != nil {
			t.Fatalf("%v\n%s", err, stderr)
		}
		wantIn(t, out, "ambiguous performers, not written: Roger Chilling")
		nfo := readText(t, r.videos, "Market Day.nfo")
		same(t, "names in the .nfo", nfoValues(nfo, "name"), []string{"Pearl Dimmesdale", "New Person"})
		same(t, "tags in the .nfo", nfoValues(nfo, "tag"), []string{"Roger Chilling", "Shop Category"})
	})
}

// Several stored scenes: nothing is written, not even what the torrent knows.
func TestJoinedAmbiguousWritesNothing(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.srv.know("tag", "fss_import")
		r.fullTorrent("")
		r.here(1, "video.mp4")
		one, two := threadScene("1"), threadScene("2")
		one.Date = one.Date.AddDate(0, 0, -2)
		stored := putStudio(t, t.TempDir(), one, two)
		r.srv.add(srvScene{ID: 1, files: []srvFile{far("video.mp4")}})
		wantIn(t, r.mustRun("--json", stored, "--apply"), "AMBIGUOUS", "several stored scenes have the torrent's title", "1 ambiguous")
		wantIn(t, r.mustRun("--json", stored, "--format", "json"), `"candidates":2`)
		same(t, "writes", r.tr.writes(), 0)
		out, _, err := r.identify("--json", stored, "--apply")
		if err != nil {
			t.Fatal(err)
		}
		wantIn(t, out, "several stored scenes have the torrent's title")
		r.noNFO()
	})
}

func TestJoinedLeakNothing(t *testing.T) {
	cover := coverServer(t)
	info := torrentInfo("folder", torrentVideo{"video.mp4", videoBody(1)})
	info["source"] = "MARKERSOURCE"
	meta := torrentMeta(threadTitle, cover.URL+"/c.jpg?t=MARKERTOKEN", "hester.prynne", "red.hair")
	meta["description"] = "[b]Description[/b]\n" + threadPlot + " [url=https://tracker.test/MARKERLINK]more[/url] https://tracker.test/MARKERTEXT"
	tor := bdict{
		"announce":      "https://tracker.test/MARKERANNOUNCE/announce",
		"announce-list": []string{"https://tracker.test/MARKERLIST/announce"},
		"comment":       "https://tracker.test/details?id=MARKERCOMMENT",
		"info":          info, "metadata": meta,
	}
	check := leakCheck(info)
	hash := sha1.Sum([]byte(bencode(info)))
	bareThread := plainScene("1", "The Scarlet Thread")
	bareThread.Performers = []string{"Hester Prynne"}
	other := bareThread
	other.Performers = nil // a title alone, so its note is printed
	shopCover := bareThread
	shopCover.Thumbnail = cover.URL + "/shop.jpg?t=MARKERSHOP"
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		defer scraper.SetVerbose(0)
		putTorrent(t, r.dir, hex.EncodeToString(hash[:])+".torrent", tor)
		file := r.here(1, "video.mp4")
		id := 0
		for _, sc := range []models.Scene{bareThread, other, shopCover} {
			dir := t.TempDir()
			stored := putStudio(t, dir, sc)
			for _, args := range [][]string{
				{}, {"--format", "json"},
				{"--apply", "--cover"}, // refused: a private address
				{"--apply", "--cover", "--cover-allow-private", "--format", "json"},
			} {
				id++
				r.srv.add(srvScene{ID: id, files: []srvFile{file}})
				out, stderr, _ := r.run(append(args, "--json", stored, "-ddd")...)
				check(t, "stdout", out)
				check(t, "stderr", stderr)
				wantIn(t, out, "The Scarlet Thread")
			}
			for _, format := range []string{"text", "json"} {
				out, stderr, err := r.identify("--json", stored, "--format", format, "-ddd", "--apply", "--force", "--poster")
				if err != nil {
					t.Fatal(err)
				}
				check(t, "identify stdout", out)
				check(t, "identify stderr", stderr)
				nfo := readText(t, r.videos, "video.nfo")
				check(t, "the .nfo", nfo)
				wantIn(t, nfo, "The Scarlet Thread", threadPlot)
			}
		}
		check(t, "a request", strings.ReplaceAll(r.tr.raw.String(), "scene_marker", ""))
		log := readText(t, r.data, filepath.Base(r.changelogPath()))
		check(t, "the changelog", log)
		wantIn(t, log, "The Scarlet Thread", shopURL+"/1")
	})
}

// The stored scenes fall away when nothing but the title fits.
func TestJoinedNotes(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.fullTorrent("")
		stored := putStudio(t, t.TempDir(), plainScene("1", "The Scarlet Thread"))
		r.srv.add(srvScene{ID: 1, files: []srvFile{far("video.mp4")}})
		wantIn(t, r.mustRun("--json", stored, "--apply"), "a stored scene was not used: it has the torrent's title, but", "from the torrent: title")
		got := r.srv.get(1)
		if got.Title != "The Scarlet Thread" || got.URLs != nil {
			t.Errorf("got %+v", got)
		}
	})
}

// Shops that disagree are reported for the fields they gave, as without torrents.
func TestJoinedConflictsAndLooseMatches(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.fullTorrent("")
		one, two := shopScene("1", "Market Day"), shopScene("2", "Market Day")
		two.SiteID, two.Studio = "inkshop", "Ink Shop"
		stored := putStudio(t, t.TempDir(), one, two)
		file := srvFile{"/server/Market Day extra.mp4", 5, 600}
		r.srv.add(srvScene{ID: 1, files: []srvFile{file}})
		r.srv.add(srvScene{ID: 2, files: []srvFile{file}, Studio: "Mine"})
		out := r.mustRun("--json", stored)
		if strings.Count(out, "~ studio: kept quillshop, dropped inkshop: Ink Shop") != 1 {
			t.Errorf("output:\n%s", out)
		}
		wantIn(t, out, "from the stored scene (quillshop + inkshop): title")
		if n := strings.Count(r.mustRun("--json", stored, "--format", "json"), `"conflicts"`); n != 1 {
			t.Errorf("%d scenes with conflicts", n)
		}

		putFile(t, r.videos, "Market Day extra.mp4", []byte("x"))
		local, _, err := r.identify("--json", stored, "--format", "json")
		if err != nil {
			t.Fatal(err)
		}
		wantIn(t, local, `"confidence":"substring"`, `"sceneId":"1"`, `"sceneId":"2"`)
	})
}

func TestIdentifyJoinedCancelledAnywhere(t *testing.T) {
	videos, torrents, stored := joinedFixture(t)
	o := identifyOpts{dir: videos, torrents: []string{torrents}, src: sourceOpts{jsonFiles: []string{stored}}}
	for n := 0; ; n++ {
		res, err := identifyCore(&endingCtx{t.Context(), n}, &config.Config{}, o)
		if err == nil {
			return
		}
		if exitCodeOf(err) != ExitInterrupted || res == nil || !res.Interrupted {
			t.Fatalf("after %d checks: err = %v, result = %+v", n, err, res)
		}
	}
}

// What is known about the video decides, on the server too. far is 600 s long.
func TestImportJoinedContradictedScenes(t *testing.T) {
	other := shopScene("1", "Massage Day")
	other.Duration, other.Date = 660, time.Date(2019, 1, 1, 0, 0, 0, 0, time.UTC)
	performer := shopScene("1", "Massage Day")
	performer.Date = time.Date(2026, 4, 14, 0, 0, 0, 0, time.UTC)
	sibling := plainScene("2", "Massage Day")
	sibling.SiteID = "inkshop"
	early := shopScene("1", "Garden Walk")
	early.Performers = []string{"Hester Prynne"}
	undated := early
	undated.Date = time.Time{}
	for name, tc := range map[string]struct {
		file, title string
		scenes      []models.Scene
		urls        []string
	}{
		"rounded-length": {"a.mp4", "Massage Day", []models.Scene{other}, nil},
		"by-title":       {"a.mp4", "Massage Day", []models.Scene{performer}, nil},
		"by-name":        {"Massage Day.mp4", "Massage Day", []models.Scene{other}, nil},
		"bare-sibling":   {"Massage Day.mp4", "Massage Day", []models.Scene{other, sibling}, []string{shopURL + "/2"}},
		"part":           {"Garden Walk The Return.mp4", "Garden Walk The Return", []models.Scene{early}, nil},
		"undated-part":   {"Garden Walk The Return.mp4", "Garden Walk The Return", []models.Scene{undated}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			onBothServers(t, func(t *testing.T, r *torrentRig) {
				r.torrent(1, tc.file, "[Quillfeather] Hester Prynne - "+tc.title+" (2026-04-15)", "", "hester.prynne")
				r.srv.add(srvScene{ID: 1, files: []srvFile{far(tc.file)}})
				out := r.mustRun("--json", putStudio(t, t.TempDir(), tc.scenes...), "--apply")
				same(t, "scene", r.srv.get(1), srvScene{
					ID: 1, Title: tc.title, Date: "2026-04-15", Studio: "Quillfeather", Performers: []string{"Hester Prynne"},
					Tags: []string{"fss_import"}, URLs: tc.urls,
				})
				if tc.urls == nil {
					wantIn(t, out, "a stored scene was not used: ")
				}
			})
		})
	}
}
