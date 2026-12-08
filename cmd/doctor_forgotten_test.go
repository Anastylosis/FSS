package cmd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/output"
)

func storeContents(t *testing.T, db, out string) (doctorCheck, string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // keeps the network check off the wire
	var sb strings.Builder
	res := doctorCore(ctx, &config.Config{OutDir: out, DB: &db}, doctorOpts{w: &sb})
	for _, c := range res.Checks {
		if c.Name == "store contents" {
			return c, sb.String()
		}
	}
	t.Fatal("no store contents check")
	return doctorCheck{}, ""
}

// forgottenSetup seeds a database, exports both studios to out_dir and forgets
// the target without --files, which leaves its JSON file behind.
func forgottenSetup(t *testing.T) (db, out string) {
	t.Helper()
	forgetEnv(t)
	db = filepath.Join(t.TempDir(), "fss.db")
	out = t.TempDir()
	seedForgetDB(t, db)
	exportsFor(t, db, out, targetURL, keeperURL)
	if _, err := forgetCore(context.Background(), nil, forgetOpts{urls: []string{targetURL}, db: &db, outDir: out, apply: true}); err != nil {
		t.Fatal(err)
	}
	return db, out
}

func TestDoctorNotesAFileForgetLeftBehind(t *testing.T) {
	db, out := forgottenSetup(t)
	c, text := storeContents(t, db, out)
	file := output.Slugify(targetURL) + ".json"
	if !c.OK {
		t.Errorf("a forgotten studio's file failed the check: %+v", c)
	}
	want := targetURL + ": forgotten on 2026-01-02; its file " + file + " was left in " + out + " when the studio was removed and may hold scenes that are not in the removal backup; run `fss import` on it to bring the studio back, or delete it if you no longer need it"
	if len(c.Notes) != 1 || c.Notes[0] != want {
		t.Errorf("notes = %q\nwant     %q", c.Notes, want)
	}
	if !strings.Contains(c.Detail, want) || strings.Contains(c.Detail, "only in JSON") || !strings.Contains(text, "store contents         ok") {
		t.Errorf("detail:\n%s\ntext:\n%s", c.Detail, text)
	}
}

// The note outlives the trash: it does not come from the manifests.
func TestDoctorKeepsTheNoteWhenTheTrashIsGone(t *testing.T) {
	db, out := forgottenSetup(t)
	if err := os.RemoveAll(forgetTrashRoot()); err != nil {
		t.Fatal(err)
	}
	if c, _ := storeContents(t, db, out); !c.OK || len(c.Notes) != 1 {
		t.Errorf("%+v", c)
	}
}

// A studio that was never forgotten still fails as before.
func TestDoctorStillFailsAnUnforgottenFileOnlyInJSON(t *testing.T) {
	db, out := forgottenSetup(t)
	writeInventoryFile(t, out, "stranger.json", "https://stranger.example/s", 2)
	c, _ := storeContents(t, db, out)
	if c.OK || len(c.Notes) != 1 || !strings.Contains(c.Detail, "only in JSON (1)") || !strings.Contains(c.Detail, "https://stranger.example/s") {
		t.Errorf("%+v", c)
	}
}

func TestDoctorClearsTheNoteOnceTheStudioIsBack(t *testing.T) {
	for _, how := range []string{"restore", "scrape", "import"} {
		t.Run(how, func(t *testing.T) {
			var db, out string
			if how == "scrape" {
				var url string
				db, out, url = scrapedForgottenSetup(t)
				scrapeInto(t, db, out, url)
			} else {
				db, out = forgottenSetup(t)
			}
			switch how {
			case "restore":
				if _, err := doRestore(t, forgetOpts{db: &db}); err != nil {
					t.Fatal(err)
				}
			case "import":
				if _, err := runGolden(t, "import", "--db="+db, filepath.Join(out, output.Slugify(targetURL)+".json")); err != nil {
					t.Fatal(err)
				}
			}
			s, err := store.NewSQLite(db)
			if err != nil {
				t.Fatal(err)
			}
			m, err := s.Forgotten()
			_ = s.Close()
			if err != nil || len(m) != 0 {
				t.Errorf("record after %s: %v, %v", how, m, err)
			}
			if c, _ := storeContents(t, db, out); len(c.Notes) != 0 || strings.Contains(c.Detail, "forgotten") {
				t.Errorf("%+v", c)
			}
		})
	}
}

// A restore that fails and is undone leaves the studio as forgotten as it was.
func TestForgetFailedRestoreKeepsTheForgottenDate(t *testing.T) {
	db, out := forgottenSetup(t)
	jf := trashStudioJSON(forgetTrashRoot(), targetURL)
	if err := os.WriteFile(jf, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := doRestore(t, forgetOpts{db: &db}); err == nil {
		t.Fatal("restore of a broken file succeeded")
	}
	if c, _ := storeContents(t, db, out); !c.OK || len(c.Notes) != 1 || !strings.Contains(c.Notes[0], "forgotten on 2026-01-02") {
		t.Errorf("%+v", c)
	}
}

func TestDoctorForgottenOutputIsPinned(t *testing.T) {
	db, out := forgottenSetup(t)
	c, _ := storeContents(t, db, out)
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "doctor_forgotten.json.golden", normalizeOut(string(b)+"\n", out))
	checkGolden(t, "doctor_forgotten.text.golden", normalizeOut(c.Detail+"\n", out))
}

// Nothing forgotten: no notes field in the JSON and the detail is as before.
func TestDoctorWithoutForgottenStudiosIsUnchanged(t *testing.T) {
	forgetEnv(t)
	db := filepath.Join(t.TempDir(), "fss.db")
	out := t.TempDir()
	seedForgetDB(t, db)
	exportsFor(t, db, out, targetURL, keeperURL)
	c, _ := storeContents(t, db, out)
	b, _ := json.Marshal(c)
	if !c.OK || strings.Contains(string(b), "notes") || !strings.HasSuffix(c.Detail, "— in sync") {
		t.Errorf("%s", b)
	}
}

// scrapedForgottenSetup scrapes a studio into a database through the real
// scrape path, which exports its JSON to out, then forgets it without --files.
func scrapedForgottenSetup(t *testing.T) (db, out, url string) {
	t.Helper()
	forgetEnv(t)
	db = filepath.Join(t.TempDir(), "fss.db")
	out = t.TempDir()
	url = pkgbFast
	scrapeInto(t, db, out, url)
	if _, err := forgetCore(context.Background(), nil, forgetOpts{urls: []string{url}, db: &db, outDir: out, apply: true}); err != nil {
		t.Fatal(err)
	}
	return db, out, url
}

// scrapeInto runs fss scrape of url into the database db, or with db empty
// (--db=) into the JSON files in out.
func scrapeInto(t *testing.T, db, out, url string) {
	t.Helper()
	o, _ := pkgbOpts(t, out, url)
	o.db = &db
	if _, err := scrapeCore(context.Background(), &config.Config{Output: "json", OutDir: out}, o); err != nil {
		t.Fatal(err)
	}
}

// Finding 2: a file the forget did not leave, or one rewritten since, is not
// covered by the note.
func TestDoctorNotesOnlyTheFilesTheForgetLeft(t *testing.T) {
	t.Run("left as it was", func(t *testing.T) {
		db, out, _ := scrapedForgottenSetup(t)
		if c, _ := storeContents(t, db, out); !c.OK || len(c.Notes) != 1 {
			t.Errorf("%+v", c)
		}
	})
	t.Run("rewritten by a flat scrape", func(t *testing.T) {
		db, out, url := scrapedForgottenSetup(t)
		scrapeInto(t, "", out, url)
		c, _ := storeContents(t, db, out)
		if c.OK || len(c.Notes) != 0 || !strings.Contains(c.Detail, "only in JSON (1)") || !strings.Contains(c.Detail, store.KeyFor(url).String()) {
			t.Errorf("%+v", c)
		}
	})
	t.Run("a second file", func(t *testing.T) {
		db, out, url := scrapedForgottenSetup(t)
		writeInventoryFile(t, out, "second.json", url, 2)
		c, _ := storeContents(t, db, out)
		if c.OK || len(c.Notes) != 0 || !strings.Contains(c.Detail, "only in JSON (1)") {
			t.Errorf("%+v", c)
		}
	})
}

// Several files left by the forget make one note, in the plural.
func TestDoctorNotesSeveralFilesInOneNote(t *testing.T) {
	forgetEnv(t)
	db := filepath.Join(t.TempDir(), "fss.db")
	out := t.TempDir()
	seedForgetDB(t, db)
	exportsFor(t, db, out, targetURL, keeperURL)
	file := output.Slugify(targetURL) + ".json"
	data, err := os.ReadFile(filepath.Join(out, file))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, "copy.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := forgetCore(context.Background(), nil, forgetOpts{urls: []string{targetURL}, db: &db, outDir: out, apply: true}); err != nil {
		t.Fatal(err)
	}
	c, _ := storeContents(t, db, out)
	want := targetURL + ": forgotten on 2026-01-02; its files copy.json, " + file + " were left in " + out + " when the studio was removed and may hold scenes that are not in the removal backup; run `fss import` on them to bring the studio back, or delete them if you no longer need them"
	if !c.OK || len(c.Notes) != 1 || c.Notes[0] != want {
		t.Errorf("notes = %q\nwant     %q", c.Notes, want)
	}
}

// With --files the exports go into the trash, so the record names no file and
// one written back by hand fails the check.
func TestDoctorFailsAFileBackAfterAForgetWithFiles(t *testing.T) {
	forgetEnv(t)
	db := filepath.Join(t.TempDir(), "fss.db")
	out := t.TempDir()
	seedForgetDB(t, db)
	exportsFor(t, db, out, targetURL, keeperURL)
	file := filepath.Join(out, output.Slugify(targetURL)+".json")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := forgetCore(context.Background(), nil, forgetOpts{urls: []string{targetURL}, db: &db, outDir: out, files: true, apply: true}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if c, _ := storeContents(t, db, out); c.OK || len(c.Notes) != 0 {
		t.Errorf("%+v", c)
	}
}
