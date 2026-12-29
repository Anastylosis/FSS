package cmd

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/internal/store"
)

func linesWith(s string, words ...string) string {
	var out []string
	for line := range strings.SplitSeq(s, "\n") {
		if slices.ContainsFunc(words, func(w string) bool { return strings.Contains(line, w) }) {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

// Two torrents with the same names and sizes, but other contents.
func twinTorrents(t *testing.T) (right, wrong string) {
	t.Helper()
	right, wrong = t.TempDir(), t.TempDir()
	putTorrent(t, right, "a.torrent", bdict{"creation date": 1700000000, "metadata": torrentMeta("[Quillfeather] The Right Thing", ""),
		"info": torrentInfo("f", torrentVideo{"scene 01.mp4", videoBody(1)})})
	putTorrent(t, wrong, "b.torrent", bdict{"creation date": 1750000000, "metadata": torrentMeta("[Inkwell] The Wrong Thing", ""),
		"info": torrentInfo("f", torrentVideo{"scene 01.mp4", videoBody(2)})})
	return right, wrong
}

func TestTorrentsWithTheSameNames(t *testing.T) {
	isolateXDG(t)
	right, wrong := twinTorrents(t)
	named, renamed := t.TempDir(), t.TempDir()
	putFile(t, named, "scene 01.mp4", videoBody(1))
	putFile(t, renamed, "renamed.mp4", videoBody(1))
	db := newDB(t)
	keep(t, db, wrong)
	for how, args := range map[string][]string{
		"files":        {"--torrents", right, "--torrents", wrong},
		"wrong stored": {"--torrents", right, "--db=" + db},
	} {
		out := mustFSS(t, append([]string{"identify", named}, args...)...)
		if !strings.Contains(out, "AMBIGUOUS") || strings.Contains(out, "Thing") {
			t.Errorf("%s, original name:\n%s", how, out)
		}
		out = mustFSS(t, append([]string{"identify", renamed}, args...)...)
		if !strings.Contains(linesWith(out, "PIECE"), "The Right Thing") || strings.Contains(out, "Wrong") {
			t.Errorf("%s, renamed:\n%s", how, out)
		}
	}
	keep(t, db, right)
	if n := len(torrentRows(t, db)); n != 2 {
		t.Errorf("%d rows", n)
	}
	if out := mustFSS(t, "identify", named, "--db="+db); !strings.Contains(out, "AMBIGUOUS") || strings.Contains(out, "Thing") {
		t.Errorf("both stored:\n%s", out)
	}
}

func TestServerImportOfTorrentsWithTheSameNames(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		right, wrong := twinTorrents(t)
		db := newDB(t)
		keep(t, db, wrong)
		id := 0
		for how, args := range map[string][]string{
			"files":        {"--torrents", right, "--torrents", wrong},
			"wrong stored": {"--torrents", right, "--db=" + db, "--db-torrents"},
		} {
			for name, want := range map[string]string{"scene 01.mp4": "", "renamed.mp4": "The Right Thing"} {
				id++
				r.srv.add(srvScene{ID: id, files: []srvFile{r.here(1, name)}})
				out, stderr, err := r.command("import", append([]string{"--apply"}, args...)...)
				if err != nil {
					t.Fatalf("%v\n%s%s", err, out, stderr)
				}
				if got := r.srv.get(id); got.Title != want {
					t.Errorf("%s, %s: got %q, want %q\n%s", how, name, got.Title, want, out)
				}
			}
		}
	})
}

func TestPoorerCopiesTakeNothingAway(t *testing.T) {
	isolateXDG(t)
	info := torrentInfo("a", torrentVideo{"video.mp4", videoBody(1)})
	dir := func(m bdict) string {
		d, tor := t.TempDir(), bdict{"info": info}
		if m != nil {
			tor["metadata"] = m
		}
		putTorrent(t, d, "a.torrent", tor)
		return d
	}
	full := func() bdict {
		m := torrentMeta("[Quillfeather] Hester Prynne - One Side of It", "https://img.test/a.jpg", "hester.prynne")
		m["description"] = "Description\n" + threadPlot
		return m
	}
	noText := full()
	noText["description"] = ""
	rich := dir(full())
	videos := t.TempDir()
	putFile(t, videos, "video.mp4", videoBody(1))
	for name, poor := range map[string]string{
		"bare": dir(nil), "no description": dir(noText), "tags": dir(bdict{"taglist": []string{"blonde"}}),
		"title": dir(torrentMeta("[Quillfeather] Hester Prynne - The Corrected Side of It", "", "hester.prynne")),
	} {
		var rows []string
		for _, order := range [][]string{{rich, poor}, {poor, rich}, {rich, poor, rich}} {
			db := newDB(t)
			for _, d := range order {
				keep(t, db, d)
			}
			rows = append(rows, dump(t, db))
			mustFSS(t, "identify", videos, "--db="+db, "--apply", "--force")
			wantIn(t, readText(t, videos, "video.nfo"), "One Side of It", threadPlot, "https://img.test/a.jpg", "Hester Prynne")
		}
		if rows[0] != rows[1] || rows[0] != rows[2] {
			t.Errorf("%s: the order matters:\n%s", name, strings.Join(rows, "\n"))
		}
	}
}

func TestDamagedTorrentRows(t *testing.T) {
	for i, bad := range []string{`{"files":[`, `{"files":"x"}`, "", "null", `{ "files": [{"name":"q.mp4","size":-5}]}`, "\xff\xfe"} {
		for _, all := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d, all=%v", i, all), func(t *testing.T) {
				forgetEnv(t)
				videos, torrents := torrentsFixture(t, "")
				db := putDB(t, shopScene("1", "Market Day"))
				keep(t, db, torrents)
				good := mustFSS(t, "identify", videos, "--db="+db)
				sqlExec(t, db, `INSERT INTO torrents VALUES ('damaged', ?)`, bad)
				rows := func() string { return fmt.Sprintf("%q", torrentRows(t, db)) }
				before := rows()

				out, stderr, err := fssRun(t, "identify", videos, "--db="+db)
				if err != nil || strings.Count(stderr+out, "cannot be read") != 1 {
					t.Errorf("identify: %v\n%s", err, stderr)
				}
				wantIn(t, stderr+out, `"damaged"`, "fss forget https://torrents.invalid --apply")
				if got := linesWith(out, "EXACT", "SIZE"); got != linesWith(good, "EXACT", "SIZE") {
					t.Errorf("the other rows are not used:\n%s", out)
				}
				if out := keep(t, db, torrents); strings.Count(out, "cannot be read") != 1 {
					t.Errorf("import:\n%s", out)
				}
				more := t.TempDir()
				putTorrent(t, more, "a.torrent", bdict{"info": torrentInfo("more", torrentVideo{"more.mp4", videoBody(9)})})
				if keep(t, db, more); !strings.Contains(rows(), fmt.Sprintf("%q", bad)) {
					t.Error("an import dropped the damaged row")
				}
				sqlExec(t, db, `DELETE FROM torrents WHERE data LIKE '%more.mp4%'`)
				if rows() != before {
					t.Errorf("rows %s\nwant %s", rows(), before)
				}

				o := dbOpts(db, store.TorrentKey.String())
				o.apply, o.yes = true, true
				if all {
					o = forgetOpts{db: &db, all: true, apply: true, yes: true}
				}
				if res, err := forgetCore(context.Background(), nil, o); err != nil {
					t.Fatalf("forget: %v: %+v", err, res)
				}
				if len(torrentRows(t, db)) != 0 {
					t.Fatal("rows are left")
				}
				if res, err := forgetCore(context.Background(), nil, forgetOpts{db: &db, restore: true, apply: true}); err != nil {
					t.Fatalf("restore: %v: %+v", err, res)
				}
				if rows() != before {
					t.Errorf("restored %s\nwant %s", rows(), before)
				}
			})
		}
	}
}

// Importing the torrent again repairs its row.
func TestImportRepairsDamagedRow(t *testing.T) {
	isolateXDG(t)
	right, _ := twinTorrents(t)
	db := newDB(t)
	keep(t, db, right)
	before := dump(t, db)
	sqlExec(t, db, `UPDATE torrents SET data = 'x'`)
	out := keep(t, db, right)
	if strings.Contains(out, "cannot be read") || !strings.Contains(out, "0 new, 1 changed") || dump(t, db) != before {
		t.Errorf("got %s\n%s", dump(t, db), out)
	}
}

// A studio row for the reserved key, as an older fss leaves it, is in nobody's way.
func TestStudioRowForTorrents(t *testing.T) {
	for _, all := range []bool{false, true} {
		forgetEnv(t)
		_, torrents := torrentsFixture(t, "")
		db := putDB(t, shopScene("1", "Market Day"))
		keep(t, db, torrents)
		before := dump(t, db)
		sqlExec(t, db, `INSERT INTO studios (url, site_id, name, added_at) VALUES (?, 'torrent', 'x', '2026-12-01T00:00:00Z')`, store.TorrentKey.String())
		o := dbOpts(db, store.TorrentKey.String())
		o.apply, o.yes = true, true
		if all {
			o = forgetOpts{db: &db, all: true, apply: true, yes: true}
		}
		if _, err := forgetCore(context.Background(), nil, o); err != nil || len(torrentRows(t, db)) != 0 {
			t.Fatalf("forget: %v", err)
		}
		if _, err := forgetCore(context.Background(), nil, forgetOpts{db: &db, restore: true, apply: true}); err != nil || dump(t, db) != before {
			t.Errorf("restore: %v", err)
		}
	}
}

// Videos that share an .nfo name are treated as for the source that is named.
func TestStoredTorrentsWithTheSameNFO(t *testing.T) {
	isolateXDG(t)
	videos, torrents := t.TempDir(), t.TempDir()
	putFile(t, videos, "holiday.mkv", videoBody(3))
	putFile(t, videos, "holiday.mp4", videoBody(4))
	putTorrent(t, torrents, "z.torrent", bdict{"metadata": torrentMeta("[Quillfeather] Something Else Entirely", ""), "info": torrentInfo("z", torrentVideo{"holiday.mp4", videoBody(4)})})
	db := putDB(t, shopScene("1", "Market Day"))
	keep(t, db, torrents)
	wantIn(t, linesWith(mustFSS(t, "identify", videos, "--torrents", torrents), "holiday.mp4"), "EXACT", "Something Else Entirely")
	// As with scraped scenes, the first video of a name takes the .nfo.
	wantIn(t, linesWith(mustFSS(t, "identify", videos, "--db="+db), "holiday.mp4"), "SKIP", "same NFO name as holiday.mkv")
}

// What a real torrent file can put into a cover link.
func TestCoverLinksFromTorrentFiles(t *testing.T) {
	isolateXDG(t)
	info := torrentInfo("a", torrentVideo{"video.mp4", videoBody(1)})
	sum := sha1.Sum([]byte(bencode(info)))
	own, other := hex.EncodeToString(sum[:]), strings.Repeat("0123456789abcdef", 3)[:40]
	videos := t.TempDir()
	putFile(t, videos, "video.mp4", videoBody(1))
	for cover, want := range map[string]string{
		"https://img.test/" + other[:32] + ".jpg":                   "https://img.test/" + other[:32] + ".jpg",
		"https://img.test/" + other + ".jpg":                        "https://img.test/" + other + ".jpg",
		"https://img.test/" + other + "/x.jpg?t=MARKER1&u=MARKER2":  "https://img.test/" + other + "/x.jpg",
		"https://img.test/a.jpg?id=MARKER1&k=MARKER2#MARKER3":       "https://img.test/a.jpg",
		"https://img.test/a.jpg?w=300":                              "https://img.test/a.jpg?w=300",
		"https://img.test/" + own + "/x.jpg":                        "",
		"https://img.test/a.jpg?h=" + own:                           "",
		"https://img.test/a.jpg#" + own:                             "",
		"https://pages.test/torrents.php?id=MARKER1&k=MARKER2":      "",
		"https://img.tracker.test/a.jpg":                            "",
		"https://tracker.test/torrents.php?id=MARKER1&auth=MARKER2": "",
	} {
		dir := t.TempDir()
		putTorrent(t, dir, "a.torrent", bdict{"announce": "https://tracker.test/MARKERKEY/announce", "info": info, "metadata": torrentMeta("[Quillfeather] The Right Thing", cover)})
		db := newDB(t)
		keep(t, db, dir)
		for how, args := range map[string][]string{"file": {"--torrents", dir}, "stored": {"--db=" + db}} {
			mustFSS(t, append([]string{"identify", videos, "--apply", "--force"}, args...)...)
			nfo := strings.ReplaceAll(readText(t, videos, "video.nfo"), "&amp;", "&")
			if strings.Contains(nfo, "MARKER") || strings.Contains(nfo, own) || strings.Contains(nfo, "<thumb") != (want != "") || !strings.Contains(nfo, want) {
				t.Errorf("%s, %s: want %q in\n%s", how, cover, want, nfo)
			}
		}
		if rows := dump(t, db); strings.Contains(rows, "MARKER") || strings.Contains(rows, own) {
			t.Errorf("%s: stored %s", cover, rows)
		}
	}
}
