package cmd

import (
	"context"
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/internal/scaletest"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

// The tests of torrent data that fss import --torrents keeps in the database.

func fssRun(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	stderr = captureStderr(t, func() { stdout, err = runGolden(t, args...) })
	if err != nil {
		stderr += err.Error()
	}
	return stdout, stderr, err
}

func mustFSS(t *testing.T, args ...string) string {
	t.Helper()
	out, stderr, err := fssRun(t, args...)
	if err != nil {
		t.Fatalf("%v: %v\n%s%s", args, err, out, stderr)
	}
	return out + stderr
}

// keep imports torrents into db.
func keep(t *testing.T, db string, torrents ...string) string {
	t.Helper()
	args := []string{"import", "--db=" + db}
	for _, p := range torrents {
		args = append(args, "--torrents", p)
	}
	return mustFSS(t, args...)
}

func newDB(t *testing.T) string { return filepath.Join(t.TempDir(), "kept.db") }

func torrentRows(t *testing.T, path string) []store.Torrent {
	t.Helper()
	db, err := store.OpenSQLiteExisting(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	list, err := db.Torrents()
	if err != nil {
		t.Fatal(err)
	}
	if scenes, err := db.Load(store.TorrentKey); err != nil || len(scenes) != 0 {
		t.Fatalf("scenes under the key: %v, %v", scenes, err)
	}
	return list
}

func dump(t *testing.T, path string) string {
	t.Helper()
	b, err := json.Marshal(torrentRows(t, path))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// sqlExec changes the database as an older fss or another program could.
func sqlExec(t *testing.T, path, query string, args ...any) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

func TestImportTorrentsToDatabase(t *testing.T) {
	_, torrents := torrentsFixture(t, "https://img.test/cover.jpg")
	db := newDB(t)

	out := mustFSS(t, "import", "--db="+db, "--torrents", torrents, "--dry-run")
	wantIn(t, out, "it would be created", "would import")
	if entries, _ := os.ReadDir(filepath.Dir(db)); len(entries) != 0 {
		t.Fatalf("a dry run created %v", entries)
	}

	out = keep(t, db, torrents)
	n := len(torrentRows(t, db))
	wantIn(t, out, fmt.Sprintf("Torrents: imported %d: %d new, 0 changed, 0 already stored", n, n), "The database holds torrent data of 8 video file(s)")

	before := dump(t, db)
	wantIn(t, keep(t, db, torrents), fmt.Sprintf("0 new, 0 changed, %d already stored", n))
	if dump(t, db) != before {
		t.Error("importing twice changed the data")
	}
	wantIn(t, mustFSS(t, "import", "--db="+db, "--torrents", torrents, "--dry-run"), fmt.Sprintf("would import %d: 0 new", n))
	if dump(t, db) != before {
		t.Error("a dry run changed the data")
	}
	// An import of a studio file leaves the torrent data alone.
	mustFSS(t, "import", "--db="+db, "--replace", putStudio(t, t.TempDir(), shopScene("1", "Market Day")))
	if dump(t, db) != before {
		t.Error("--replace of a studio changed the torrent data")
	}
}

func TestImportTorrentsArguments(t *testing.T) {
	_, torrents := torrentsFixture(t, "")
	db := newDB(t)
	reserved, err := json.Marshal(models.StudioFile{SchemaVersion: 1, StudioURL: store.TorrentKey.String(), Scenes: []models.Scene{shopScene("1", "x")}})
	if err != nil {
		t.Fatal(err)
	}
	file := putFile(t, t.TempDir(), "torrents.json", reserved)
	for want, args := range map[string][]string{
		"requires at least 1 arg":           {},
		"--replace cannot be combined with": {"--torrents", torrents, "--replace"},
		"needs a folder or a .torrent file": {"--torrents", ""},
		"no .json files found":              {t.TempDir(), "--torrents", torrents},
	} {
		_, stderr, err := fssRun(t, append([]string{"import", "--db=" + db}, args...)...)
		if err == nil || !strings.Contains(stderr, want) {
			t.Errorf("%v: %v\n%s", args, err, stderr)
		}
		if _, err := os.Stat(db); err == nil {
			t.Errorf("%v created the database", args)
		}
	}
	if out, stderr, err := fssRun(t, "import", "--db="+db, file); err == nil || !strings.Contains(out+stderr, "reserved for data from torrents") {
		t.Errorf("a studio file under the reserved key: %v\n%s%s", err, out, stderr)
	}
	// Both kinds in one run.
	out := mustFSS(t, "import", "--db="+db, putStudio(t, t.TempDir(), shopScene("1", "Market Day")), "--torrents", torrents)
	wantIn(t, out, "torrent data of 8 video file(s)", "shop.test/quill")
}

func TestImportTorrentsToDatabaseCancelled(t *testing.T) {
	_, torrents := torrentsFixture(t, "")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	db := newDB(t)
	if err := importTorrents(ctx, db, []string{torrents}, false, &strings.Builder{}); err == nil {
		t.Error("no error")
	}
	if _, err := os.Stat(db); err == nil {
		t.Error("the database was created")
	}
}

func TestImportTorrentsAcrossRuns(t *testing.T) {
	isolateXDG(t)
	one, two := t.TempDir(), t.TempDir()
	video := torrentVideo{"video.mp4", videoBody(1)}
	putTorrent(t, one, "a.torrent", bdict{"metadata": torrentMeta("[Quillfeather] Hester Prynne - One Side of It", ""), "info": torrentInfo("a", video)})
	putTorrent(t, two, "b.torrent", bdict{"metadata": torrentMeta("[Quillfeather] Hester Prynne - Another Side of It", ""), "info": torrentInfo("b", video)})
	db := newDB(t)
	keep(t, db, one)
	wantIn(t, keep(t, db, two), "1 new, 0 changed", "0 described, 1 with", "describes them differently: 1: video.mp4")
	// It stays so: which torrent is right is still unknown.
	wantIn(t, keep(t, db, one), "0 new, 0 changed, 1 already stored", "0 described")
	videos := t.TempDir()
	putFile(t, videos, video.name, video.body)
	out := mustFSS(t, "identify", videos, "--db="+db)
	if strings.Contains(out, "Side of It") {
		t.Errorf("an ambiguous video is described:\n%s", out)
	}
}

// Without torrent data for its videos, identify --db says and writes what it
// did before. With none in the database, not even a line is new.
func TestIdentifyDatabaseIsUnchanged(t *testing.T) {
	videos, _, stored := joinedFixture(t)
	// Two files for one .nfo, neither known; two of which one is known.
	putFile(t, videos, "nothing known.mkv", videoBody(31))
	putFile(t, videos, "nothing known.mp4", videoBody(32))
	putFile(t, videos, "Expired Link.mkv", videoBody(33))
	putFile(t, videos, "Expired Link.mp4", videoBody(34))
	expired := shopScene("77", "Expired Link")
	expired.StudioURL = "https://other.test/quill"
	expired.Thumbnail = "https://img.test/a.jpg?Expires=1000000000&Signature=x&Key-Pair-Id=y"
	market := shopScene("4", "Market Day")
	market.Thumbnail = "http://127.0.0.1:1/a.jpg" // refused without a lookup, whose error may hold a random port
	db := newDB(t)
	mustFSS(t, "import", "--db="+db, stored)
	mustFSS(t, "import", "--db="+db, putStudio(t, t.TempDir(), market))
	mustFSS(t, "import", "--db="+db, putStudio(t, t.TempDir(), expired))
	generated := regexp.MustCompile(`(?m)^# Generated: .*$`)
	run := func(format string) (string, map[string]string) {
		out, stderr, err := fssRun(t, "identify", videos, "--db="+db, "--format", format, "--apply", "--force", "--poster")
		if err != nil {
			stderr += err.Error()
		}
		nfos := map[string]string{}
		for _, p := range globAll(t, videos) {
			if ext := filepath.Ext(p); ext == ".nfo" || ext == ".txt" {
				nfos[filepath.Base(p)] = generated.ReplaceAllString(readText(t, videos, filepath.Base(p)), "")
			}
		}
		return out + stderr, nfos
	}
	elsewhere := t.TempDir()
	put := func(name string, v torrentVideo) {
		putTorrent(t, elsewhere, name+".torrent", bdict{"metadata": torrentMeta("[Quillfeather] Far Away", ""), "info": torrentInfo(name, v)})
	}
	put("z", torrentVideo{"away.mp4", []byte("other size")})
	put("y", torrentVideo{"same size.mp4", videoBody(35)}) // of the unknown videos
	for _, format := range []string{"text", "json"} {
		before, files := run(format)
		if strings.Contains(before, "orrent") {
			t.Fatalf("torrents in\n%s", before)
		}
		wantIn(t, before, "same NFO name as nothing known.mkv", "re-scrape the studio for a fresh URL")
		for _, name := range []string{"z", "y"} {
			keep(t, db, filepath.Join(elsewhere, name+".torrent"))
			after, filesAfter := run(format)
			if name == "y" {
				// A torrent of the same size is worth a note, but changes no result.
				wantIn(t, after, "same NFO name as nothing known.mkv", "re-scrape the studio for a fresh URL")
				for p, text := range filesAfter {
					filesAfter[p] = strings.ReplaceAll(text, " (a torrent has this size, but nothing else confirms it)", "")
				}
				same(t, format+" files", filesAfter, files)
				continue
			}
			if format == "text" {
				after = strings.Replace(after, "Loaded the torrent data of 1 video file(s)\n", "", 1)
			}
			same(t, format+" output", after, before)
			same(t, format+" files", filesAfter, files)
		}
		mustFSS(t, "forget", store.TorrentKey.String(), "--db="+db, "--apply")
	}
}

func TestIdentifyWithStoredTorrents(t *testing.T) {
	isolateXDG(t)
	videos, torrents := t.TempDir(), t.TempDir()
	put := func(seed int64, name, title string, meta func(bdict)) {
		putFile(t, videos, name, videoBody(seed))
		m := torrentMeta(title, "https://img.test/cover.jpg", "hester.prynne", "letters")
		m["description"] = "[b]Description[/b]\n" + threadPlot
		if meta != nil {
			meta(m)
		}
		putTorrent(t, torrents, fmt.Sprintf("%d.torrent", seed), bdict{"metadata": m, "info": torrentInfo(fmt.Sprint(seed), torrentVideo{name, videoBody(seed)})})
	}
	put(1, "The Scarlet Thread.mp4", threadTitle, nil)
	put(2, "Market Day.mp4", "[Inkwell] Roger Chilling - Nothing Alike At All (2019-01-01)", nil)
	put(3, "only.mp4", "[Quillfeather] Hester Prynne - Only In A Torrent (2024-05-06)", nil)
	thread := threadScene("1")
	thread.Description, thread.Tags, thread.Categories = "", nil, nil
	market := shopScene("2", "Market Day")
	market.Description = ""
	db := newDB(t)
	mustFSS(t, "import", "--db="+db, putStudio(t, t.TempDir(), thread, market))
	keep(t, db, torrents)
	if err := os.RemoveAll(torrents); err != nil {
		t.Fatal(err)
	}

	out := mustFSS(t, "identify", videos, "--db="+db, "--apply")
	wantIn(t, out, "Loaded the torrent data of 3 video file(s)")
	filled := readText(t, videos, "The Scarlet Thread.nfo")
	wantIn(t, filled, "<title>The Scarlet Thread</title>", "<studio>Quill Shop</studio>", threadPlot, "Pearl Prynne", "etters", "2024-03-03")
	other := readText(t, videos, "Market Day.nfo")
	if strings.Contains(other, threadPlot) || strings.Contains(other, "etters") || !strings.Contains(other, "<title>Market Day</title>") {
		t.Errorf("a torrent of something else is used:\n%s", other)
	}
	wantIn(t, readText(t, videos, "only.nfo"), "Only In A Torrent", "Quillfeather", "Hester Prynne", threadPlot)

	// The same with only torrent data in the database, and with --torrents.
	alone := newDB(t)
	if err := os.Mkdir(torrents, 0o755); err != nil {
		t.Fatal(err)
	}
	put(3, "only.mp4", "[Quillfeather] Hester Prynne - Only In A Torrent (2024-05-06)", nil)
	keep(t, alone, filepath.Join(torrents, "3.torrent"))
	wantIn(t, mustFSS(t, "identify", videos, "--force", "--db="+alone), "Only In A Torrent")
	empty := t.TempDir()
	putTorrent(t, empty, "x.torrent", bdict{"info": torrentInfo("x", torrentVideo{"else.mp4", []byte("abc")})})
	wantIn(t, mustFSS(t, "identify", videos, "--force", "--db="+alone, "--torrents", empty), "Only In A Torrent")
	// A filter asks for scenes, and there are none.
	if _, _, err := fssRun(t, "identify", videos, "--db="+alone, "--from-studio", "x"); err == nil {
		t.Error("a filter on a database without scenes is no error")
	}
}

func TestIdentifyPerformersFromWithDatabase(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.srv.know("performer", "Hester Prynne", "Lady Scarlet")
		r.torrent(1, "video.mp4", "[Quillfeather] Lady Scarlet - The Letter (2024-01-01)", "", "lady.scarlet")
		r.here(1, "video.mp4")
		db := newDB(t)
		keep(t, db, r.dir)
		if _, _, err := r.identify(); err != nil { // writes the config
			t.Fatal(err)
		}
		mustFSS(t, "identify", r.videos, "--db="+db, "--performers-from", r.srv.name(), "--apply")
		wantIn(t, readText(t, r.videos, "video.nfo"), "<name>Hester Prynne</name>", "<title>The Letter</title>")
		plain := putDB(t, shopScene("1", "Market Day"))
		_, stderr, err := fssRun(t, "identify", r.videos, "--db="+plain, "--performers-from", r.srv.name())
		if err == nil || !strings.Contains(stderr, "holds no torrent data") {
			t.Errorf("err = %v\n%s", err, stderr)
		}
		same(t, "writes", r.tr.writes(), 0)
	})
}

// A server import uses the stored torrent data only when asked to, and then as
// it would use the torrents.
func TestServerImportWithStoredTorrents(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.fullTorrent("")
		r.srv.know("tag", "Red Hair")
		db := newDB(t)
		sc := shopScene("9", "Market Day")
		mustFSS(t, "import", "--db="+db, putStudio(t, t.TempDir(), sc))
		add := func(id int) { r.srv.add(srvScene{ID: id, files: []srvFile{far("video.mp4")}}) }
		add(1)

		before, _, err := r.command("import", "--db="+db, "--format", "json")
		if err != nil {
			t.Fatal(err)
		}
		requests := len(r.tr.keys)
		keep(t, db, r.dir)
		after, _, err := r.command("import", "--db="+db, "--format", "json")
		if err != nil {
			t.Fatal(err)
		}
		same(t, "a plain --db run", after, before)
		same(t, "its requests", len(r.tr.keys), 2*requests)

		fromFiles, _, err := r.command("import", "--torrents", r.dir, "--db="+db, "--format", "json")
		if err != nil {
			t.Fatal(err)
		}
		fromDB, _, err := r.command("import", "--db="+db, "--db-torrents", "--format", "json")
		if err != nil {
			t.Fatal(err)
		}
		var a, b map[string]any
		if json.Unmarshal([]byte(fromFiles), &a) != nil || json.Unmarshal([]byte(fromDB), &b) != nil {
			t.Fatalf("no JSON:\n%s\n%s", fromFiles, fromDB)
		}
		delete(a, "torrents")
		delete(b, "torrents")
		same(t, "the result from the database", b, a)

		out, stderr, err := r.command("import", "--db="+db, "--db-torrents", "--apply")
		if err != nil {
			t.Fatalf("%v\n%s%s", err, out, stderr)
		}
		got := r.srv.get(1)
		if got.Title != "The Scarlet Thread" || got.Details != threadPlot || slices.Contains(got.Tags, "Letters") || !slices.Contains(got.Tags, "Red Hair") {
			t.Errorf("got %+v\n%s", got, out)
		}
		same(t, "journaled", len(r.changelog()), 1)

		r.srv.add(srvScene{ID: 2, files: []srvFile{far("video.mp4")}, Title: "Mine", Details: "My words"})
		if _, stderr, err := r.command("import", "--db="+db, "--db-torrents", "--apply"); err != nil {
			t.Fatal(stderr)
		}
		if got := r.srv.get(2); got.Title != "Mine" || got.Details != "My words" {
			t.Errorf("a filled field was changed: %+v", got)
		}

		plain := putDB(t, sc)
		_, stderr, err = r.command("import", "--db="+plain, "--db-torrents")
		if err == nil || !strings.Contains(stderr, "holds no torrent data") {
			t.Errorf("err = %v\n%s", err, stderr)
		}
		alone := newDB(t)
		keep(t, alone, r.dir)
		add(3)
		if _, stderr, err := r.command("import", "--db="+alone, "--db-torrents", "--apply"); err != nil {
			t.Fatal(stderr)
		}
		same(t, "title from torrent data alone", r.srv.get(3).Title, "The Scarlet Thread")
	})
}

// A name that only the server knows keeps the scene of someone else out, for
// stored torrents as for files.
func TestKnownNamesContradictStoredScene(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.srv.know("performer", "Hester Prynne")
		r.torrent(1, "The Harbour Letter.mp4", "[Quillfeather] The Harbour Letter with Hester Prynne", "")
		sc := shopScene("9", "The Harbour Letter")
		sc.Performers = []string{"Pearl Chilling"}
		db := putDB(t, sc)
		keep(t, db, r.dir)
		for id, args := range [][]string{{"--torrents", r.dir}, {"--db-torrents"}, {"--torrents", r.dir, "--db-torrents"}} {
			r.srv.add(srvScene{ID: id + 1, files: []srvFile{far("The Harbour Letter.mp4")}})
			if _, stderr, err := r.command("import", append([]string{"--db=" + db, "--apply"}, args...)...); err != nil {
				t.Fatal(stderr)
			}
			got := r.srv.get(id + 1)
			if got.Studio != "Quillfeather" || !slices.Equal(got.Performers, []string{"Hester Prynne"}) || len(got.URLs) != 0 {
				t.Errorf("%v: got %+v", args, got)
			}
		}
	})
}

func TestForgetAndRestoreTorrents(t *testing.T) {
	for _, all := range []bool{false, true} {
		t.Run(fmt.Sprintf("all=%v", all), func(t *testing.T) {
			forgetEnv(t)
			_, torrents := torrentsFixture(t, "")
			db := putDB(t, shopScene("1", "Market Day"))
			keep(t, db, torrents)
			before, shop := dump(t, db), snapshot(t, db, shopURL)
			o := dbOpts(db, store.TorrentKey.String())
			o.apply, o.yes = true, true
			if all {
				o = forgetOpts{db: &db, all: true, apply: true, yes: true}
			}
			res, err := forgetCore(context.Background(), nil, o)
			if err != nil {
				t.Fatalf("%v: %+v", err, res)
			}
			if rows := torrentRows(t, db); len(rows) != 0 {
				t.Fatalf("left %v", rows)
			}
			// As an older fss leaves it when it restores this trash.
			sqlExec(t, db, `INSERT INTO studios (url, site_id, name, added_at) VALUES (?, 'torrent', 'x', '2025-01-01T00:00:00Z')`, store.TorrentKey.String())
			if !all && snapshot(t, db, shopURL) != shop {
				t.Error("another studio changed")
			}
			res2, err := forgetCore(context.Background(), nil, forgetOpts{db: &db, restore: true, apply: true})
			if err != nil {
				t.Fatalf("%v: %+v", err, res2)
			}
			if got := dump(t, db); got != before {
				t.Errorf("restored\n%s\nwant\n%s", got, before)
			}
			if snapshot(t, db, shopURL) != shop {
				t.Error("the other studio is not back")
			}
		})
	}
}

// A name that is not valid UTF-8 cannot be written to JSON, neither in the
// database nor in the trash, and has to be found again all the same.
func TestTorrentDataWithInvalidNames(t *testing.T) {
	const name = "Quillfeather - Hester Prynne - The Caf\xe9 Letter \xff.mp4"
	for _, all := range []bool{false, true} {
		forgetEnv(t)
		torrents, videos := t.TempDir(), t.TempDir()
		putTorrent(t, torrents, "a.torrent", bdict{"metadata": torrentMeta(threadTitle, ""), "info": torrentInfo("a\xff", torrentVideo{name, videoBody(1)})})
		putTorrent(t, torrents, "b.torrent", bdict{"info": torrentInfo("b", torrentVideo{"x.mp4", videoBody(2)}, torrentVideo{"y\xfe.mp4", videoBody(3)})})
		if err := os.WriteFile(filepath.Join(videos, name), videoBody(1), 0o600); err != nil {
			t.Skip("this file system takes no such name")
		}
		db := newDB(t)
		keep(t, db, torrents)
		wantIn(t, keep(t, db, torrents), "0 new, 0 changed, 2 already stored")
		before := dump(t, db)
		found := mustFSS(t, "identify", videos, "--db="+db)
		wantIn(t, found, "1 would match")
		o := dbOpts(db, store.TorrentKey.String())
		if all {
			o = forgetOpts{db: &db, all: true}
		}
		o.apply, o.yes = true, true
		if _, err := forgetCore(context.Background(), nil, o); err != nil {
			t.Fatal(err)
		}
		same(t, "rows left", len(torrentRows(t, db)), 0)
		if _, err := forgetCore(context.Background(), nil, forgetOpts{db: &db, restore: true, apply: true}); err != nil {
			t.Fatal(err)
		}
		same(t, "restored", dump(t, db), before)
		same(t, "identify", mustFSS(t, "identify", videos, "--db="+db), found)
		wantIn(t, keep(t, db, torrents), "0 new, 0 changed, 2 already stored")
	}
}

// Whatever is stored under the reserved key goes to the trash before it is
// deleted, also scenes that no version of fss should have left there.
func TestForgetKeepsStrayScenes(t *testing.T) {
	for _, with := range []bool{false, true} {
		for _, all := range []bool{false, true} {
			forgetEnv(t)
			_, torrents := torrentsFixture(t, "")
			db := putDB(t, shopScene("1", "Market Day"))
			if with {
				keep(t, db, torrents)
			}
			stray := shopScene("9", "A Stray Scene")
			load := func() []models.Scene {
				st, err := store.OpenSQLiteExisting(db)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = st.Close() }()
				scenes, err := st.Load(store.TorrentKey)
				if err != nil {
					t.Fatal(err)
				}
				return scenes
			}
			st, err := store.NewSQLite(db)
			if err != nil {
				t.Fatal(err)
			}
			stray.StudioURL = store.TorrentKey.String()
			if err := errors.Join(st.Save(store.TorrentKey, []models.Scene{stray}), st.Close()); err != nil {
				t.Fatal(err)
			}
			before := load()
			o := dbOpts(db, store.TorrentKey.String())
			if all {
				o = forgetOpts{db: &db, all: true}
			}
			o.apply, o.yes = true, true
			if _, err := forgetCore(context.Background(), nil, o); err != nil {
				t.Fatal(err)
			}
			same(t, "scenes left", len(load()), 0)
			if _, err := forgetCore(context.Background(), nil, forgetOpts{db: &db, restore: true, apply: true}); err != nil {
				t.Fatal(err)
			}
			after := load()
			if len(before) != 1 || len(after) != 1 || after[0].Title != "A Stray Scene" || after[0].ID != before[0].ID {
				t.Errorf("torrents %v, all %v: restored %+v, want %+v", with, all, after, before)
			}
		}
	}
}

// A pack is read once, not once per video.
func TestImportLargePack(t *testing.T) {
	isolateXDG(t)
	scaletest.Linear(t, "two imports", 250, func(n int) func() {
		files := make([]bdict, 0, n)
		for i := range n {
			files = append(files, bdict{"length": 1000 + i, "path": []string{fmt.Sprintf("Quillfeather - Hester Prynne - The Letter Number %d.mp4", i)}})
		}
		dir, db := t.TempDir(), newDB(t)
		putTorrent(t, dir, "a.torrent", bdict{"metadata": torrentMeta("Everything of Quillfeather", "", "hester.prynne"), "info": bdict{"name": "a", "files": files}})
		return func() {
			wantIn(t, keep(t, db, dir), "1 new", fmt.Sprintf("Their %d video file(s): %d described", n, n))
			wantIn(t, keep(t, db, dir), "0 new, 0 changed, 1 already stored")
		}
	})
}

// Nothing that walks the studios may take the torrent data for one: it would
// be listed, exported or fetched.
func TestTorrentDataIsNoStudioAnywhere(t *testing.T) {
	_, torrents := torrentsFixture(t, "https://img.test/cover.jpg")
	db := putDB(t, shopScene("1", "Market Day"))
	keep(t, db, torrents)
	host := strings.TrimPrefix(store.TorrentKey.String(), "https://")

	out := t.TempDir()
	for _, args := range [][]string{
		{"list-studios", "--db=" + db}, {"list-studios", "--db=" + db, "--format", "json"},
		{"export", "--db=" + db, "--out-dir", out},
		{"scenes", "--db=" + db}, {"scenes", "--db=" + db, "--format", "json"},
		{"compare", "--db=" + db}, {"creators", "suggest", "--db=" + db},
		{"stats", "--db=" + db},
	} {
		stdout, stderr, _ := fssRun(t, args...)
		if s := stdout + stderr; strings.Contains(s, host) || strings.Contains(s, "Scarlet Thread") {
			t.Errorf("%v shows the torrent data:\n%s", args, s)
		}
	}
	for _, p := range globAll(t, out) {
		if strings.Contains(filepath.Base(p), "torrents") {
			t.Errorf("exported %s", p)
		}
	}
	if _, stderr, err := fssRun(t, "export", store.TorrentKey.String(), "--db="+db, "--out-dir", out); err == nil || !strings.Contains(stderr, "not exported") {
		t.Errorf("export of the key: %v\n%s", err, stderr)
	}
	if s, err := scraper.ForURL(store.TorrentKey.String()); err == nil {
		t.Errorf("%s claims the key", s.ID())
	}
}

func TestStoredTorrentsLeakNothing(t *testing.T) {
	defer scraper.SetVerbose(0)
	info := torrentInfo("MARKERFOLDER", torrentVideo{"video.mp4", videoBody(1)})
	info["source"] = "MARKERSOURCE"
	hash := sha1.Sum([]byte(bencode(info)))
	name := hex.EncodeToString(hash[:])
	meta := torrentMeta(threadTitle+" https://tracker.test/MARKERTITLE", "https://img.test/"+name+".jpg?t=MARKERTOKEN", "hester.prynne", "red.hair", "https://tracker.test/MARKERTAG")
	meta["description"] = "[b]Description[/b]\n" + threadPlot + " [url=https://tracker.test/MARKERLINK]more[/url] https://tracker.test/MARKERTEXT"
	tor := bdict{
		"announce":      "https://tracker.test/MARKERANNOUNCE/announce",
		"announce-list": []string{"https://tracker.test/MARKERLIST/announce"},
		"comment":       "https://tracker.test/details?id=MARKERCOMMENT",
		"info":          info, "metadata": meta,
	}
	// Of a pack, neither the description nor the cover is of use.
	pack := bdict{
		"info":     torrentInfo("A Pack https://tracker.test/MARKERPACK", torrentVideo{"one.mp4", videoBody(5)}, torrentVideo{"two.mp4", videoBody(6)}),
		"metadata": bdict{"title": "A Pack " + name, "description": "MARKERPACKTEXT", "cover url": "https://img.test/MARKERPACKCOVER.jpg", "taglist": []string{name}},
	}
	check := leakCheck(info)
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		putTorrent(t, r.dir, name+".torrent", tor)
		putTorrent(t, r.dir, "pack.torrent", pack)
		path := newDB(t)
		// Held open, so that the -wal is not folded into the file.
		hold, err := store.NewSQLite(path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = hold.Close() }()
		check(t, "the import", keep(t, path, r.dir)+mustFSS(t, "import", "--db="+path, "--torrents", r.dir, "--dry-run", "-ddd"))
		if rows := torrentRows(t, path); len(rows) != 2 {
			t.Fatalf("rows = %v", rows)
		}
		files := globAll(t, filepath.Dir(path))
		files = slices.DeleteFunc(files, func(p string) bool { return filepath.Base(p) == ".locks" })
		stored := ""
		for _, p := range files {
			raw := readText(t, filepath.Dir(p), filepath.Base(p))
			check(t, filepath.Base(p), strings.ReplaceAll(raw, "\x1b", "")) // binary
			if strings.Contains(raw, r.dir) || strings.Contains(raw, ".torrent") {
				t.Errorf("%s names the torrent file", filepath.Base(p))
			}
			stored += raw
		}
		if len(files) < 2 || !strings.Contains(stored, threadPlot) {
			t.Fatalf("the data is not in %v", files)
		}

		r.here(1, "video.mp4")
		r.srv.add(srvScene{ID: 1, files: []srvFile{far("video.mp4")}})
		for _, format := range []string{"text", "json"} {
			check(t, "identify", mustFSS(t, "identify", r.videos, "--db="+path, "--apply", "--force", "-ddd", "--format", format))
			out, stderr, err := r.command("import", "--db="+path, "--db-torrents", "--apply", "-ddd", "--format", format)
			if err != nil {
				t.Fatal(stderr)
			}
			check(t, "the server import", out+stderr)
		}
		check(t, "the .nfo", readText(t, r.videos, "video.nfo"))
		check(t, "a request", strings.ReplaceAll(r.tr.raw.String(), "scene_marker", ""))
	})
}

func TestGoldenStoredTorrents(t *testing.T) {
	videos, torrents, stored := joinedFixture(t)
	db := newDB(t)
	mustFSS(t, "import", "--db="+db, stored)
	checkGolden(t, "import.torrents-dry.text.golden", normalizeOut(mustFSS(t, "import", "--db="+db, "--torrents", torrents, "--dry-run"), db, torrents))
	checkGolden(t, "import.torrents.text.golden", normalizeOut(keep(t, db, torrents), db, torrents))
	for _, format := range []string{"text", "json"} {
		checkGolden(t, "identify.stored-torrents."+format+".golden", normalizeOut(mustFSS(t, "identify", videos, "--db="+db, "--format", format), db, videos))
	}
}
