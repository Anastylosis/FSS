package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/internal/config"
)

// one imports a single torrent of a.mp4 and returns the scene.
func (r *torrentRig) one(title string, tags []string, args ...string) srvScene {
	r.t.Helper()
	r.torrent(1, "a.mp4", title, "", tags...)
	r.srv.add(srvScene{ID: 1, files: []srvFile{far("a.mp4")}})
	r.mustRun(append([]string{"--apply"}, args...)...)
	return r.srv.get(1)
}

func TestImportTorrentsInterruptedUpdateIsJournaled(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.fullTorrent("")
		for id := 1; id <= 2; id++ {
			r.srv.add(srvScene{ID: id, files: []srvFile{far("video.mp4")}})
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		r.tr.hook(func(key, _ string) bool {
			if key == "mutation sceneUpdate" || strings.HasPrefix(key, "PUT /api/videos/") {
				cancel()
			}
			return false
		})
		c := &config.Config{OutDir: r.data}
		in := stashImportOpts{apply: true, tag: "fss_import", torrents: importTorrentOpts{paths: []string{r.dir}}}
		var err error
		captureStderr(t, func() {
			if r.srv.name() == "cove" {
				_, err = coveImportCore(ctx, c, coveImportOpts{imp: in, cove: coveOpts{url: r.srv.http().URL}})
			} else {
				in.stash.url = r.srv.http().URL
				_, err = stashImportCore(ctx, c, in)
			}
		})
		r.tr.hook(nil)
		if exitCodeOf(err) != ExitInterrupted {
			t.Errorf("err = %v", err)
		}
		done := 1
		if r.srv.get(1).Title == "" {
			done = 2 // the servers list in different orders
		}
		log := r.changelog()
		if len(log) != 1 || log[0].sceneKey() != fmt.Sprint(done) || log[0].Changes["title"].To != "The Scarlet Thread" || len(log[0].Changes["tags"].Added) != 0 {
			t.Fatalf("changelog = %+v", log)
		}
		if _, stderr, err := r.command("revert", fmt.Sprint(done), "--apply"); err != nil {
			t.Fatal(err, stderr)
		}
		same(t, "reverted", r.srv.get(done), srvScene{ID: done})
	})
}

func TestRollbackRunsAfterCancel(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		var target pushTarget = newCoveTargetFor(&config.Config{}, coveOpts{url: r.srv.http().URL})
		if r.srv.name() == "stash" {
			target = newStashTargetFor(&config.Config{}, stashOpts{url: r.srv.http().URL})
		}
		ctx, cancel := context.WithCancel(t.Context())
		l := newTargetLookup(ctx, target)
		if _, err := l.ensureTag("red hair"); err != nil {
			t.Fatal(err)
		}
		cancel()
		if stderr := captureStderr(t, func() { l.rollbackCreated(0) }); stderr != "" {
			t.Error(stderr)
		}
		same(t, "tags", r.srv.known("tag"), []string(nil))
	})
}

func TestImportTorrentsPerformerSpellings(t *testing.T) {
	for _, tc := range []struct {
		name          string
		server        []string // "Name" or "Name/Alias"
		title, tag    string
		write         []string
		unsure        string
		disambiguated string
	}{
		{name: "words joined on the server", server: []string{"MaryJane Doe"}, title: "Mary Jane Doe", tag: "mary.jane.doe", write: []string{"MaryJane Doe"}},
		{name: "words joined in the torrent", server: []string{"Mary Jane Doe"}, title: "MaryJane Doe", tag: "maryjane.doe", write: []string{"Mary Jane Doe"}},
		{name: "Mc", server: []string{"Jane McDoe"}, title: "Jane Mc Doe", tag: "jane.mc.doe", write: []string{"Jane McDoe"}},
		{name: "joined alias", server: []string{"Ada Vale/MaryJane Doe"}, title: "Mary Jane Doe", tag: "mary.jane.doe", write: []string{"Ada Vale"}},
		{name: "two joined otherwise", server: []string{"MaryJane Doe", "Mary JaneDoe"}, title: "Mary Jane Doe", tag: "mary.jane.doe", unsure: "ambiguous"},
		{name: "exact spaced", server: []string{"Jane Doe", "JaneDoe"}, title: "Jane Doe", tag: "jane.doe", write: []string{"Jane Doe"}},
		{name: "exact joined", server: []string{"Jane Doe", "JaneDoe"}, title: "JaneDoe", tag: "janedoe", write: []string{"JaneDoe"}},
		{name: "disambiguated", server: []string{"Hester Prynne"}, title: "Hester Prynne", tag: "hester.prynne", unsure: "possible", disambiguated: "the other one"},
		{name: "alias of a disambiguated one", server: []string{"Ada Vale/Hester Prynne"}, title: "Hester Prynne", tag: "hester.prynne", unsure: "possible", disambiguated: "the other one"},
		{name: "blank disambiguation", server: []string{"Hester Prynne"}, title: "Hester Prynne", tag: "hester.prynne", write: []string{"Hester Prynne"}, disambiguated: " "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			onBothServers(t, func(t *testing.T, r *torrentRig) {
				var names []string
				for _, s := range tc.server {
					name, alias, _ := strings.Cut(s, "/")
					var aliases []string
					if alias != "" {
						aliases = []string{alias}
					}
					id := r.srv.know("performer", name, aliases...)
					names = append(names, name)
					if tc.disambiguated != "" {
						r.srv.disambiguate(id, tc.disambiguated)
					}
				}
				slices.Sort(names)
				r.torrent(1, "a.mp4", "[Quillfeather] "+tc.title+" - Some Long Title", "", tc.tag)
				r.srv.add(srvScene{ID: 1, files: []srvFile{far("a.mp4")}})
				out := r.mustRun("--apply", "--torrent-new-tags")
				same(t, "performers", r.srv.get(1).Performers, tc.write)
				same(t, "on the server", r.srv.known("performer"), names)
				same(t, "tags", r.srv.known("tag"), []string{"fss_import"})
				if tc.unsure != "" {
					wantIn(t, out, tc.unsure+" performers, not written: ")
				}
			})
		})
	}
}

func TestSettleNeverWritesAnAmbiguousName(t *testing.T) {
	k := newKnownPerformers([]targetPerformer{{ID: "1", Name: "Hester Prynne"}})
	got := k.settle([]string{"Hester Prynne"}, nil, []string{"hester prynne"})
	if len(got.write) != 0 || len(got.ambiguous) != 1 {
		t.Errorf("%+v", got)
	}
}

func TestSettleIgnoredSpelling(t *testing.T) {
	k := newKnownPerformers([]targetPerformer{
		{ID: "1", Name: "MaryJane Doe", Ignored: true}, {ID: "2", Name: "Ada Vale", Aliases: []string{"JaneMc Roe"}, Ignored: true},
	})
	got := k.settle([]string{"Mary Jane Doe", "Jane Mc Roe"}, nil, nil)
	if len(got.write) != 0 || len(got.possible) != 2 {
		t.Errorf("%+v", got)
	}
}

// Of two different people, a name spelled exactly as one is never written as
// the other.
func TestSettleKeepsPeopleApart(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	pieces := []string{"an", "lee", "mc", "o", "d", "é", "ß", "İ", "ı", "я", "花", " ", " ", " ", "-", "'", "’", ".", "(", "&", "_", "1", "–"}
	word := func() string {
		var b strings.Builder
		for range 2 + rng.Intn(6) {
			s := pieces[rng.Intn(len(pieces))]
			if rng.Intn(3) == 0 {
				s = strings.ToUpper(s)
			}
			b.WriteString(s)
		}
		return strings.TrimSpace(b.String())
	}
	bad := 0
	for range 20000 {
		a, b := word(), word()
		k := newKnownPerformers([]targetPerformer{{ID: "1", Name: a}, {ID: "2", Name: b}})
		if a == "" || b == "" || slices.Equal(performerKeys(a), performerKeys(b)) {
			continue
		}
		h := k.matcher.Find("", nil, []string{b})
		s := k.settle(h.Certain, h.Possible, h.Ambiguous)
		if slices.ContainsFunc(s.write, func(p targetPerformer) bool { return p.ID == "1" }) {
			if bad++; bad < 10 {
				t.Errorf("the server has %q and %q; the second is written as the first", a, b)
			}
		}
	}
}

func TestPerformerNamesAreNeverCreatedAsTags(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.srv.know("performer", "Catherine Vale", "Kit")
		r.srv.know("performer", "Kit Rowan")
		r.srv.know("performer", "Ada Vale", "Vee", "Miss V")
		r.srv.know("performer", "Una Roe", "Vee", "Miss U")
		r.torrent(1, "a.mp4", "[Quillfeather] The Scarlet Thread", "", "kit", "vee", "miss.v", "red.hair")
		r.srv.add(srvScene{ID: 1, files: []srvFile{r.here(1, "a.mp4")}})
		if _, stderr, err := r.identify("--performers-from", r.srv.name(), "--apply"); err != nil {
			t.Fatal(err, stderr)
		}
		same(t, "identify", nfoValues(readText(t, r.videos, "a.nfo"), "tag"), []string{"red hair"})
		r.mustRun("--apply", "--torrent-new-tags")
		same(t, "tags", r.srv.known("tag"), []string{"fss_import", "red hair"})
	})
}

func TestImportTorrentsOrdinaryWordsAsNames(t *testing.T) {
	for _, alias := range []string{"Nurse", "Blonde", "Angel", "Latina", "Red Hair", "Scarlet Thread"} {
		t.Run(alias, func(t *testing.T) {
			r := newTorrentRig(t, newStashDB(t))
			r.srv.know("performer", "Una Roe", alias)
			got := r.one("[Quillfeather] Hester Prynne - The Scarlet Thread", []string{"hester.prynne", "nurse", "blonde", "angel", "latina", "red.hair"})
			same(t, "performers", got.Performers, []string{"Hester Prynne"})
			same(t, "title", got.Title, "The Scarlet Thread")
		})
	}
}

func TestRevertClearsWhatWasBlank(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.fullTorrent("")
		r.srv.add(srvScene{ID: 1, files: []srvFile{far("video.mp4")}, Title: " ", Details: " ", Date: " "})
		r.mustRun("--apply")
		out, stderr, err := r.command("revert", "1", "--apply")
		if err != nil {
			t.Fatal(err, stderr)
		}
		wantIn(t, out, "title: \"The Scarlet Thread\" → (empty)")
		same(t, "scene", r.srv.get(1), srvScene{ID: 1})
		if r.changelog()[0].RevertedAt == nil {
			t.Error("the entry is not marked as reverted")
		}
	})
}

func TestCoverAloneDoesNotHideTheImport(t *testing.T) {
	cover := coverServer(t)
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.fullTorrent(cover.URL + "/c.jpg?t=TOKEN")
		r.srv.add(srvScene{ID: 1, files: []srvFile{far("video.mp4")}})
		r.mustRun("--apply")
		r.mustRun("--apply", "--cover", "--cover-allow-private")
		if n := len(r.changelog()); n != 1 || !r.srv.get(1).Cover {
			t.Fatalf("%d entries, scene %+v", n, r.srv.get(1))
		}
		if _, stderr, err := r.command("revert", "1", "--apply"); err != nil {
			t.Fatal(err, stderr)
		}
		same(t, "scene", r.srv.get(1), srvScene{ID: 1, Cover: true})
	})
}

func TestRevertOrderLooksPastCovers(t *testing.T) {
	entry := func(file string, created bool, fields ...string) changelogEntry {
		e := changelogEntry{Filename: file, Changes: map[string]changelogFieldDiff{}}
		for _, f := range fields {
			e.Changes[f] = changelogFieldDiff{To: "x"}
		}
		if created {
			e.Created = []changelogCreated{{Kind: "tag", ID: "1", Name: "a"}}
		}
		return e
	}
	for _, tc := range []struct {
		in   []changelogEntry
		want string
	}{
		{[]changelogEntry{entry("a", false, "title"), entry("b", false, "title", "cover")}, "b"},
		{[]changelogEntry{entry("a", false, "title"), entry("b", false, "cover")}, "a"},
		{[]changelogEntry{entry("a", false, "title"), entry("b", false, "cover"), entry("c", true)}, "ca"},
		{[]changelogEntry{entry("a", false, "cover")}, "a"},
	} {
		got := ""
		for _, e := range revertOrder(tc.in, false) {
			got += e.Filename
		}
		if got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}

// A tag that was created but could not be added stays known to the changelog.
func TestCreatedEntitiesSurviveACoverOnlyImport(t *testing.T) {
	cover := coverServer(t)
	r := newTorrentRig(t, coveDB{newFakeCove(t)})
	r.fullTorrent(cover.URL + "/c.jpg")
	r.srv.add(srvScene{ID: 1, files: []srvFile{far("video.mp4")}, Title: "Kept"})
	r.mustRun("--apply", "--fields", "date")
	r.tr.hook(func(key, _ string) bool { return strings.Contains(key, "bulk") })
	_, _, err := r.run("--apply", "--fields", "tags,cover", "--cover", "--cover-allow-private", "--torrent-new-tags")
	if err == nil {
		t.Fatal("adding the tags did not fail")
	}
	r.tr.hook(nil)
	log := r.changelog()
	if len(log) != 2 || len(log[1].Changes) != 0 || len(log[1].Created) == 0 {
		t.Fatalf("changelog = %+v", log)
	}
	out, stderr, err := r.command("revert", "1", "--apply", "--delete-created")
	if err != nil {
		t.Fatal(err, stderr)
	}
	wantIn(t, out, "deleted tag \"red hair\"")
	same(t, "tags", r.srv.known("tag"), []string(nil))
	same(t, "date", r.srv.get(1).Date, "")
}

func TestImportTorrentsListsSpellingsOnce(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.srv.know("tag", "fss_import")
		r.torrent(1, "a.mp4", "[Quillfeather] First Letter", "", "red.hair")
		r.torrent(2, "b.mp4", "[Quillfeather] Second Letter", "", "Red.Hair")
		r.srv.add(srvScene{ID: 1, files: []srvFile{far("a.mp4")}})
		r.srv.add(srvScene{ID: 2, files: []srvFile{far("b.mp4")}})
		if out := r.mustRun("--torrent-new-tags"); strings.Count(strings.ToLower(out), `+ tag       "red hair"`) != 1 {
			t.Error(out)
		}
		wantIn(t, r.mustRun(), "Tags left out: 1 not in")
		for _, flag := range []string{"--torrent-new-tags", "--cover"} {
			out, _, err := r.run(flag, "--format", "json")
			if err != nil {
				t.Fatal(err)
			}
			var env struct{ Result importResultJSON }
			if err := json.Unmarshal([]byte(out), &env); err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, name := range slices.Concat(env.Result.WouldCreate.Tags, env.Result.DroppedTags) {
				got = append(got, strings.ToLower(name))
			}
			same(t, flag, got, []string{"red hair"})
		}
	})
}

func TestImportTorrentsDryRunFailuresInJSON(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.fullTorrent("")
		r.srv.add(srvScene{ID: 1, files: []srvFile{far("video.mp4")}})
		r.tr.hook(func(_, body string) bool { return strings.Contains(body, "red hair") })
		out, stderr, err := r.run("--torrent-new-tags", "--format", "json")
		if err != nil {
			t.Fatal(err)
		}
		var env struct {
			OK     bool
			Result importResultJSON
		}
		if err := json.Unmarshal([]byte(out), &env); err != nil {
			t.Fatal(err)
		}
		if f := env.Result.Failures; !env.OK || len(f) != 1 || f[0].Op != "tag" || f[0].Name != "red hair" || f[0].SceneID == "" {
			t.Errorf("ok = %v, failures = %+v", env.OK, f)
		}
		wantIn(t, stderr, `warning: tag "red hair"`)
	})
}

func TestIsLocalPath(t *testing.T) {
	tests := []struct {
		path               string
		windows, elsewhere bool
	}{
		{`C:\videos\a.mp4`, true, false},
		{`c:/videos/a.mp4`, true, false},
		{`/videos/a.mp4`, false, true},
		{`\\host\share\a.mp4`, false, false},
		{`//host/share/a.mp4`, false, false},
		{`\/host\share\a.mp4`, false, false},
		{`/\host\share\a.mp4`, false, false},
		{`\\?\C:\a.mp4`, false, false},
		{`\\?\UNC\host\share\a.mp4`, false, false},
		{`\\.\pipe\a`, false, false},
		{`\??\C:\a.mp4`, false, false},
		{`\??\UNC\host\share\a.mp4`, false, false},
		{`C:a.mp4`, false, false},
		{`1:\a.mp4`, false, false},
		{`\videos\a.mp4`, false, false},
		{`a.mp4`, false, false},
		{``, false, false},
		{`/`, false, false},
	}
	for _, tt := range tests {
		if got := isLocalPath(tt.path, true); got != tt.windows {
			t.Errorf("%q on Windows = %v", tt.path, got)
		}
		if got := isLocalPath(tt.path, false); got != tt.elsewhere {
			t.Errorf("%q elsewhere = %v", tt.path, got)
		}
	}
}

func TestCompleteList(t *testing.T) {
	broken := errors.New("broken")
	for _, tc := range []struct {
		name  string
		reads [][]string // the last one repeats
		total int
		err   error
		want  int
		calls int
	}{
		{"whole", [][]string{{"1", "2"}}, 2, nil, 2, 1},
		{"empty", [][]string{{}}, 0, nil, 0, 1},
		{"more than the total", [][]string{{"1", "2", "3"}}, 2, nil, 3, 1},
		{"whole the second time", [][]string{{"1", "1"}, {"1", "2"}}, 2, nil, 2, 2},
		{"never whole", [][]string{{"1", "1"}}, 2, nil, -1, 2},
		{"error", [][]string{{"1"}}, 1, broken, -1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			got, err := completeList(t.Context(), "studios", func(s string) string { return s }, nil,
				func(progress func(fetched, total int)) ([]string, error) {
					list := tc.reads[min(calls, len(tc.reads)-1)]
					calls++
					progress(len(list), tc.total)
					return list, tc.err
				})
			same(t, "calls", calls, tc.calls)
			if (err != nil) != (tc.want < 0) || err == nil && len(got) != tc.want {
				t.Errorf("%v, %v", got, err)
			}
		})
	}
}

// A server whose pages keep repeating one performer or studio stops the run.
func TestImportTorrentsIncompleteList(t *testing.T) {
	for _, kind := range []string{"performer", "studio"} {
		onBothServers(t, func(t *testing.T, r *torrentRig) {
			r.fullTorrent("")
			r.srv.add(srvScene{ID: 1, files: []srvFile{far("video.mp4")}})
			reads := 0
			inner := r.srv.http().Config.Handler
			r.srv.http().Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path == "/api/"+kind+"s/find" {
					reads++
					writeJSON(w, 200, map[string]any{"totalCount": 2, "items": []any{
						map[string]any{"id": 7, "name": "Same"}, map[string]any{"id": 7, "name": "Same"},
					}})
					return
				}
				inner.ServeHTTP(w, req)
			})
			if srv, ok := r.srv.(*stashDB); ok {
				srv.entities[kind] = []*stashEntity{{id: 7, name: "Same"}, {id: 7, name: "Same"}}
				reads = 2
			}
			_, stderr, err := r.run("--apply")
			if err == nil || !strings.Contains(stderr, "listed only 1 of its 2 "+kind+"s") {
				t.Errorf("err = %v\n%s", err, stderr)
			}
			same(t, "reads", reads, 2)
			same(t, "writes", r.tr.writes(), 0)
		})
	}
}
