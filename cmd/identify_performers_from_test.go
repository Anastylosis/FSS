package cmd

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/adrg/xdg"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/scraper"
)

const serverKey = "KEYINCONFIG"

// identify runs the command with the server's address and key in the config.
func (r *torrentRig) identify(args ...string) (stdout, stderr string, err error) {
	r.t.Helper()
	secret := map[string]string{"stash": "api_key", "cove": "api_token"}[r.srv.name()]
	yaml := fmt.Sprintf("out_dir: %q\n%s:\n  url: %s\n  %s: %s\n", r.data, r.srv.name(), strconv.Quote(r.srv.http().URL), secret, serverKey)
	if err := os.WriteFile(filepath.Join(xdg.ConfigHome, "fss", "config.yaml"), []byte(yaml), 0o600); err != nil {
		r.t.Fatal(err)
	}
	stdout, stderr, err = runTorrents(r.t, append([]string{r.videos, "--torrents", r.dir}, args...)...)
	if strings.Contains(stdout+stderr, serverKey) {
		r.t.Errorf("the key is shown:\n%s\n%s", stdout, stderr)
	}
	return stdout, stderr, err
}

func (r *torrentRig) noNFO() {
	r.t.Helper()
	if got, _ := filepath.Glob(filepath.Join(r.videos, "*.nfo")); len(got) != 0 {
		r.t.Errorf("written: %v", got)
	}
}

func nfoValues(nfo, element string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`<`+element+`>([^<]*)</`).FindAllStringSubmatch(nfo, -1) {
		out = append(out, m[1])
	}
	return out
}

func TestIdentifyPerformersFrom(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.srv.know("performer", "Hester Prynne", "Hester P")
		r.srv.know("performer", "Pearl Prynne")
		r.srv.know("performer", "Pearl Prynne")
		r.srv.know("performer", "Hester Bondage")
		r.srv.know("tag", "red hair")
		for i, tor := range []struct {
			name, title string
			tags        []string
		}{
			{"alias", "[Quillfeather] Hester P - First", []string{"hester.p", "hester.prynne", "red.hair"}},
			{"twice", "[Quillfeather] Pearl Prynne - Second", []string{"pearl.prynne"}},
			{"word", "[Quillfeather] Hester Bondage - Third", []string{"hester.bondage"}},
			{"new", "[Quillfeather] Arthur Dimmesdale - Fourth", []string{"arthur.dimmesdale"}},
		} {
			seed := int64(i + 1)
			r.torrent(seed, tor.name+".mp4", tor.title, "", tor.tags...)
			r.srv.add(srvScene{ID: i + 1, files: []srvFile{r.here(seed, tor.name+".mp4")}})
		}

		without, _, err := r.identify()
		if err != nil {
			t.Fatal(err)
		}
		wantIn(t, without, "possible performers, not written: Hester Bondage")
		if n := len(r.tr.keys); n != 0 || strings.Contains(without, "Connected") {
			t.Errorf("%d requests without the flag:\n%s", n, without)
		}

		label := map[string]string{"stash": "Stash", "cove": "Cove"}[r.srv.name()]
		dry, stderr, err := r.identify("--performers-from", r.srv.name())
		if err != nil || stderr != "" {
			t.Fatalf("%v %s", err, stderr)
		}
		wantIn(t, dry, "Connected to "+label, "Loading "+label+" performers...", "4 / 4",
			"ambiguous performers, not written: Pearl Prynne", "(Quillfeather, Hester Bondage)")
		r.noNFO()

		out, _, err := r.identify("--performers-from", r.srv.name(), "--apply", "--format", "json")
		if err != nil {
			t.Fatal(err)
		}
		var env struct{ Result identifyResultJSON }
		if err := json.Unmarshal([]byte(out), &env); err != nil {
			t.Fatal(err)
		}
		same(t, "performersFrom", env.Result.PerformersFrom, &performersFromJSON{Server: r.srv.name(), Count: 4})
		same(t, "ambiguous", env.Result.Files[2].AmbiguousPerformers, []string{"Pearl Prynne"})
		if n := r.tr.writes(); n != 0 {
			t.Errorf("%d requests that write: %v", n, r.tr.keys)
		}
		if n := r.tr.count("findScene", "tudio", "findTag", "/api/tags"); n != 0 {
			t.Errorf("more than the performers was read: %v", r.tr.keys)
		}
		if !strings.Contains(r.tr.raw.String(), serverKey) {
			t.Error("the configured key was not used")
		}

		// The import decides the same.
		r.mustRun("--apply")
		for i, tc := range []struct {
			name string
			want []string
		}{
			{"alias", []string{"Hester Prynne"}},
			{"twice", nil},
			{"word", []string{"Hester Bondage"}},
			{"new", []string{"Arthur Dimmesdale"}},
		} {
			nfo := readText(t, r.videos, tc.name+".nfo")
			same(t, tc.name, nfoValues(nfo, "name"), tc.want)
			same(t, tc.name+" imported", r.srv.get(i+1).Performers, tc.want)
			if tc.name == "alias" {
				same(t, "tags", nfoValues(nfo, "tag"), []string{"red hair"})
			}
		}
	})
}

func TestIdentifyPerformersFromLeavesOutIgnored(t *testing.T) {
	srv := newStashDB(t)
	r := newTorrentRig(t, srv)
	srv.know("performer", "Hester Prynne", "Hester P")
	srv.entities["performer"][0].ignored = true
	r.torrent(1, "main.mp4", "[Quillfeather] Hester Prynne - First", "", "hester.prynne")
	r.torrent(2, "alias.mp4", "[Quillfeather] Hester P - Second", "", "hester.p")
	r.here(1, "main.mp4")
	r.here(2, "alias.mp4")
	out, _, err := r.identify("--performers-from", "stash", "--apply")
	if err != nil {
		t.Fatal(err)
	}
	wantIn(t, out, "possible performers, not written: Hester Prynne")
	for _, name := range []string{"main.nfo", "alias.nfo"} {
		same(t, name, nfoValues(readText(t, r.videos, name), "name"), []string(nil))
	}
}

func TestIdentifyPerformersFromBadArguments(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.fullTorrent("")
		r.here(1, "video.mp4")
		for _, tc := range []struct {
			want string
			args []string
		}{
			{"--performers-from needs one of: stash, cove", []string{"--performers-from", "plex"}},
			{"--performers-from needs one of: stash, cove", []string{"--performers-from", ""}},
			{"--torrents cannot be combined with --json yet", []string{"--performers-from", r.srv.name(), "--json", "x"}},
		} {
			out, stderr, err := r.identify(append(tc.args, "--format", "json")...)
			if err == nil || !strings.Contains(stderr, tc.want) || identifyErrCode(t, out) != codeInvalidArgs {
				t.Errorf("%v: err = %v\n%s", tc.args, err, out)
			}
		}
		out, stderr, err := runTorrents(t, r.videos, "--performers-from", r.srv.name(), "--format", "json")
		if err == nil || !strings.Contains(stderr, "--performers-from needs --torrents") || identifyErrCode(t, out) != codeInvalidArgs {
			t.Errorf("err = %v\n%s", err, out)
		}
		if n := len(r.tr.keys); n != 0 {
			t.Errorf("%d requests were made", n)
		}
	})
}

func TestIdentifyPerformersFromServerFailure(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.fullTorrent("")
		r.here(1, "video.mp4")
		fails := func(what, wantErr, wantCode string) {
			t.Helper()
			out, stderr, err := r.identify("--performers-from", r.srv.name(), "--apply", "--format", "json")
			if exitCodeOf(err) != 1 || !strings.Contains(stderr, wantErr) || identifyErrCode(t, out) != wantCode {
				t.Errorf("%s: err = %v\n%s", what, err, out)
			}
			r.noNFO()
		}
		r.tr.hook(func(key, _ string) bool { return strings.Contains(key, "erformers") })
		fails("listing", "loading "+r.srv.name()+" performers: ", codeError)
		r.tr.hook(nil)
		if f, ok := r.srv.(coveDB); ok {
			f.token = "another"
			fails("token", "the API token is missing or invalid", codeConfig)
		}
		r.srv.http().Close()
		fails("closed", "connecting to "+r.srv.name()+": ", r.srv.name()+"_unreachable")
	})
}

func TestIdentifyPerformersFromCancelled(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		r.fullTorrent("")
		r.here(1, "video.mp4")
		c := &config.Config{}
		c.Stash.URL, c.Cove.URL = r.srv.http().URL, r.srv.http().URL
		from := r.srv.name()
		o := identifyOpts{dir: r.videos, torrents: []string{r.dir}, performersFrom: &from, apply: true}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		r.tr.hook(func(key, _ string) bool {
			if strings.Contains(key, "erformers") {
				cancel()
			}
			return false
		})
		res, err := identifyCore(ctx, c, o)
		if exitCodeOf(err) != ExitInterrupted || res == nil || !res.Interrupted {
			t.Errorf("err = %v, result = %+v", err, res)
		}
		r.noNFO()
	})
}

func TestIdentifyPerformersFromLeakNothing(t *testing.T) {
	info := torrentInfo("folder", torrentVideo{"video.mp4", videoBody(1)})
	info["source"] = "MARKERSOURCE"
	meta := torrentMeta(threadTitle, "", "hester.prynne")
	meta["description"] = "[b]Description[/b]\n" + threadPlot + " https://tracker.test/MARKERTEXT"
	tor := bdict{
		"announce": "https://tracker.test/MARKERANNOUNCE/announce",
		"comment":  "https://tracker.test/details?id=MARKERCOMMENT",
		"info":     info, "metadata": meta,
	}
	check := leakCheck(info)
	hash := sha1.Sum([]byte(bencode(info)))
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		defer scraper.SetVerbose(0)
		r.srv.know("performer", "Hester Prynne")
		putTorrent(t, r.dir, hex.EncodeToString(hash[:])+".torrent", tor)
		r.here(1, "video.mp4")
		for _, format := range []string{"text", "json"} {
			out, stderr, err := r.identify("--performers-from", r.srv.name(), "--apply", "--force", "-ddd", "--format", format)
			if err != nil {
				t.Fatal(err)
			}
			check(t, "stdout", out)
			check(t, "stderr", stderr)
		}
		nfo := readText(t, r.videos, "video.nfo")
		check(t, "the .nfo", nfo)
		wantIn(t, nfo, "The Scarlet Thread", "Hester Prynne")
		r.tr.mu.Lock()
		defer r.tr.mu.Unlock()
		check(t, "a request", r.tr.raw.String())
		if strings.Contains(r.tr.raw.String(), "Scarlet") || strings.Contains(nfo, serverKey) {
			t.Error("the server was told about a torrent, or the .nfo holds the key")
		}
		if len(r.tr.keys) == 0 {
			t.Errorf("requests = %q", r.tr.keys)
		}
	})
}
