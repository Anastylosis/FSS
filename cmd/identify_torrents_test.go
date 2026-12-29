package cmd

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/identify"
	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/match"
	"github.com/Anastylosis/FSS/scraper"
)

type bdict map[string]any

func bencode(v any) string {
	switch v := v.(type) {
	case string:
		return fmt.Sprintf("%d:%s", len(v), v)
	case int:
		return fmt.Sprintf("i%de", v)
	case []string:
		s := "l"
		for _, e := range v {
			s += bencode(e)
		}
		return s + "e"
	case []bdict:
		var s strings.Builder
		for _, e := range v {
			s.WriteString(bencode(e))
		}
		return "l" + s.String() + "e"
	case bdict:
		var keys []string
		for k := range v {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		s := "d"
		for _, k := range keys {
			s += bencode(k) + bencode(v[k])
		}
		return s + "e"
	}
	panic(fmt.Sprintf("cannot encode %T", v))
}

type torrentVideo struct {
	name string
	body []byte
}

const testPiece = 64 << 10

func videoBody(seed int64) []byte {
	b := make([]byte, 3*testPiece)
	_, _ = rand.New(rand.NewSource(seed)).Read(b)
	return b
}

func torrentInfo(name string, videos ...torrentVideo) bdict {
	var all []byte
	files := []bdict{}
	for _, v := range videos {
		all = append(all, v.body...)
		files = append(files, bdict{"length": len(v.body), "path": []string{v.name}})
	}
	var sums []byte
	for part := range slices.Chunk(all, testPiece) {
		sum := sha1.Sum(part)
		sums = append(sums, sum[:]...)
	}
	return bdict{"name": name, "piece length": testPiece, "pieces": string(sums), "files": files}
}

func torrentMeta(title, cover string, tags ...string) bdict {
	return bdict{"title": title, "description": "", "cover url": cover, "taglist": tags}
}

func putFile(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func putTorrent(t *testing.T, dir, name string, tor bdict) string {
	t.Helper()
	return putFile(t, dir, name, []byte(bencode(tor)))
}

// torrentsFixture has one video per outcome. No store data exists: the config
// is empty, so loading the default out_dir would fail.
func torrentsFixture(t *testing.T, cover string) (videos, torrents string) {
	t.Helper()
	isolateXDG(t)
	videos, torrents = t.TempDir(), t.TempDir()
	put := func(seed int64, onDisk string, tor bdict, inTorrent ...torrentVideo) {
		putFile(t, videos, onDisk, videoBody(seed))
		if tor != nil {
			tor["info"] = torrentInfo(fmt.Sprintf("folder %d", seed), inTorrent...)
			putTorrent(t, torrents, fmt.Sprintf("t%d.torrent", seed), tor)
		}
	}

	put(1, "exact.mp4", bdict{"metadata": torrentMeta(
		"[Quillfeather] Hester Prynne, Arthur Dimmesdale - The Scarlet Thread (2024-03-02) [1080p]",
		cover, "hester.prynne", "arthur.dimmesdale", "red.hair")}, torrentVideo{"exact.mp4", videoBody(1)})
	put(2, "renamed.mp4", bdict{"metadata": torrentMeta(
		"[Quillfeather] Hester Prynne, Pearl Prynne - Walk in the Forest (2024-04-05)", "", "hester.prynne", "red.hair")}, torrentVideo{"first name.mp4", videoBody(2)})

	pack := bdict{"metadata": torrentMeta("PACKTITLE everything", "https://img.test/packcover.jpg", "hester.prynne", "packtag")}
	put(3, "[Quill And Feather] Hester Prynne - A Letter Home (2023-01-09).mp4", pack,
		torrentVideo{"[Quill And Feather] Hester Prynne - A Letter Home (2023-01-09).mp4", videoBody(3)}, torrentVideo{"0042.mp4", videoBody(4)})
	put(4, "0042.mp4", nil)

	double := []torrentVideo{{"double.mp4", videoBody(5)}}
	put(5, "double.mp4", bdict{"metadata": torrentMeta("[Quillfeather] One Side of It", "")}, double...)
	putTorrent(t, torrents, "t5b.torrent", bdict{"metadata": torrentMeta("[Quillfeather] Another Side of It", ""), "info": torrentInfo("other", double...)})

	put(6, "unknown.mp4", nil)
	put(7, "7.mp4", bdict{"metadata": torrentMeta("", "", "red.hair")}, torrentVideo{"7.mp4", videoBody(7)})
	put(8, "described.mp4", bdict{"metadata": torrentMeta("[Quillfeather] Already Described", "")}, torrentVideo{"described.mp4", videoBody(8)})
	putFile(t, videos, "described.nfo", []byte("mine"))
	put(9, "bare.mp4", bdict{}, torrentVideo{"bare.mp4", videoBody(9)})
	putFile(t, videos, "empty.mp4", nil)
	return videos, torrents
}

// runTorrents returns the output with stderr and the error apart from stdout.
func runTorrents(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	stderr = captureStderr(t, func() { stdout, err = runGolden(t, append([]string{"identify"}, args...)...) })
	if err != nil {
		stderr += err.Error()
	}
	return stdout, stderr, err
}

func TestGoldenIdentifyTorrents(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"torrents-dry", nil},
		{"torrents-apply", []string{"--apply"}},
	} {
		for _, format := range []string{"text", "json"} {
			t.Run(tc.name+"/"+format, func(t *testing.T) {
				videos, torrents := torrentsFixture(t, "https://img.test/cover.jpg")
				args := append([]string{videos, "--torrents", torrents, "--format", format}, tc.args...)
				out, stderr, err := runTorrents(t, args...)
				if err != nil || stderr != "" {
					t.Fatalf("err = %v, stderr = %q", err, stderr)
				}
				checkGolden(t, "identify."+tc.name+"."+format+".golden", normalizeOut(out, videos, torrents))
				if tc.args == nil {
					if got, _ := filepath.Glob(filepath.Join(videos, "*.[nt][fx][ot]")); len(got) != 1 {
						t.Errorf("a dry run left %v", got)
					}
					return
				}
				if format == "json" {
					return
				}
				checkGolden(t, "identify."+tc.name+".report.golden", normalizeOut(readText(t, videos, "fss-report.txt"), videos))
				checkGolden(t, "identify."+tc.name+".exact.nfo.golden", readText(t, videos, "exact.nfo"))
				checkGolden(t, "identify."+tc.name+".pack.nfo.golden", readText(t, videos, "[Quill And Feather] Hester Prynne - A Letter Home (2023-01-09).nfo"))
				got, _ := filepath.Glob(filepath.Join(videos, "*.nfo"))
				if len(got) != 4 || readText(t, videos, "described.nfo") != "mine" {
					t.Errorf("nfo files = %v", got)
				}
			})
		}
	}
}

func readText(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestIdentifyTorrentsForce(t *testing.T) {
	videos, torrents := torrentsFixture(t, "")
	if out, _, err := runTorrents(t, videos, "--torrents", torrents, "--apply", "--force", "--no-report"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := readText(t, videos, "described.nfo"); !strings.Contains(got, "<title>Already Described</title>") {
		t.Errorf("nfo = %s", got)
	}
}

// A flag repeated, a single file and a path with a comma all work.
func TestIdentifyTorrentsSeveralPaths(t *testing.T) {
	videos, torrents := torrentsFixture(t, "")
	comma := filepath.Join(t.TempDir(), "Hester, Pearl")
	if err := os.Mkdir(comma, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(torrents, "t2.torrent"), filepath.Join(comma, "t2.torrent")); err != nil {
		t.Fatal(err)
	}
	out, _, err := runTorrents(t, videos, "--torrents", filepath.Join(torrents, "t1.torrent"), "--torrents", comma)
	if err != nil || !strings.Contains(out, "2 would match") {
		t.Errorf("err = %v\n%s", err, out)
	}
}

func TestIdentifyTorrentsBadArguments(t *testing.T) {
	videos, torrents := torrentsFixture(t, "")
	hash := strings.Repeat("ab", 20)
	for _, tc := range []struct {
		name, want string
		args       []string
	}{
		{"missing json", "x.json", []string{"--torrents", torrents, "--json", "x.json"}},
		{"empty json", "--json needs a value", []string{"--torrents", torrents, "--json", ""}},
		{"empty dir", "--dir needs a value", []string{"--torrents", torrents, "--dir", ""}},
		{"no db", "--db needs a value", []string{"--torrents", torrents, "--db="}},
		{"two sources", "--db cannot be combined", []string{"--torrents", torrents, "--db", "--dir", torrents}},
		{"from-studio", "--from-studio only applies", []string{"--torrents", torrents, "--from-studio", "x"}},
		{"from-performer", "--from-performer only applies", []string{"--torrents", torrents, "--from-performer", "x"}},
		{"from-creator", "--from-creator only applies", []string{"--torrents", torrents, "--from-creator", "x"}},
		{"creators-dir", "--creators-dir only applies", []string{"--torrents", torrents, "--creators-dir", "x"}},
		{"include-deleted", "--include-deleted only applies", []string{"--torrents", torrents, "--include-deleted"}},
		{"no path", "--torrents needs", []string{"--torrents", ""}},
		{"missing path", "absent", []string{"--torrents", filepath.Join(torrents, "absent")}},
		{"missing infohash", "<infohash>.torrent", []string{"--torrents", filepath.Join(torrents, hash+".torrent")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, stderr, err := runTorrents(t, append([]string{videos, "--format", "json"}, tc.args...)...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q in it", err, tc.want)
			}
			if code := identifyErrCode(t, out); code != codeInvalidArgs {
				t.Errorf("code = %q", code)
			}
			if strings.Contains(out+stderr, hash) {
				t.Errorf("the infohash is shown: %s%s", out, stderr)
			}
		})
	}
}

func TestIdentifyTorrentsNoneUsable(t *testing.T) {
	videos, _ := torrentsFixture(t, "")
	noVideo, broken := t.TempDir(), t.TempDir()
	putTorrent(t, noVideo, "a.torrent", bdict{"info": torrentInfo("book", torrentVideo{"book.pdf", videoBody(1)})})
	putFile(t, broken, "a.torrent", []byte("d3:"))
	for name, dir := range map[string]string{"empty": t.TempDir(), "no video": noVideo, "broken": broken} {
		out, stderr, err := runTorrents(t, videos, "--torrents", dir, "--format", "json")
		if err == nil || !strings.Contains(err.Error(), "no usable torrent") || identifyErrCode(t, out) != codeError {
			t.Errorf("%s: err = %v, out = %s", name, err, out)
		}
		if (name == "broken") != strings.Contains(stderr, "warning: ") {
			t.Errorf("%s: stderr = %q", name, stderr)
		}
	}
}

func TestIdentifyTorrentsBadFileIsAWarning(t *testing.T) {
	videos, torrents := torrentsFixture(t, "")
	hash := strings.Repeat("0123456789abcdefABCD", 2)
	putFile(t, torrents, hash+".torrent", []byte("d8:announce30:https://tracker.test/BADMARKER"))
	out, stderr, err := runTorrents(t, videos, "--torrents", torrents, "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		Result struct {
			TorrentProblems []torrentProblemJSON `json:"torrentProblems"`
			Stats           identifyStatsJSON    `json:"stats"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatal(err)
	}
	p := env.Result.TorrentProblems
	if len(p) != 1 || p[0].Path != filepath.Join(torrents, "<infohash>.torrent") || p[0].Error == "" || env.Result.Stats.Matched != 3 {
		t.Errorf("result = %+v", env.Result)
	}
	for _, want := range []string{"warning: " + filepath.Join(torrents, "<infohash>.torrent") + ": ", "warning: skipped 1 torrent file(s)"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q: %s", want, stderr)
		}
	}
	if s := out + stderr; strings.Contains(s, hash) || strings.Contains(s, "BADMARKER") {
		t.Errorf("leak: %s", s)
	}
}

func TestIdentifyTorrentsUnreadableVideo(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a file the process cannot read")
	}
	videos, torrents := torrentsFixture(t, "")
	// Neither may be opened: one is identified by name and size, one has an .nfo.
	for _, name := range []string{"renamed.mp4", "exact.mp4", "described.mp4"} {
		if err := os.Chmod(filepath.Join(videos, name), 0); err != nil {
			t.Fatal(err)
		}
	}
	out, _, err := runTorrents(t, videos, "--torrents", torrents)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"(cannot read the video: permission denied)", "2 would match", "(nfo exists)"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if strings.Count(out, "cannot read") != 1 {
		t.Errorf("more than one video was opened:\n%s", out)
	}
}

func TestIdentifyTorrentsWriteFailure(t *testing.T) {
	videos, torrents := torrentsFixture(t, "")
	if err := os.Mkdir(filepath.Join(videos, "exact.nfo"), 0o755); err != nil {
		t.Fatal(err)
	}
	out, _, err := runTorrents(t, videos, "--torrents", torrents, "--apply", "--force")
	if exitCodeOf(err) != 1 || !strings.Contains(out, "FAILED     exact.mp4") || !strings.Contains(out, ", 1 failed") {
		t.Errorf("err = %v\n%s", err, out)
	}
}

// endingCtx ends after a number of checks, so that a run can be cancelled at
// every point where it looks, hashing included.
type endingCtx struct {
	context.Context
	left int
}

func (c *endingCtx) Err() error {
	if c.left <= 0 {
		return context.Canceled
	}
	c.left--
	return nil
}

func TestIdentifyTorrentsCancelledAnywhere(t *testing.T) {
	videos, torrents := torrentsFixture(t, "")
	o := identifyOpts{dir: videos, torrents: []string{torrents}}
	for n := 0; ; n++ {
		res, err := identifyCore(&endingCtx{t.Context(), n}, &config.Config{}, o)
		if err == nil {
			// Files of three reads each, so there were checks inside them.
			if n < 30 || res.Interrupted {
				t.Errorf("finished after %d checks, interrupted = %v", n, res.Interrupted)
			}
			return
		}
		if exitCodeOf(err) != ExitInterrupted || res == nil || !res.Interrupted {
			t.Fatalf("after %d checks: err = %v, result = %+v", n, err, res)
		}
		for _, f := range res.Files {
			if strings.Contains(f.SkipReason, "cannot read") {
				t.Fatalf("after %d checks: cancelling reads as an unreadable video", n)
			}
		}
	}
}

func TestRenderPerformersToCheck(t *testing.T) {
	var b bytes.Buffer
	renderIdentify(&b, &identifyResultJSON{absDir: "/v", raw: []identify.Result{
		{VideoPath: "/v/a.mp4", Method: "exact", Scene: &match.MergedScene{Title: "Some Title"}, PossiblePerformers: []string{"Pearl", "Hester"}, AmbiguousPerformers: []string{"Roger"}},
		{VideoPath: "/v/b.mp4", Confidence: match.MatchAmbiguous, Reason: "two fit", AmbiguousPerformers: []string{"Arthur"}},
	}}, identifyOpts{})
	for _, want := range []string{
		"→  \"Some Title\"\n             possible performers, not written: Pearl, Hester\n             ambiguous performers, not written: Roger\n",
		"(two fit)\n             ambiguous performers, not written: Arthur\n",
	} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("no %q in:\n%s", want, b.String())
		}
	}
}

func TestHideInfohash(t *testing.T) {
	h40, h64 := strings.Repeat("aB", 20), strings.Repeat("0f", 32)
	for in, want := range map[string]string{
		"/t/" + h40 + ".torrent":                           "/t/<infohash>.torrent",
		"/t/" + h64 + "/x_" + h40:                          "/t/<infohash>/x_<infohash>",
		"/t/" + h40[1:] + ".torrent":                       "/t/" + h40[1:] + ".torrent",
		"/t/Some Title 2024.torrent":                       "/t/Some Title 2024.torrent",
		"/t/a" + h40 + ".torrent":                          "/t/<infohash>.torrent",
		"/t/" + strings.Repeat("ABCDEFG2", 4) + ".torrent": "/t/<infohash>.torrent",
		h40 + ".torrent, " + h40 + "/":                     "<infohash>.torrent, <infohash>/",
	} {
		if got := hideInfohash(in); got != want {
			t.Errorf("hideInfohash(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestIdentifyTorrentsLeakNothing runs every kind of output on a torrent whose
// private parts hold markers. None of them, and no infohash, may get out.
func TestIdentifyTorrentsLeakNothing(t *testing.T) {
	var mu sync.Mutex
	var requests strings.Builder
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dump, _ := httputil.DumpRequest(r, true)
		mu.Lock()
		requests.Write(dump)
		mu.Unlock()
		_, _ = w.Write([]byte("\xff\xd8\xffjpegdata"))
	}))
	defer srv.Close()

	isolateXDG(t)
	body := videoBody(1)
	info := torrentInfo("folder", torrentVideo{"video.mp4", body})
	info["source"] = "MARKERSOURCE"
	info["private"] = 1
	plot := "Hester Prynne walks to the market place and reads the letter that was left there for her."
	tor := bdict{
		"announce":      "https://tracker.test/MARKERANNOUNCE/announce",
		"announce-list": []string{"https://tracker.test/MARKERLIST/announce"},
		"comment":       "https://tracker.test/details?id=MARKERCOMMENT",
		"info":          info,
		"metadata": bdict{
			"title":       "[Quillfeather] Hester Prynne - The Scarlet Thread \x1b[31m",
			"description": "[b]Description[/b]\n" + plot + " [url=https://tracker.test/MARKERLINK]more[/url] https://tracker.test/MARKERTEXT",
			"cover url":   srv.URL + "/cover.jpg",
			"taglist":     []string{"hester.prynne", "red.hair"},
		},
	}
	v1, v2 := sha1.Sum([]byte(bencode(info))), sha256.Sum256([]byte(bencode(info)))
	leaks := leakCheck(info)
	check := func(where, s string) { t.Helper(); leaks(t, where, s) }

	good, bad := t.TempDir(), t.TempDir()
	whole := putTorrent(t, good, hex.EncodeToString(v1[:])+".torrent", tor)
	cut := bencode(tor)
	putFile(t, bad, hex.EncodeToString(v1[:])+".torrent", []byte(cut[:len(cut)/2]))
	putFile(t, bad, strings.ToUpper(hex.EncodeToString(v2[:]))+".torrent", []byte(cut+"MARKERTRAILING"))

	defer scraper.SetVerbose(0)
	hashed := t.TempDir()
	tor["metadata"].(bdict)["cover url"] = srv.URL + "/" + hex.EncodeToString(v1[:]) + ".jpg"
	putTorrent(t, hashed, "a.torrent", tor)
	for _, tc := range []struct {
		name string
		args []string
		fail bool
	}{
		{"hash in the cover", []string{"--torrents", hashed, "--apply"}, false},
		{"hash in the poster", []string{"--torrents", hashed, "--apply", "--poster"}, false},
		{"dry run", []string{"--torrents", good}, false},
		{"file", []string{"--torrents", whole}, false},
		{"apply", []string{"--torrents", good, "--apply"}, false},
		{"poster", []string{"--torrents", good, "--apply", "--poster", "--poster-allow-private"}, false},
		{"poster refused", []string{"--torrents", good, "--apply", "--poster"}, false},
		{"corrupt", []string{"--torrents", good, "--torrents", bad, "--apply"}, false},
		{"corrupt only", []string{"--torrents", bad}, true},
		{"missing", []string{"--torrents", whole + ".old"}, true},
	} {
		for _, format := range []string{"text", "json"} {
			t.Run(tc.name+"/"+format, func(t *testing.T) {
				videos := t.TempDir()
				putFile(t, videos, "video.mp4", body)
				putFile(t, videos, "other.mp4", nil) // makes the report necessary
				args := append([]string{videos, "-ddd", "--format", format}, tc.args...)
				out, stderr, err := runTorrents(t, args...)
				if (err != nil) != tc.fail {
					t.Fatalf("err = %v\n%s", err, stderr)
				}
				check("stdout", out)
				check("stderr", stderr)
				if !slices.Contains(args, "--apply") {
					return
				}
				entries, err := os.ReadDir(videos)
				if err != nil {
					t.Fatal(err)
				}
				for _, e := range entries {
					if strings.HasSuffix(e.Name(), ".mp4") {
						continue
					}
					check(e.Name(), readText(t, videos, e.Name()))
				}
				if nfo := readText(t, videos, "video.nfo"); !strings.Contains(nfo, "The Scarlet Thread") || !strings.Contains(nfo, plot) {
					t.Errorf("the .nfo lacks the title or plot, so this proves little:\n%s", nfo)
				}
				readText(t, videos, "fss-report.txt")
			})
		}
	}
	if requests.Len() == 0 {
		t.Error("no poster was requested")
	}
	check("a request", requests.String())
}

func TestTorrentLookupRefusesNonRegularFiles(t *testing.T) {
	_, err := (&torrentLookup{}).Lookup(t.Context(), t.TempDir())
	if err == nil || err.Error() != "cannot read the video: not a regular file" {
		t.Errorf("err = %v", err)
	}
	_, err = (&torrentLookup{}).Lookup(t.Context(), filepath.Join(t.TempDir(), "gone.mp4"))
	if !errors.Is(err, os.ErrNotExist) || strings.Contains(err.Error(), "gone") {
		t.Errorf("err = %v", err)
	}
}
