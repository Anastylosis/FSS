package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/models"
)

func fullOf(t *testing.T, list []fullChange, id string) fullChange {
	t.Helper()
	for _, f := range list {
		if f.ID == id {
			return f
		}
	}
	t.Fatalf("nothing about %s in %+v", id, list)
	return fullChange{}
}

func TestMCPImportPreviewHidesNothing(t *testing.T) {
	image := httptest.NewServer(http.NotFoundHandler())
	defer image.Close()
	onBothImportRigs(t, image.URL, func(t *testing.T, r *importRig) {
		old := strings.Repeat("old words ", 20) + "OLDEND"
		r.change(1, []srvFile{far("Market Day.mp4")}, func(s *srvScene) { s.Details = old })
		raw, bad := r.call(r.tool("import_preview"), toolArgs{"cover": true})
		if bad {
			t.Fatal(raw)
		}
		var p struct {
			PreviewID string
			Full      []fullChange
		}
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			t.Fatal(err)
		}
		f := fullOf(t, p.Full, "1")
		if f.Details == nil || f.Details.From != old || f.Cover == nil || f.Cover.URL == "" || f.Cover.Replaces == "" {
			t.Fatalf("%+v", f)
		}
		if f.Creates == nil || len(f.Creates.Tags)+len(f.Creates.Performers) == 0 {
			t.Errorf("what is created: %+v", f.Creates)
		}
		r.call(r.tool("import_apply"), toolArgs{"preview_id": p.PreviewID})
		if got := r.srv.get(1).Details; got != f.Details.To {
			t.Errorf("wrote %q, showed %q", got, f.Details.To)
		}

		// Undoing shows both whole texts too.
		undo := answer[revertPreviewResult](r.changeRig, r.tool("revert_preview"), toolArgs{"ids": []string{"1"}})
		if g := fullOf(t, undo.Full, "1"); g.Details == nil || g.Details.To != old || g.Details.From != f.Details.To {
			t.Errorf("%+v", undo.Full)
		}
	})
}

func TestMCPIdentifyPreviewHidesNothing(t *testing.T) {
	r, videos, _ := newIdentifyRig(t, "https://img.example/a.jpg")
	putFile(t, videos, "Market Day.nfo", []byte("by hand"))
	putFile(t, videos, "Market Day-poster.png", []byte("png"))
	for _, force := range []bool{true, false} {
		p := answer[identifyKeptResult](r, identifyPreviewTool, toolArgs{"force": force, "poster": true})
		found := false
		for _, f := range p.Full {
			if f.NFO.Title == "" || f.Poster == nil {
				t.Errorf("%+v", f)
			}
			if f.NFO.Title == "Market Day" {
				found = true
				if !f.ReplacesNFO || f.Poster.Replaces != "yes" || f.NFO.Description == "" {
					t.Errorf("%+v", f)
				}
			}
		}
		if found != force || p.ReplacesNFO != btoi(force) {
			t.Errorf("force %v: found %v, %d replaced", force, found, p.ReplacesNFO)
		}
	}
}

// A poster that was not there when the preview was made is somebody's own.
func TestIdentifyPlanKeepsANewPoster(t *testing.T) {
	image := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte("\xff\xd8\xff\xe0new"))
	}))
	defer image.Close()
	for name, tc := range map[string]struct {
		before, after string
		kept          bool
	}{
		"added since":   {"", "mine", true},
		"changed since": {"old", "mine", true},
		"as it was":     {"old", "old", false},
	} {
		t.Run(name, func(t *testing.T) {
			videos, stored := planVideos(t, image.URL+"/a.jpg")
			poster := filepath.Join(videos, "Market Day-poster.png")
			if tc.before != "" {
				putFile(t, videos, "Market Day-poster.png", []byte(tc.before))
			}
			o := identifyOpts{dir: videos, src: sourceOpts{jsonFiles: []string{stored}}, force: true, poster: true, posterAllowPrivate: true, makePlan: true}
			res, err := identifyCore(t.Context(), &config.Config{}, o)
			if err != nil {
				t.Fatal(err)
			}
			putFile(t, videos, "Market Day-poster.png", []byte(tc.after))
			for range 2 {
				if _, err := identifyCore(t.Context(), &config.Config{}, identifyOpts{dir: videos, apply: true, planned: res.madePlan, posterAllowPrivate: true}); err != nil {
					t.Fatal(err)
				}
			}
			got, err := os.ReadFile(poster)
			if tc.kept != (err == nil && string(got) == "mine") {
				t.Errorf("poster: %q, %v", got, err)
			}
			if _, err := os.Stat(filepath.Join(videos, "Market Day.nfo")); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestShowHidden(t *testing.T) {
	for in, want := range map[string]string{
		"a\u202eb":                   "a[U+202E]b",
		"zero\u200bwidth":            "zero[U+200B]width",
		"tag\U000E0041":              "tag[U+E0041]",
		"a\u200fb\u2800c\u3164":      "a[U+200F]b[U+2800]c[U+3164]",
		`{"t":"\u001b[2J\u2028\b"}`:  `{"t":"[U+001B][2J[U+2028][U+0008]"}`,
		`{"p":"C:\\u001b\\b","n":1}`: `{"p":"C:\\u001b\\b","n":1}`,
		`{"t":"a\n\t\"\u003c❤️"}`:    `{"t":"a\n\t\"\u003c❤️"}`,
		`C:\files\u001b`:             `C:\files\u001b`,
		"سلام\u200cدنیا 👩\u200d🎤":    "سلام\u200cدنیا 👩\u200d🎤",
	} {
		if got := showHidden(in); got != want {
			t.Errorf("%q → %q", in, got)
		}
	}
	long := fullText(strings.Repeat("x", fullTextMax) + "END")
	if strings.Contains(long, "END") || !strings.HasSuffix(long, "[cut here: 10000 of 10003 characters are shown]") {
		t.Errorf("%q", long[fullTextMax:])
	}
}

func TestMCPPreviewShowsHiddenCharacters(t *testing.T) {
	onBothImportRigs(t, "", func(t *testing.T, r *importRig) {
		dir := t.TempDir()
		sc := shopScene("1", "Market Day")
		sc.Performers = []string{"Hester\u202e Prynne"}
		r.srv.add(srvScene{ID: 1, files: []srvFile{far("Market Day.mp4")}})
		c := r.config()
		c.OutDir = filepath.Dir(putStudio(t, dir, []models.Scene{sc}...))
		raw, bad := newChangeRig(t, c).call(r.tool("import_preview"), nil)
		if bad || !strings.Contains(raw, "Hester[U+202E] Prynne") || strings.Contains(raw, "\u202e") {
			t.Errorf("%s", raw)
		}
	})
}
