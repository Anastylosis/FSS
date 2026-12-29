package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/models"
)

func torrentRow(id, text string) Torrent {
	return Torrent{ID: id, Data: json.RawMessage(`{"files":[{"name":"` + text + `","size":7}]}`)}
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
	list, err := db.Torrents()
	if err != nil || list != nil {
		t.Fatalf("an unused database gives %v, %v", list, err)
	}
	if ok, err := tableExists(db.db, torrentsName); ok || err != nil {
		t.Fatalf("a read made the table: %v, %v", ok, err)
	}

	a, b := torrentRow("a", "One"), torrentRow("b", "Two")
	if err := db.SaveTorrents([]Torrent{b, a}); err != nil {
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
	var indented []Torrent // as the trash has it
	if text, err := json.MarshalIndent([]Torrent{a, b}, "", "  "); err != nil {
		t.Fatal(err)
	} else if err := json.Unmarshal(text, &indented); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveTorrents(indented); err != nil {
		t.Fatal(err)
	}
	if n := changed() - before; n != 0 {
		t.Errorf("saving the same again changed %d rows", n)
	}
	if list, err = db.Torrents(); err != nil || !reflect.DeepEqual(list, []Torrent{a, b}) {
		t.Fatalf("got %s, %v", list, err)
	}

	b2 := torrentRow("b", "Three")
	if err := db.SaveTorrents([]Torrent{b2}); err != nil {
		t.Fatal(err)
	}
	if list, _ = db.Torrents(); !reflect.DeepEqual(list, []Torrent{b2}) {
		t.Errorf("what is not passed stays: %s", list)
	}
}

func TestTorrentsAreNoStudio(t *testing.T) {
	db := openTorrentDB(t, filepath.Join(t.TempDir(), "a.db"))
	if err := db.SaveTorrents([]Torrent{torrentRow("a", "One")}); err != nil {
		t.Fatal(err)
	}
	// An older fss that restores a trash can write rows under the key.
	sc := models.Scene{ID: "1", SiteID: "torrent", StudioURL: TorrentKey.String(), Title: "One", Performers: []string{"Hester Prynne"}, Tags: []string{"Letters"}, ScrapedAt: time.Now()}
	if err := db.Save(TorrentKey, []models.Scene{sc}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertStudio(TorrentKey, models.Studio{URL: TorrentKey.String(), AddedAt: time.Now()}); !errors.Is(err, ErrTorrentKey) {
		t.Errorf("UpsertStudio: %v", err)
	}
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
	if err := db.SaveTorrents([]Torrent{torrentRow("a", "One")}); err != nil {
		t.Fatal(err)
	}
	keys, err := db.StoredKeys()
	if err != nil || !slices.Contains(keys, TorrentKey) {
		t.Fatalf("StoredKeys = %v, %v", keys, err)
	}
	fp, err := db.Footprint(TorrentKey)
	if err != nil || fp.Torrents != 1 || !fp.Present() {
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
	if err := db.SaveTorrents([]Torrent{torrentRow("a", "Two")}); err != nil {
		t.Fatal(err)
	}
	if two, err := db.Fingerprint(TorrentKey); err != nil || one == two {
		t.Errorf("the fingerprint misses a change: %v", err)
	}
	present := db.Restore(TorrentKey, func(*RestoreTx) error { t.Error("restore runs over stored data"); return nil })
	if !errors.Is(present, ErrStudioPresent) {
		t.Errorf("Restore = %v", present)
	}

	if err := db.Forget(TorrentKey); err != nil {
		t.Fatal(err)
	}
	// The row says nothing, so it is neither data to forget nor in the way.
	if _, err := db.db.Exec(`INSERT INTO studios (url, site_id, name, added_at) VALUES (?, 'torrent', 'x', '2025-01-01T00:00:00Z')`, TorrentKey.url); err != nil {
		t.Fatal(err)
	}
	if fp, err := db.Footprint(TorrentKey); err != nil || fp.Present() {
		t.Errorf("Footprint = %+v, %v", fp, err)
	}
	if keys, err := db.StoredKeys(); err != nil || slices.Contains(keys, TorrentKey) {
		t.Errorf("StoredKeys = %v, %v", keys, err)
	}
	ran := false
	if err := db.Restore(TorrentKey, func(*RestoreTx) error { ran = true; return nil }); err != nil || !ran {
		t.Errorf("Restore = %v, ran %v", err, ran)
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
		if err := db.SaveTorrents([]Torrent{torrentRow("a", "One")}); err != nil {
			t.Fatalf("schema %d: %v", from, err)
		}
		if list, err := db.Torrents(); err != nil || len(list) != 1 {
			t.Errorf("schema %d: %v, %v", from, list, err)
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

// Damaged rows survive the trash byte by byte.
func TestDamagedTorrentsRoundTrip(t *testing.T) {
	in := []Torrent{torrentRow("a", "One")}
	for i, data := range []string{"", "null", `{"files":[`, `{ "files" : "x" }`, `{"files":"<x>"}`, "\xff\xfe", "\"\xff\"", "{}\n", "\u2028"} {
		in = append(in, Torrent{ID: fmt.Sprint("bad", i), Data: json.RawMessage(data)})
	}
	in = append(in, Torrent{ID: "id\xff", Data: json.RawMessage(`{}`)})
	slices.SortFunc(in, func(a, b Torrent) int { return strings.Compare(a.ID, b.ID) })
	db := openTorrentDB(t, filepath.Join(t.TempDir(), "a.db"))
	text, err := json.MarshalIndent(in, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	var back []Torrent
	if err := json.Unmarshal(text, &back); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveTorrents(back); err != nil {
		t.Fatal(err)
	}
	got, err := db.Torrents()
	if err != nil || fmt.Sprintf("%q", got) != fmt.Sprintf("%q", in) {
		t.Errorf("%v\n got %q\nwant %q", err, got, in)
	}
}
