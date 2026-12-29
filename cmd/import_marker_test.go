package cmd

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/match"
	stash "github.com/Anastylosis/stash-go"
)

func isUpdate(key string) bool {
	return key == "mutation sceneUpdate" || strings.HasPrefix(key, "PUT /api/videos/")
}

func isTagCreate(key string) bool { return key == "mutation tagCreate" || key == "POST /api/tags" }

// bothSources runs f for an import from torrents and for a plain one. args
// makes the import find something for "Market Day.mp4".
func bothSources(t *testing.T, f func(t *testing.T, r *torrentRig, args []string)) {
	t.Run("torrents", func(t *testing.T) {
		onBothServers(t, func(t *testing.T, r *torrentRig) {
			r.torrent(1, "Market Day.mp4", "[Quillfeather] Hester Prynne - Market Day", "", "hester.prynne")
			f(t, r, []string{"--torrents", r.dir})
		})
	})
	t.Run("plain", func(t *testing.T) {
		onBothServers(t, func(t *testing.T, r *torrentRig) {
			f(t, r, []string{"--json", putStudio(t, t.TempDir(), shopScene("1", "Market Day"))})
		})
	})
}

// A run that changes nothing leaves no import marker behind.
func TestImportLeavesNoUnusedMarker(t *testing.T) {
	bothSources(t, func(t *testing.T, r *torrentRig, args []string) {
		apply := append([]string{"import", "--apply"}, args...)
		r.srv.add(srvScene{ID: 1, files: []srvFile{far("nothing.mp4")}})
		if out, stderr, err := r.command(apply[0], apply[1:]...); err != nil {
			t.Fatal(err, out, stderr)
		}
		same(t, "tags without a match", r.srv.known("tag"), []string(nil))
		same(t, "writes without a match", r.tr.writes(), 0)

		// Neither does a run whose every update is refused.
		r.srv.add(srvScene{ID: 1, files: []srvFile{far("Market Day.mp4")}})
		r.srv.add(srvScene{ID: 2, files: []srvFile{far("Market Day.mp4")}})
		r.tr.hook(func(key, _ string) bool { return isUpdate(key) })
		_, _, err := r.command(apply[0], apply[1:]...)
		if exitCodeOf(err) != ExitFailure {
			t.Errorf("err = %v", err)
		}
		for _, kind := range []string{"tag", "performer", "studio"} {
			same(t, kind+"s after refused updates", r.srv.known(kind), []string(nil))
		}

		// The marker cannot be created: the run stops before any scene.
		r.tr.hook(func(key, _ string) bool { return isTagCreate(key) })
		before := r.srv.get(1)
		_, stderr, err := r.command(apply[0], apply[1:]...)
		if exitCodeOf(err) != ExitFailure || !strings.Contains(stderr, `ensuring import tag "fss_import"`) {
			t.Errorf("err = %v, stderr:\n%s", err, stderr)
		}
		same(t, "scene", r.srv.get(1), before)
		same(t, "performers", r.srv.known("performer"), []string(nil))
		if _, err := os.Stat(r.changelogPath()); err == nil {
			t.Error("there is a changelog")
		}

		r.tr.hook(nil)
		if _, stderr, err := r.command(apply[0], apply[1:]...); err != nil {
			t.Fatal(err, stderr)
		}
		for id := 1; id <= 2; id++ {
			if !slices.Contains(r.srv.get(id).Tags, "fss_import") {
				t.Errorf("scene %d: %+v", id, r.srv.get(id))
			}
		}
	})
}

// editTags gives every tag an alias.
func editTags(srv importServer) {
	switch f := srv.(type) {
	case *stashDB:
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, e := range f.entities["tag"] {
			e.aliases = []string{"Came From FSS"}
		}
	case coveDB:
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, e := range f.tags {
			e.Aliases = []string{"Came From FSS"}
		}
	}
}

// The marker that a run created may be used or changed by someone else before
// the run ends without a scene.
func TestImportKeepsMarkerInUse(t *testing.T) {
	isTagRead := func(key string) bool {
		return key == "query findTag" || strings.HasPrefix(key, "GET /api/tags/") && !strings.Contains(key, "lookup")
	}
	for name, tc := range map[string]struct {
		meanwhile func(r *torrentRig)
		refuse    func(key string) bool
		want      string
	}{
		"in use": {
			meanwhile: func(r *torrentRig) {
				r.srv.add(srvScene{ID: 2, files: []srvFile{far("other.mp4")}, Tags: []string{"fss_import"}})
			},
			want: "is kept: used by 1",
		},
		"edited":  {meanwhile: func(r *torrentRig) { editTags(r.srv) }, want: "is kept: edited since: aliases"},
		"unknown": {refuse: isTagRead, want: "is kept: asking whether it is in use failed"},
	} {
		t.Run(name, func(t *testing.T) {
			bothSources(t, func(t *testing.T, r *torrentRig, args []string) {
				r.srv.add(srvScene{ID: 1, files: []srvFile{far("Market Day.mp4")}})
				done := false
				r.tr.hook(func(key, _ string) bool {
					if isUpdate(key) && !done && tc.meanwhile != nil {
						done = true
						tc.meanwhile(r)
					}
					return isUpdate(key) || tc.refuse != nil && tc.refuse(key)
				})
				_, stderr, err := r.command("import", append([]string{"--apply"}, args...)...)
				if exitCodeOf(err) != ExitFailure {
					t.Errorf("err = %v", err)
				}
				wantIn(t, stderr, tc.want)
				same(t, "tags", r.srv.known("tag"), []string{"fss_import"})
				if name == "in use" {
					same(t, "tags of the other scene", r.srv.get(2).Tags, []string{"fss_import"})
				}
			})
		})
	}
}

// lateServer passes everything on to srv, but an update of a scene only after
// cancel and a delay.
func lateServer(t *testing.T, r *torrentRig, cancel context.CancelFunc, delay time.Duration) (string, <-chan struct{}) {
	t.Helper()
	u, err := url.Parse(r.srv.http().URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(u)
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		body, _ := io.ReadAll(q.Body)
		q.Body = io.NopCloser(bytes.NewReader(body))
		if bytes.Contains(body, []byte("sceneUpdate(")) || q.Method == http.MethodPut && strings.HasPrefix(q.URL.Path, "/api/videos/") {
			defer close(done)
			cancel()
			time.Sleep(delay)
			// The server finishes what it began: no sign that the client left.
			q = q.WithContext(context.Background())
			w = struct{ http.ResponseWriter }{w}
		}
		proxy.ServeHTTP(w, q)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, done
}

// A cancelled update may land after the first read-back.
func TestImportCancelledUpdateLandsLate(t *testing.T) {
	run := func(t *testing.T, r *torrentRig, delay time.Duration) (stderr string, done <-chan struct{}) {
		r.fullTorrent("")
		r.srv.add(srvScene{ID: 1, files: []srvFile{far("video.mp4")}})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		base, done := lateServer(t, r, cancel, delay)
		c := &config.Config{OutDir: r.data}
		in := stashImportOpts{apply: true, tag: "fss_import", torrents: importTorrentOpts{paths: []string{r.dir}}}
		stderr = captureStderr(t, func() {
			var err error
			if r.srv.name() == "cove" {
				_, err = coveImportCore(ctx, c, coveImportOpts{imp: in, cove: coveOpts{url: base}})
			} else {
				in.stash.url = base
				_, err = stashImportCore(ctx, c, in)
			}
			if exitCodeOf(err) != ExitInterrupted {
				t.Errorf("err = %v", err)
			}
		})
		return stderr, done
	}

	t.Run("in time", func(t *testing.T) {
		onBothServers(t, func(t *testing.T, r *torrentRig) {
			stderr, _ := run(t, r, 300*time.Millisecond)
			wantIn(t, stderr, "applied it")
			got := r.srv.get(1)
			if got.Title != "The Scarlet Thread" || got.Studio != "Quillfeather" {
				t.Errorf("got %+v", got)
			}
			if log := r.changelog(); len(log) != 1 || log[0].Changes["title"].To != "The Scarlet Thread" {
				t.Errorf("changelog = %+v", log)
			}
			if _, stderr, err := r.command("revert", "1", "--apply"); err != nil {
				t.Fatal(err, stderr)
			}
			same(t, "reverted", r.srv.get(1), srvScene{ID: 1})
		})
	})

	t.Run("too late", func(t *testing.T) {
		waits := cancelledWaits
		cancelledWaits = []time.Duration{10 * time.Millisecond}
		defer func() { cancelledWaits = waits }()
		onBothServers(t, func(t *testing.T, r *torrentRig) {
			stderr, done := run(t, r, 500*time.Millisecond)
			wantIn(t, stderr, "outcome unknown", `studio "Quillfeather"`)
			<-done
			if got := r.srv.get(1); got.Title != "The Scarlet Thread" || got.Studio != "Quillfeather" {
				t.Errorf("the update lost something: %+v", got)
			}
			same(t, "performers", r.srv.known("performer"), []string{"Hester Prynne"})
			log := r.changelog()
			if len(log) != 1 || !log[0].Interrupted || log[0].Changes["title"].To != "The Scarlet Thread" {
				t.Fatalf("changelog = %+v", log)
			}
			if r.srv.name() != "cove" {
				if _, stderr, err := r.command("revert", "1", "--apply"); err != nil {
					t.Fatal(err, stderr)
				}
				same(t, "reverted", r.srv.get(1), srvScene{ID: 1})
				return
			}
			if len(log[0].Created) != 3 {
				t.Fatalf("created = %+v", log[0].Created)
			}
			out, stderr, err := r.command("revert", "1", "--apply", "--delete-created")
			if err != nil {
				t.Fatal(err, stderr)
			}
			wantIn(t, out, `deleted performer "Hester Prynne"`, `deleted tag "fss_import"`, `deleted studio "Quillfeather"`)
			same(t, "reverted", r.srv.get(1), srvScene{ID: 1})
		})
	})
}

func TestApplyScene_cancelledAddLandsLate(t *testing.T) {
	for name, tc := range map[string]struct {
		waits []time.Duration
		added []string
	}{
		"in time":  {[]time.Duration{100 * time.Millisecond, 300 * time.Millisecond, 600 * time.Millisecond}, []string{"imp1"}},
		"too late": {[]time.Duration{time.Millisecond}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			waits := cancelledWaits
			cancelledWaits = tc.waits
			defer func() { cancelledWaits = waits }()
			f := newFakeStash(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			f.bulkHook, f.bulkDelay, f.bulkLate = cancel, 300*time.Millisecond, true
			ss := stash.Scene{ID: "1", Files: []stash.File{{Path: "/v/a.mp4"}}}
			var res sceneResult
			captureStderr(t, func() {
				res, _ = applyScene(ctx, newEntityLookup(ctx, f.client()), ts(ss), match.MergedScene{}, nil, nil, "imp1", tagsOnly())
			})
			same(t, "added", res.addedTagIDs, tc.added)
			if tc.added == nil && (len(res.failures) != 1 || !strings.Contains(res.failures[0].Err.Error(), "outcome unknown")) {
				t.Errorf("failures = %v", res.failures)
			}
			time.Sleep(400 * time.Millisecond) // the fake is still writing
		})
	}
}

// Exit 3 is documented, also when a scene failed before.
func TestImportInterruptedAfterFailure(t *testing.T) {
	bothSources(t, func(t *testing.T, r *torrentRig, args []string) {
		for id := 1; id <= 3; id++ {
			r.srv.add(srvScene{ID: id, files: []srvFile{far("Market Day.mp4")}})
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		updates := 0
		r.tr.hook(func(key, _ string) bool {
			if isUpdate(key) {
				if updates++; updates == 2 {
					cancel()
				}
				return updates == 1
			}
			return false
		})
		in := stashImportOpts{apply: true, tag: "fss_import"}
		if args[0] == "--torrents" {
			in.torrents.paths = args[1:]
		} else {
			in.src.jsonFiles = args[1:]
		}
		var err error
		captureStderr(t, func() {
			if r.srv.name() == "cove" {
				_, err = coveImportCore(ctx, &config.Config{OutDir: r.data}, coveImportOpts{imp: in, cove: coveOpts{url: r.srv.http().URL}})
			} else {
				in.stash.url = r.srv.http().URL
				_, err = stashImportCore(ctx, &config.Config{OutDir: r.data}, in)
			}
		})
		if exitCodeOf(err) != ExitInterrupted || updates != 2 {
			t.Errorf("err = %v after %d updates", err, updates)
		}
	})
}

// Without --torrents too, a revert could do nothing with an entry that holds
// only a cover.
func TestImportCoverAloneIsNotRecorded(t *testing.T) {
	cover := coverServer(t)
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		sc := shopScene("1", "Market Day")
		sc.Thumbnail = cover.URL + "/a.jpg"
		r.srv.add(srvScene{ID: 1, External: true, files: []srvFile{far("Market Day.mp4")}})
		include := map[string]string{"stash": "--include-stashbox", "cove": "--include-remote"}[r.srv.name()]
		out, stderr, err := r.command("import", "--json", putStudio(t, t.TempDir(), sc), "--apply", "--fields", "cover", "--cover-allow-private", include)
		if err != nil {
			t.Fatal(err, out, stderr)
		}
		if _, err := os.Stat(r.changelogPath()); !r.srv.get(1).Cover || err == nil {
			t.Errorf("cover = %v, changelog: %v", r.srv.get(1).Cover, err)
		}
		same(t, "tags", r.srv.known("tag"), []string(nil))
	})
}
