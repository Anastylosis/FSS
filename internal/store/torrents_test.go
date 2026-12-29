package store

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/models"
)

func torrentRow(name string, size int64, title string) (TorrentFile, models.Scene) {
	f := TorrentFile{Name: name, Size: size, Status: "matched", TorrentDetails: TorrentDetails{
		SiteStudio: true, Possible: []string{"Pearl"}, Sources: []string{"0011223344556677"},
	}}
	at := time.Date(2025, 5, 6, 7, 8, 9, 0, time.UTC)
	return f, models.Scene{
		ID: f.SceneID(), SiteID: TorrentSiteID, StudioURL: TorrentKey.String(), Title: title,
		Performers: []string{"Hester Prynne"}, Tags: []string{"Letters"}, ScrapedAt: at,
	}
}

func openTorrentDB(t *testing.T, path string) *SQLite {
	t.Helper()
	db, err := NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestTorrentsRoundTrip(t *testing.T) {
	db := openTorrentDB(t, filepath.Join(t.TempDir(), "a.db"))
	files, scenes, err := db.Torrents()
	if err != nil || files != nil || scenes != nil {
		t.Fatalf("an unused database gives %v, %v, %v", files, scenes, err)
	}
	if ok, err := tableExists(db.db, torrentFilesName); ok || err != nil {
		t.Fatalf("a read made the table: %v, %v", ok, err)
	}

	a, sa := torrentRow("a.mp4", 5, "One")
	b, sb := torrentRow("b.mp4", 6, "Two")
	bare := TorrentFile{Name: "c.mp4", Size: 7, Status: "pack"}
	if err := db.SaveTorrents([]TorrentFile{a, b, bare}, []models.Scene{sa, sb}); err != nil {
		t.Fatal(err)
	}
	changed := func() (n int) {
		if err := db.db.QueryRow(`SELECT total_changes()`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// On one connection, so that total_changes covers both saves.
	db.db.SetMaxOpenConns(1)
	before := changed()
	if err := db.SaveTorrents([]TorrentFile{a, b, bare}, []models.Scene{sa, sb}); err != nil {
		t.Fatal(err)
	}
	if n := changed() - before; n > 2 { // at most scraped_at of each scene
		t.Errorf("saving the same again changed %d rows", n)
	}
	files, scenes, err = db.Torrents()
	if err != nil || len(files) != 3 || len(scenes) != 2 {
		t.Fatalf("got %v, %v, %v", files, scenes, err)
	}
	if i := slices.IndexFunc(files, func(f TorrentFile) bool { return f.Name == "a.mp4" }); i < 0 || !reflect.DeepEqual(files[i], a) {
		t.Errorf("files = %+v", files)
	}

	if err := db.SaveTorrents([]TorrentFile{b}, []models.Scene{sb}); err != nil {
		t.Fatal(err)
	}
	if files, scenes, _ = db.Torrents(); len(files) != 1 || len(scenes) != 1 {
		t.Errorf("what is not passed stays: %v, %v", files, scenes)
	}
}

func TestTorrentsAreNoStudio(t *testing.T) {
	db := openTorrentDB(t, filepath.Join(t.TempDir(), "a.db"))
	f, sc := torrentRow("a.mp4", 5, "One")
	if err := db.SaveTorrents([]TorrentFile{f}, []models.Scene{sc}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertStudio(TorrentKey, models.Studio{URL: TorrentKey.String(), AddedAt: time.Now()}); !errors.Is(err, ErrTorrentKey) {
		t.Errorf("UpsertStudio: %v", err)
	}
	// An older fss can write the row all the same.
	if _, err := db.db.Exec(`INSERT INTO studios (url, site_id, name, added_at) VALUES (?, 'torrent', 'x', '2025-01-01T00:00:00Z')`, TorrentKey.url); err != nil {
		t.Fatal(err)
	}
	if list, err := db.ListStudios(); err != nil || len(list) != 0 {
		t.Errorf("ListStudios = %v, %v", list, err)
	}
	if list, total, err := db.ListStudiosPage(StudioQuery{Filter: "torrents"}); err != nil || len(list) != 0 || total != 0 {
		t.Errorf("ListStudiosPage = %v, %d, %v", list, total, err)
	}
	if n, err := db.SceneCounts(); err != nil || len(n) != 0 {
		t.Errorf("SceneCounts = %v, %v", n, err)
	}
	if err := db.LiveSceneRefs(func(studioURL, _, _ string) error { return errors.New(studioURL) }); err != nil {
		t.Errorf("LiveSceneRefs has %v", err)
	}
	if n, err := db.UnreferencedVocabulary(); err != nil || n["performers"]+n["tags"] != 0 {
		t.Errorf("the names of torrents count as unused: %v, %v", n, err)
	}
}

func TestForgetTorrents(t *testing.T) {
	db := openTorrentDB(t, filepath.Join(t.TempDir(), "a.db"))
	// No described video, so only the table knows about it.
	if err := db.SaveTorrents([]TorrentFile{{Name: "MARKER.mp4", Size: 7, Status: "pack"}}, nil); err != nil {
		t.Fatal(err)
	}
	keys, err := db.StoredKeys()
	if err != nil || !slices.Contains(keys, TorrentKey) {
		t.Fatalf("StoredKeys = %v, %v", keys, err)
	}
	fp, err := db.Footprint(TorrentKey)
	if err != nil || fp.TorrentFiles != 1 || !fp.Present() {
		t.Fatalf("Footprint = %+v, %v", fp, err)
	}
	other, err := db.Footprint(KeyFor("https://shop.test"))
	if err != nil || other.Present() {
		t.Errorf("another studio has %+v, %v", other, err)
	}
	one, err := db.Fingerprint(TorrentKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveTorrents([]TorrentFile{{Name: "MARKER.mp4", Size: 7, Status: "ambiguous"}}, nil); err != nil {
		t.Fatal(err)
	}
	if two, err := db.Fingerprint(TorrentKey); err != nil || one == two {
		t.Errorf("the fingerprint misses a change: %v", err)
	}
	present := db.Restore(TorrentKey, func(*RestoreTx) error { t.Error("restore runs over stored data"); return nil })
	if !errors.Is(present, ErrStudioPresent) {
		t.Errorf("Restore = %v", present)
	}
}

// The table needs no migration: every released schema takes the data, and the
// schema version stays what an older fss accepts.
func TestTorrentsInOldDatabases(t *testing.T) {
	for _, from := range releasedSchemas {
		name := "schema" + string(rune('0'+from)) + ".db"
		if from == 11 {
			name = "schema11.db"
		}
		data, err := os.ReadFile(filepath.Join("testdata", "migrations", name))
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "old.db")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		db := openTorrentDB(t, path)
		studios, err := db.ListStudios()
		if err != nil {
			t.Fatal(err)
		}
		f, sc := torrentRow("a.mp4", 5, "One")
		if err := db.SaveTorrents([]TorrentFile{f}, []models.Scene{sc}); err != nil {
			t.Fatalf("schema %d: %v", from, err)
		}
		if files, scenes, err := db.Torrents(); err != nil || len(files) != 1 || len(scenes) != 1 {
			t.Errorf("schema %d: %v, %v, %v", from, files, scenes, err)
		}
		if after, err := db.ListStudios(); err != nil || !reflect.DeepEqual(after, studios) {
			t.Errorf("schema %d: studios changed: %v", from, err)
		}
		var v string
		if err := db.db.QueryRow(`SELECT CAST(MAX(version) AS TEXT) FROM schema_version`).Scan(&v); err != nil {
			t.Fatal(err)
		}
		if v != "13" {
			t.Errorf("schema %d: version is %s", from, v)
		}
		if missing, err := db.MissingTables(); err != nil || len(missing) != 0 {
			t.Errorf("schema %d: missing %v, %v", from, missing, err)
		}
	}
}

func TestSceneIDStandsForNameAndSize(t *testing.T) {
	composed, decomposed := TorrentFile{Name: "caf\u00e9.mp4", Size: 1}, TorrentFile{Name: "cafe\u0301.mp4", Size: 1}
	if composed.SceneID() != decomposed.SceneID() {
		t.Error("two spellings of one name differ")
	}
	if (TorrentFile{Name: "a", Size: 11}).SceneID() == (TorrentFile{Name: "a1", Size: 1}).SceneID() {
		t.Error("name and size run together")
	}
	if id := composed.SceneID(); len(id) != 32 || strings.ToLower(id) != id {
		t.Errorf("id = %q", id)
	}
}
