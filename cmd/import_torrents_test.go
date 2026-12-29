package cmd

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/scraper"
)

const (
	threadTitle = "[Quillfeather] Hester Prynne - The Scarlet Thread (2024-03-02)"
	threadPlot  = "Hester Prynne walks to the market place and reads the letter that was left there for her."
)

// fullTorrent describes video.mp4 with something for every field.
func (r *torrentRig) fullTorrent(cover string) {
	r.t.Helper()
	meta := torrentMeta(threadTitle, cover, "hester.prynne", "red.hair", "letters")
	meta["description"] = "[b]Description[/b]\n" + threadPlot
	putTorrent(r.t, r.dir, "full.torrent", bdict{"metadata": meta, "info": torrentInfo("folder", torrentVideo{"video.mp4", videoBody(1)})})
}

func coverServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("\xff\xd8\xffjpegdata"))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func same(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %+v, want %+v", what, got, want)
	}
}

func wantIn(t *testing.T, out string, want ...string) {
	t.Helper()
	for _, s := range want {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}
}

func TestImportTorrentsFillsAnEmptySceneAndRevertRestoresIt(t *testing.T) {
	cover := coverServer(t)
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.fullTorrent(cover.URL + "/c.jpg")
		r.srv.know("tag", "Red Hair")
		r.srv.add(srvScene{ID: 7, files: []srvFile{r.here(1, "renamed.mp4")}, Title: "renamed"})
		before := r.srv.get(7)

		dry := r.mustRun("--cover", "--cover-allow-private")
		if r.tr.writes() != 0 {
			t.Fatalf("a dry run wrote: %v", r.tr.keys)
		}
		wantIn(t, dry, "PIECE", `"The Scarlet Thread"`, `+ performer "Hester Prynne"`, "1 would match", "Tags left out: 1", "letters")
		if strings.Contains(dry, "()") || strings.Contains(dry, `+ tag       "letters"`) {
			t.Errorf("dry run:\n%s", dry)
		}

		out := r.mustRun("--cover", "--cover-allow-private", "--apply")
		same(t, "scene", r.srv.get(7), srvScene{
			ID: 7, Title: "The Scarlet Thread", Details: threadPlot, Date: "2024-03-02", Studio: "Quillfeather",
			Performers: []string{"Hester Prynne"}, Tags: []string{"fss_import", "Red Hair"}, Cover: true,
		})
		wantIn(t, out, "1 matched")
		entries := r.changelog()
		if len(entries) != 1 || entries[0].MatchedTo != "The Scarlet Thread" {
			t.Fatalf("changelog = %+v", entries)
		}

		again := r.mustRun("--cover", "--cover-allow-private", "--apply")
		wantIn(t, again, "1 already up-to-date")
		if len(r.changelog()) != 1 {
			t.Error("the second run journaled something")
		}

		if out, stderr, err := r.command("revert", "7", "--apply"); err != nil {
			t.Fatalf("%v\n%s%s", err, out, stderr)
		}
		before.Cover = true // a revert never takes a cover away
		same(t, "reverted scene", r.srv.get(7), before)
	})
}

// A field the server has a value for never changes, whichever it is.
func TestImportTorrentsNeverChangesAFilledField(t *testing.T) {
	cover := coverServer(t)
	full := srvScene{
		Title: "Mine", Details: "My words", Date: "2001", Studio: "My Studio",
		Performers: []string{"Someone Else"}, Tags: []string{"mine"}, Cover: true,
	}
	fields := map[string]func(to, from *srvScene){
		"title":      func(to, from *srvScene) { to.Title = from.Title },
		"details":    func(to, from *srvScene) { to.Details = from.Details },
		"date":       func(to, from *srvScene) { to.Date = from.Date },
		"studio":     func(to, from *srvScene) { to.Studio = from.Studio },
		"performers": func(to, from *srvScene) { to.Performers = from.Performers },
		"tags":       func(to, from *srvScene) { to.Tags = from.Tags },
		"cover":      func(to, from *srvScene) { to.Cover = from.Cover },
	}
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.fullTorrent(cover.URL + "/c.jpg")
		r.srv.know("tag", "red hair")
		file := r.here(1, "video.mp4")
		args := []string{"--apply", "--cover", "--cover-allow-private", "--torrent-new-tags"}
		id := 0
		for name, copyField := range fields {
			id++
			s := srvScene{ID: id, files: []srvFile{file}}
			copyField(&s, &full)
			r.srv.add(s)
			before := r.srv.get(id)
			r.mustRun(args...)
			after := r.srv.get(id)
			if reflect.DeepEqual(before, after) {
				t.Errorf("%s: nothing was filled in", name)
			}
			want := after
			copyField(&want, &before)
			if name == "tags" { // the marker is added to what is there
				want.Tags = append(want.Tags, "fss_import")
			}
			same(t, "scene with its own "+name, after, want)
		}

		s := full
		s.ID, s.files = 50, []srvFile{file}
		r.srv.add(s)
		before, writes := r.srv.get(50), r.tr.writes()
		wantIn(t, r.mustRun(args...), fmt.Sprintf("%d already up-to-date", id+1))
		same(t, "full scene", r.srv.get(50), before)
		same(t, "writes", r.tr.writes(), writes)
	})
}

func TestImportTorrentsTitleThatIsTheFileName(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.torrent(1, "video.mp4", "[Quillfeather] The Scarlet Thread", "")
		file := r.here(1, "video.mp4")
		for i, title := range []string{"", "  ", "video.mp4", "video", "Video tape"} {
			r.srv.add(srvScene{ID: i + 1, files: []srvFile{file}, Title: title})
		}
		r.mustRun("--apply")
		for id := 1; id <= 4; id++ {
			same(t, "title", r.srv.get(id).Title, "The Scarlet Thread")
		}
		same(t, "own title", r.srv.get(5).Title, "Video tape")
	})
}

func TestImportTorrentsTags(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.torrent(1, "video.mp4", "[Quillfeather] The Scarlet Thread", "", "red.hair", "letters", "scaffold")
		r.srv.know("tag", "Public Square", "letters")
		file := r.here(1, "video.mp4")
		r.srv.add(srvScene{ID: 1, files: []srvFile{file}})
		r.srv.add(srvScene{ID: 2, files: []srvFile{file}, Tags: []string{"fss_import"}})
		r.srv.add(srvScene{ID: 3, files: []srvFile{file}, Tags: []string{"fss_import", "kept"}})

		out := r.mustRun("--apply")
		wantIn(t, out, "Tags left out: 2 not in", "red hair, scaffold")
		same(t, "tags", r.srv.get(1).Tags, []string{"fss_import", "Public Square"})
		same(t, "tags beside the marker", r.srv.get(2).Tags, []string{"fss_import", "Public Square"})
		same(t, "own tags", r.srv.get(3).Tags, []string{"fss_import", "kept"})
		same(t, "known tags", r.srv.known("tag"), []string{"Public Square", "fss_import", "kept"})

		r.srv.add(srvScene{ID: 4, files: []srvFile{file}})
		if dry := r.mustRun("--torrent-new-tags"); !strings.Contains(dry, `+ tag       "scaffold"`) || strings.Contains(dry, "left out") {
			t.Errorf("dry run with new tags:\n%s", dry)
		}
		r.mustRun("--apply", "--torrent-new-tags")
		got := r.srv.get(4).Tags
		slices.Sort(got)
		same(t, "tags with new ones", got, []string{"Public Square", "fss_import", "red hair", "scaffold"})
	})
}

// A scene whose only news would be the marker is left alone.
func TestImportTorrentsNeverAddsOnlyTheMarker(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.srv.know("tag", "fss_import")
		r.torrent(1, "video.mp4", "The Scarlet Thread", "", "red.hair")
		r.srv.add(srvScene{ID: 1, files: []srvFile{r.here(1, "video.mp4")}, Title: "Mine"})
		wantIn(t, r.mustRun("--apply"), "1 already up-to-date")
		same(t, "tags", r.srv.get(1).Tags, []string(nil))
		same(t, "writes", r.tr.writes(), 0)

		r.mustRun("--apply", "--organized")
		if got := r.srv.get(1); !got.Organized || !slices.Equal(got.Tags, []string{"fss_import"}) {
			t.Errorf("with --organized: %+v", got)
		}
	})
}

func TestImportTorrentsPerformers(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.srv.know("performer", "Hester Prynne", "Hester P")
		r.srv.know("performer", "Pearl Prynne")
		r.srv.know("performer", "Pearl Prynne")
		r.srv.know("performer", "Hester Bondage")
		r.torrent(1, "alias.mp4", "[Quillfeather] Hester P - First", "", "hester.p")
		r.torrent(2, "twice.mp4", "[Quillfeather] Pearl Prynne - Second", "", "pearl.prynne")
		r.torrent(3, "word.mp4", "[Quillfeather] Hester Bondage - Third", "", "hester.bondage")
		r.torrent(4, "new.mp4", "[Quillfeather] Arthur Dimmesdale - Fourth", "", "arthur.dimmesdale")
		for i, name := range []string{"alias.mp4", "twice.mp4", "word.mp4", "new.mp4"} {
			r.srv.add(srvScene{ID: i + 1, files: []srvFile{r.here(int64(i+1), name)}})
		}
		dry := r.mustRun()
		wantIn(t, dry, "ambiguous performers, not written: Pearl Prynne", `+ performer "Arthur Dimmesdale"`)
		if strings.Count(dry, "+ performer") != 1 {
			t.Errorf("only the unknown performer would be created:\n%s", dry)
		}

		r.mustRun("--apply")
		same(t, "alias", r.srv.get(1).Performers, []string{"Hester Prynne"})
		same(t, "twice", r.srv.get(2).Performers, []string(nil))
		same(t, "category word", r.srv.get(3).Performers, []string{"Hester Bondage"})
		same(t, "new", r.srv.get(4).Performers, []string{"Arthur Dimmesdale"})
		same(t, "performers", r.srv.known("performer"),
			[]string{"Arthur Dimmesdale", "Hester Bondage", "Hester Prynne", "Pearl Prynne", "Pearl Prynne"})

		// The changelog names the performer the server has, so revert finds it.
		if out, stderr, err := r.command("revert", "1", "--apply"); err != nil {
			t.Fatalf("%v\n%s%s", err, out, stderr)
		}
		same(t, "alias reverted", r.srv.get(1).Performers, []string(nil))
	})
}

func TestImportTorrentsLeavesOutPerformersStashIgnores(t *testing.T) {
	srv := newStashDB(t)
	r := newTorrentRig(t, srv)
	srv.know("performer", "Hester Prynne", "Hester P")
	srv.entities["performer"][0].ignored = true
	r.torrent(1, "main.mp4", "[Quillfeather] Hester Prynne - First", "", "hester.prynne")
	r.torrent(2, "alias.mp4", "[Quillfeather] Hester P - Second", "", "hester.p")
	srv.add(srvScene{ID: 1, files: []srvFile{r.here(1, "main.mp4")}})
	srv.add(srvScene{ID: 2, files: []srvFile{r.here(2, "alias.mp4")}})
	wantIn(t, r.mustRun("--apply"), "possible performers, not written: Hester Prynne")
	same(t, "performers", srv.known("performer"), []string{"Hester Prynne"})
	for id := 1; id <= 2; id++ {
		same(t, "scene performers", srv.get(id).Performers, []string(nil))
	}
}

func TestImportTorrentsManyPerformers(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		const n = 10_000
		for i := range n {
			r.srv.know("performer", "Person "+strings.Map(func(d rune) rune { return d - '0' + 'a' }, fmt.Sprintf("%05d", i)))
		}
		r.torrent(1, "video.mp4", "[Quillfeather] Person Ajjjj - The Scarlet Thread", "", "person.ajjjj")
		r.srv.add(srvScene{ID: 1, files: []srvFile{r.here(1, "video.mp4")}})
		wantIn(t, r.mustRun(), "performers: +[Person ajjjj]")
		if got := r.tr.count("findPerformers", "/api/performers"); got > n/100+1 {
			t.Errorf("%d requests for %d performers", got, n)
		}
	})
}

func TestImportTorrentsStudios(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.srv.know("studio", "Quill Feather!")
		r.srv.know("studio", "Marsh & Co", "Old Marsh")
		r.srv.know("studio", "Inkwell")
		r.srv.know("studio", "Ink Well")
		for i, tor := range []struct{ title, tag, want string }{
			{"[QuillFeather] First", "", "Quill Feather!"},
			{"[old marsh] Second", "", "Marsh & Co"},
			{"[INK-WELL] Third", "", ""},
			{"[Brand New] Fourth", "", "Brand New"},
			{"[BrandNew] Fifth", "", "Brand New"},
			{"Sixth", "quillfeather.com", "Quill Feather!"},
			{"Seventh", "nosuchplace.com", ""},
		} {
			id := i + 1
			name := fmt.Sprintf("video %c.mp4", 'a'+i)
			r.torrent(int64(id), name, tor.title, "", tor.tag, "red.hair")
			r.srv.add(srvScene{ID: id, files: []srvFile{r.here(int64(id), name)}})
			t.Cleanup(func() { same(t, "studio of "+tor.title, r.srv.get(id).Studio, tor.want) })
		}
		out := r.mustRun("--apply")
		wantIn(t, out, "Studios left out: 2", "only known from a site tag", "fits several studios")
		same(t, "studios", r.srv.known("studio"), []string{"Brand New", "Ink Well", "Inkwell", "Marsh & Co", "Quill Feather!"})
	})
}

func TestImportTorrentsFilesTheServerNames(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		plain := "[Quillfeather] Hester Prynne - The Scarlet Thread"
		r.torrent(1, "first name.mp4", plain, "", "hester.prynne")
		short := putFile(t, r.videos, "short.mp4", []byte("other"))
		whole := r.here(1, "whole.mp4")
		for id, f := range map[int]srvFile{
			1: whole,
			2: far("Hester Prynne - The Scarlet Thread.mp4"),
			3: far("0042.mp4"),
			4: {short, 3 * testPiece, 600},
			5: {`D:\media\first name.mp4`, 3 * testPiece, 600},
			6: {`\\nas\media\first name.mp4`, 3 * testPiece, 600},
			7: far("nothing.mp4"),
			8: {r.videos, 3 * testPiece, 600},
		} {
			if id == 7 {
				f.size++
			}
			r.srv.add(srvScene{ID: id, files: []srvFile{f}})
		}
		out := r.mustRun("--format", "json")
		var res struct {
			Data struct{ Scenes []map[string]any } `json:"result"`
		}
		if err := json.Unmarshal([]byte(out), &res); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		got := map[string]string{}
		for _, s := range res.Data.Scenes {
			id := s["stashSceneId"]
			if id == nil {
				id = s["coveVideoId"]
			}
			got[id.(string)] = fmt.Sprint(s["status"], " ", s["method"])
		}
		same(t, "outcomes", got, map[string]string{
			"1": "wouldUpdate piece", "2": "wouldUpdate size", "3": "unverified size", "4": "unverified size",
			"5": "wouldUpdate exact", "6": "wouldUpdate exact", "8": "unverified size",
		})

		text := r.mustRun()
		wantIn(t, text, "UNVERIFIED", "4 would match", "4 skipped", "Skipped: 1 without a torrent, 3 unverified")
	})
}

func TestOpenServerFileRefusals(t *testing.T) {
	dir := t.TempDir()
	good := putFile(t, dir, "good.mp4", []byte("12345"))
	open := func(path string, size int64) bool {
		f := openServerFile(targetFile{Path: path, Size: size})
		if f == nil {
			return false
		}
		r, err := f()
		if err != nil {
			return false
		}
		_ = r.Close()
		return true
	}
	if !open(good, 5) {
		t.Error("a file with the right size is not opened")
	}
	bad := map[string]string{"folder": dir, "missing": filepath.Join(dir, "none"), "relative": "good.mp4", "empty": "", "double slash": "/" + good}
	if runtime.GOOS != "windows" {
		link := filepath.Join(dir, "link")
		if err := os.Symlink("/dev/zero", link); err != nil {
			t.Fatal(err)
		}
		bad["link to a device"] = link
	}
	for name, path := range bad {
		for _, size := range []int64{0, 5} {
			if open(path, size) {
				t.Errorf("%s is opened", name)
			}
		}
	}
	if open(good, 6) {
		t.Error("a file with another size is opened")
	}

	late := openServerFile(targetFile{Path: good, Size: 5})
	putFile(t, dir, "good.mp4", []byte("123456"))
	if _, err := late(); err == nil {
		t.Error("a file that changed since is opened")
	}
}

func TestImportTorrentsSeveralFiles(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.torrent(1, "one.mp4", "[Quillfeather] The Scarlet Thread", "")
		r.torrent(2, "two.mp4", "[Quillfeather] A Letter Home", "")
		r.torrent(3, "one again.mp4", "[Quillfeather] The Scarlet Thread", "")
		one, two, again := far("one.mp4"), far("two.mp4"), far("one again.mp4")
		other := srvFile{"/server/other.mp4", 5, 1}
		r.srv.add(srvScene{ID: 1, files: []srvFile{other, one}})
		r.srv.add(srvScene{ID: 2, files: []srvFile{one, two}})
		r.srv.add(srvScene{ID: 3, files: []srvFile{one, again}})
		r.srv.add(srvScene{ID: 4, files: []srvFile{one}})
		wantIn(t, r.mustRun("--apply"), "its files match different torrents", "1 ambiguous", "3 matched")
		for id, want := range map[int]string{1: "The Scarlet Thread", 2: "", 3: "The Scarlet Thread", 4: "The Scarlet Thread"} {
			same(t, fmt.Sprintf("title %d", id), r.srv.get(id).Title, want)
		}
	})
}

func TestImportTorrentsSkipsCoveClips(t *testing.T) {
	r := newTorrentRig(t, coveDB{newFakeCove(t)})
	r.srv.know("tag", "fss_import") // a run that applies makes sure of its marker first
	r.fullTorrent("")
	r.srv.add(srvScene{ID: 1, files: []srvFile{far("video.mp4")}, clip: true})
	wantIn(t, r.mustRun("--apply"), "a clip cut from another video", "1 skipped")
	same(t, "writes", r.tr.writes(), 0)
}

func TestImportTorrentsExternalScenes(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.srv.know("tag", "fss_import")
		r.fullTorrent("")
		r.srv.add(srvScene{ID: 1, files: []srvFile{far("video.mp4")}, External: true})
		wantIn(t, r.mustRun("--apply"), "0 matched")
		same(t, "writes", r.tr.writes(), 0)
		flag := map[string]string{"stash": "--include-stashbox", "cove": "--include-remote"}[r.srv.name()]
		wantIn(t, r.mustRun("--apply", flag), "1 matched")
		same(t, "title", r.srv.get(1).Title, "The Scarlet Thread")
		same(t, "studio", r.srv.get(1).Studio, "Quillfeather")
	})
}

func TestImportTorrentsFieldsAndFilter(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.fullTorrent("")
		r.srv.add(srvScene{ID: 1, files: []srvFile{far("video.mp4")}})
		r.srv.add(srvScene{ID: 2, files: []srvFile{{"/elsewhere/video.mp4", 3 * testPiece, 600}}})
		r.mustRun("--apply", "--fields", "date", "--filter", "/server/")
		same(t, "scene", r.srv.get(1), srvScene{ID: 1, Date: "2024-03-02"})
		same(t, "filtered out", r.srv.get(2), srvScene{ID: 2})
	})
}

func TestImportTorrentsBadArguments(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.fullTorrent("")
		for want, args := range map[string][]string{
			"--dir needs a value":  {"--torrents", r.dir, "--dir", ""},
			"--db needs a value":   {"--torrents", r.dir, "--db="},
			"--json needs a value": {"--torrents", r.dir, "--json", ""},
			"--from-studio only applies to stored scenes: with --torrents, it needs --json, --dir or --db": {"--torrents", r.dir, "--from-studio", "x"},
			"--torrents needs a folder or a .torrent file":                                                 {"--torrents", ""},
			"--torrent-new-tags needs --torrents":                                                          {"--torrent-new-tags"},
			"--db-torrents needs --db":                                                                     {"--db-torrents"},
			"--cover-replace cannot be combined with --db-torrents":                                        {"--db-torrents", "--db=x.db", "--cover-replace"},
			"--cover-replace cannot be combined with --torrents, which only fills in wh":                   {"--torrents", r.dir, "--cover-replace"},
		} {
			if strings.HasPrefix(want, "--cover-replace") && r.srv.name() == "stash" {
				continue // Stash has no such flag
			}
			out, stderr, err := r.command("import", append(args, "--format", "json")...)
			if err == nil || !strings.Contains(stderr, want) || !strings.Contains(out, codeInvalidArgs) {
				t.Errorf("%v: err = %v\n%s", args, err, out)
			}
		}
		if n := len(r.tr.keys); n != 0 {
			t.Errorf("%d requests were made", n)
		}
	})
}

func TestImportTorrentsListingFailure(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.fullTorrent("")
		r.srv.add(srvScene{ID: 1, files: []srvFile{far("video.mp4")}})
		for _, what := range []string{"erformers", "tudios"} {
			r.tr.hook(func(key, _ string) bool { return strings.Contains(key, what) })
			if _, stderr, err := r.run("--apply"); err == nil || !strings.Contains(stderr, what) {
				t.Errorf("%s: err = %v\n%s", what, err, stderr)
			}
		}
		same(t, "writes", r.tr.writes(), 0)
	})
}

// A tag that could not be looked up is reported, and never created.
func TestImportTorrentsTagLookupFailure(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.fullTorrent("")
		r.srv.add(srvScene{ID: 1, files: []srvFile{far("video.mp4")}})
		r.tr.hook(func(_, body string) bool { return strings.Contains(body, "red hair") })
		_, stderr, err := r.run("--apply", "--torrent-new-tags")
		if err == nil || !strings.Contains(stderr, "red hair") {
			t.Errorf("err = %v\n%s", err, stderr)
		}
		got := r.srv.get(1)
		same(t, "title", got.Title, "The Scarlet Thread")
		same(t, "tags", got.Tags, []string{"fss_import", "letters"})
		same(t, "tags on the server", r.srv.known("tag"), []string{"fss_import", "letters"})
	})
}

// A field that gets a value between the listing and the write keeps it.
func TestImportTorrentsReadsTheSceneAgainBeforeWriting(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.fullTorrent("")
		file := far("video.mp4")
		r.srv.add(srvScene{ID: 1, files: []srvFile{file}})
		r.tr.hook(func(key, _ string) bool {
			if strings.Contains(key, "findScene") && !strings.Contains(key, "findScenes") || key == "GET /api/videos/1" {
				r.tr.hook(nil)
				r.srv.add(srvScene{ID: 1, files: []srvFile{file}, Title: "Typed just now"})
			}
			return false
		})
		r.mustRun("--apply")
		got := r.srv.get(1)
		same(t, "title", got.Title, "Typed just now")
		same(t, "date", got.Date, "2024-03-02")
	})
}

func TestImportTorrentsCancelled(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.fullTorrent("")
		r.srv.add(srvScene{ID: 1, files: []srvFile{r.here(1, "renamed.mp4")}})
		c := &config.Config{OutDir: r.data}
		run := func(ctx context.Context, apply bool) error {
			in := stashImportOpts{apply: apply, tag: "fss_import", torrents: importTorrentOpts{paths: []string{r.dir}}}
			var err error
			captureStderr(t, func() {
				if r.srv.name() == "cove" {
					_, err = coveImportCore(ctx, c, coveImportOpts{imp: in, cove: coveOpts{url: r.srv.http().URL}})
				} else {
					in.stash.url = r.srv.http().URL
					_, err = stashImportCore(ctx, c, in)
				}
			})
			return err
		}
		for n := 0; ; n++ {
			err := run(&endingCtx{t.Context(), n}, false)
			if err == nil {
				if n < 5 {
					t.Errorf("only %d checks", n)
				}
				break
			}
			if n > 0 && exitCodeOf(err) != ExitInterrupted {
				// The ping reports a cancelled run as it always did.
				if !strings.Contains(err.Error(), "connecting") {
					t.Fatalf("after %d checks: %v", n, err)
				}
			}
		}
		same(t, "writes", r.tr.writes(), 0)

		for stop := 2; ; stop++ {
			ctx, cancel := context.WithCancel(t.Context())
			var seen, wrote atomic.Int32
			r.tr.hook(func(string, string) bool {
				if int(seen.Add(1)) == stop {
					wrote.Store(int32(r.tr.writes()))
					cancel()
				}
				return false
			})
			err := run(ctx, true)
			cancel()
			r.tr.hook(nil)
			if wrote.Load() > 0 || err == nil {
				break // from the first write on, the shared path is in charge
			}
			if exitCodeOf(err) != ExitInterrupted && !strings.Contains(err.Error(), "connecting") {
				t.Fatalf("cancelled at request %d: %v", stop, err)
			}
			same(t, "writes", r.tr.writes(), 0)
		}
	})
}

func TestImportTorrentsCovers(t *testing.T) {
	cover := coverServer(t)
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.torrent(1, "good.mp4", "[Quillfeather] Good", cover.URL+"/c.jpg")
		r.torrent(2, "old.mp4", "[Quillfeather] Old", cover.URL+"/c.jpg?expires=1000000000")
		r.srv.add(srvScene{ID: 1, files: []srvFile{far("good.mp4")}, Cover: true})
		r.srv.add(srvScene{ID: 2, files: []srvFile{far("old.mp4")}})
		wantIn(t, r.mustRun("--cover"), "cover kept", "Covers kept: 1\n")
		out, stderr, err := r.run("--cover", "--cover-allow-private", "--apply")
		if err == nil || !strings.Contains(out+stderr, "expired") || strings.Contains(out+stderr, "re-scrape") {
			t.Errorf("err = %v\n%s%s", err, out, stderr)
		}
		same(t, "cover", r.srv.get(2).Cover, false)
	})
}

func TestGoldenImportTorrents(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		videos, torrents := torrentsFixture(t, "https://img.test/cover.jpg")
		r = newTorrentRig(t, r.srv) // the fixture took the config away
		r.dir = torrents
		r.srv.know("tag", "Red Hair")
		r.srv.know("performer", "Arthur Dimmesdale")
		r.srv.know("performer", "Pearl Prynne")
		r.srv.know("performer", "Pearl Prynne")
		names := []string{"exact.mp4", "renamed.mp4", "[Quill And Feather] Hester Prynne - A Letter Home (2023-01-09).mp4", "0042.mp4", "double.mp4", "unknown.mp4", "7.mp4", "described.mp4", "bare.mp4"}
		for i, name := range names {
			s := srvScene{ID: i + 1, files: []srvFile{{filepath.Join(videos, name), 3 * testPiece, 600}}}
			if name == "described.mp4" {
				s.Title, s.Studio = "Mine", "Quillfeather"
			}
			r.srv.add(s)
		}
		putFile(t, torrents, "zz.torrent", []byte("d8:announce"))
		for _, mode := range []string{"dry", "apply"} {
			for _, format := range []string{"text", "json"} {
				args := []string{"--format", format}
				if mode == "apply" {
					if format == "json" {
						continue // everything is written by then
					}
					args = append(args, "--apply")
				}
				out, _, err := r.run(args...)
				if err != nil {
					t.Fatal(err)
				}
				checkGolden(t, fmt.Sprintf("%s_import_torrents-%s.%s.golden", r.srv.name(), mode, format), normalizeOut(out, r.data, videos, torrents))
			}
		}
	})
}

// Without --torrents, the JSON has none of the new fields and the performers
// are not listed.
func TestImportWithoutTorrentsIsUnchanged(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		if err := os.Remove(filepath.Join(r.data, "broken.json")); err != nil {
			t.Fatal(err)
		}
		r.srv.add(srvScene{ID: 1, files: []srvFile{far("video.mp4")}})
		putFile(t, r.data, "s.json", []byte(`{"studioUrl":"https://example.test","scenes":[{"id":"1","siteId":"x","studioUrl":"https://example.test","title":"Video","url":"https://example.test/1","scrapedAt":"2025-01-02T03:04:05Z"}]}`))
		out, stderr, err := r.command("import", "--format", "json")
		if err != nil {
			t.Fatalf("%v\n%s", err, stderr)
		}
		for _, field := range []string{"method", "reason", "possiblePerformers", "ambiguousPerformers", "torrentProblems", "droppedTags", "droppedStudios", "storedMatch", "storedNote", "fromStored", "fromTorrent"} {
			if strings.Contains(out, `"`+field+`"`) {
				t.Errorf("%s in\n%s", field, out)
			}
		}
		if n := r.tr.count("erformers", "tudios"); n != 0 {
			t.Errorf("%d listings", n)
		}
	})
}

func TestImportTorrentsLeakNothing(t *testing.T) {
	cover := coverServer(t)
	info := torrentInfo("folder", torrentVideo{"video.mp4", videoBody(1)})
	info["source"], info["private"] = "MARKERSOURCE", 1
	tor := bdict{
		"announce":      "https://tracker.test/MARKERANNOUNCE/announce",
		"announce-list": []string{"https://tracker.test/MARKERLIST/announce"},
		"comment":       "https://tracker.test/details?id=MARKERCOMMENT",
		"info":          info,
		"metadata": bdict{
			"title":       "[Quillfeather] Hester Prynne - The Scarlet Thread \x1b[31m",
			"description": "[b]Description[/b]\n" + threadPlot + " [url=https://tracker.test/MARKERLINK]more[/url] https://tracker.test/MARKERTEXT",
			"cover url":   cover.URL + "/cover.jpg",
			"taglist":     []string{"hester.prynne", "red.hair"},
		},
	}
	check := leakCheck(info)
	v1 := sha1.Sum([]byte(bencode(info)))
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		tor["metadata"].(bdict)["cover url"] = cover.URL + "/cover.jpg?t=MARKERTOKEN#MARKERFRAGMENT"
		cut := bencode(tor)
		putTorrent(t, r.dir, hex.EncodeToString(v1[:])+".torrent", tor)
		bad := filepath.Join(r.dir, hex.EncodeToString(v1[:]))
		if err := os.Mkdir(bad, 0o755); err != nil {
			t.Fatal(err)
		}
		putFile(t, bad, hex.EncodeToString(v1[:])+".torrent", []byte(cut[:len(cut)/2]))
		defer scraper.SetVerbose(0)
		file := r.here(1, "renamed.mp4")
		for i, args := range [][]string{
			{}, {"--format", "json"},
			{"--apply", "--cover", "--cover-allow-private", "--torrent-new-tags"},
			{"--apply", "--cover", "--cover-allow-private", "--torrent-new-tags", "--format", "json"},
			{"--apply", "--cover"},
			{"--apply", "--cover", "--cover-allow-private"},
			{"--apply", "--cover", "--cover-allow-private", "--format", "json"},
			{"--cover", "--format", "json"},
		} {
			if i == 5 { // the infohash as the file name of the cover
				tor["metadata"].(bdict)["cover url"] = cover.URL + "/" + strings.ToUpper(hex.EncodeToString(v1[:])) + ".jpg"
				putTorrent(t, r.dir, hex.EncodeToString(v1[:])+".torrent", tor)
			}
			r.srv.add(srvScene{ID: i + 1, files: []srvFile{file}})
			out, stderr, _ := r.run(append(args, "-ddd")...)
			check(t, "stdout", out)
			check(t, "stderr", stderr)
			if slices.Contains(args, "--apply") {
				wantIn(t, r.srv.get(i+1).Title, "The Scarlet Thread")
			}
		}
		check(t, "a request", strings.ReplaceAll(r.tr.raw.String(), "scene_marker", ""))
		log := readText(t, filepath.Dir(r.changelogPath()), filepath.Base(r.changelogPath()))
		check(t, "the changelog", log)
		wantIn(t, log, "The Scarlet Thread")
		if strings.Contains(log, r.dir) {
			t.Error("the changelog holds the path of the torrents")
		}
	})
}

// leakCheck returns a check for what must never leave a torrent: the markers
// of its tracker, and its infohash in any spelling.
func leakCheck(info bdict) func(t *testing.T, where, s string) {
	v1, v2 := sha1.Sum([]byte(bencode(info))), sha256.Sum256([]byte(bencode(info)))
	secrets := []string{"marker", "tracker.test"}
	for _, sum := range [][]byte{v1[:], v2[:], v2[:20]} {
		secrets = append(secrets, hex.EncodeToString(sum),
			strings.ToLower(strings.TrimRight(base32.StdEncoding.EncodeToString(sum), "=")))
	}
	return func(t *testing.T, where, s string) {
		t.Helper()
		for _, secret := range secrets {
			if strings.Contains(strings.ToLower(s), secret) {
				t.Errorf("%s holds %q:\n%s", where, secret, s)
			}
		}
		if strings.Contains(s, "\x1b") {
			t.Errorf("%s holds an escape character", where)
		}
	}
}
