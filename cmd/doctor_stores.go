package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/output"
)

// The store diff exists for one failure mode, and it is the one the coming
// SQLite default creates: a studio that lives only as JSON in out_dir is
// invisible to `stash import` and `identify` the moment the database becomes
// the source those commands read. Nothing is lost — the file is still on disk —
// but the catalogue silently reads as empty, and "the upgrade ate my library"
// is the obvious conclusion. Reporting it by name, before the switch, turns
// that into a one-line fix.
//
// Deliberately read-only. `fss import` is opt-in and stays that way; doctor
// says what is missing and names the command, it does not move anyone's data.

// studioInventory is a studio URL -> live scene count for one store.
type studioInventory map[string]int

// flatInventory reads every studio file in dir and counts the live scenes in
// it. The database side counts live scenes only, so the header's SceneCount
// (which includes soft-deleted ones) would never match after a --refresh.
//
// A file that cannot be read or parsed is reported rather than skipped — a
// corrupt studio file is exactly the kind of thing doctor should surface, and
// counting it as "absent" would send the operator to `fss import`, which would
// not fix it.
func flatInventory(dir string) (studioInventory, []string, error) {
	inv, broken, _, err := scanFlat(dir)
	return inv, broken, err
}

// scanFlat is flatInventory plus the file names each studio's inventory came from.
func scanFlat(dir string) (studioInventory, []string, map[string][]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, nil, err
	}

	inv := studioInventory{}
	names := map[string][]string{}
	var broken []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		// fss writes other JSON into out_dir; only studio files carry a
		// studioUrl, so the probe below is also the filter.
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			broken = append(broken, e.Name())
			continue
		}
		var probe struct {
			StudioURL string `json:"studioUrl"`
			Scenes    []struct {
				DeletedAt *time.Time `json:"deletedAt"`
			} `json:"scenes"`
		}
		if err := json.Unmarshal(data, &probe); err != nil {
			broken = append(broken, e.Name())
			continue
		}
		if probe.StudioURL == "" {
			continue // not a studio file
		}
		// Canonicalise both sides or a studio saved under an http:// or www.
		// spelling reads as missing from a database that stores it canonically.
		live := 0
		for _, sc := range probe.Scenes {
			if sc.DeletedAt == nil {
				live++
			}
		}
		url := output.CanonicalStudioURL(probe.StudioURL)
		inv[url] += live
		names[url] = append(names[url], e.Name())
	}
	sort.Strings(broken)
	return inv, broken, names, nil
}

// dbInventory reads live scene counts per studio from the database.
func dbInventory(db *store.SQLite) (studioInventory, error) {
	counts, err := db.SceneCounts()
	if err != nil {
		return nil, err
	}
	inv := studioInventory{}
	for url, n := range counts {
		inv[output.CanonicalStudioURL(url)] += n
	}
	return inv, nil
}

// storeDiff is what the two inventories disagree about.
type storeDiff struct {
	OnlyInFlat []string // studios that `fss import` would bring across
	OnlyInDB   []string // studios whose JSON is gone; usually fine, sometimes not
	Differing  []string // in both, but the scene counts do not match
	// Forgotten: studios fss forget removed from the database whose JSON file
	// is still in out_dir. Not a failure: the file is only left over.
	Forgotten []forgottenFile
	flat, db  studioInventory
}

type forgottenFile struct {
	URL   string
	At    time.Time
	Files []string
}

func (f forgottenFile) note(dir string) string {
	what, were, it := "its file "+f.Files[0], "was", "it"
	if len(f.Files) > 1 {
		what, were, it = "its files "+strings.Join(f.Files, ", "), "were", "them"
	}
	return fmt.Sprintf("%s: forgotten on %s; %s %s left in %s when the studio was removed and may hold scenes that are not in the removal backup; run `fss import` on %s to bring the studio back, or delete %s if you no longer need %s",
		f.URL, f.At.UTC().Format("2006-01-02"), what, were, dir, it, it, it)
}

// noteForgotten moves out of the failing list the only-in-JSON studios that
// fss forget removed from the database and whose every file in dir is one the
// forget recorded leaving, unchanged since. A file written or rewritten after
// the forget keeps its studio failing.
func (d *storeDiff) noteForgotten(forgotten map[string]store.ForgottenRecord, files map[string][]string, dir string) {
	var left []string
	for _, u := range d.OnlyInFlat {
		rec, ok := forgotten[u]
		if !ok || !leftByForget(rec, files[u], dir) {
			left = append(left, u)
			continue
		}
		d.Forgotten = append(d.Forgotten, forgottenFile{URL: u, At: rec.At, Files: files[u]})
	}
	d.OnlyInFlat = left
}

func leftByForget(rec store.ForgottenRecord, names []string, dir string) bool {
	if len(names) == 0 {
		return false
	}
	recorded := map[string]string{}
	for _, f := range rec.Files {
		recorded[f.Name] = f.SHA256
	}
	for _, name := range names {
		want, ok := recorded[name]
		if !ok {
			return false
		}
		if sum, err := fileSHA256(filepath.Join(dir, name)); err != nil || sum != want {
			return false
		}
	}
	return true
}

func diffStores(flat, db studioInventory) storeDiff {
	d := storeDiff{flat: flat, db: db}
	for url, n := range flat {
		switch dn, ok := db[url]; {
		case !ok && n == 0:
			// Every scene soft-deleted: the database holds no live rows to match.
		case !ok:
			d.OnlyInFlat = append(d.OnlyInFlat, url)
		case dn != n:
			d.Differing = append(d.Differing, url)
		}
	}
	for url := range db {
		if _, ok := flat[url]; !ok {
			d.OnlyInDB = append(d.OnlyInDB, url)
		}
	}
	sort.Strings(d.OnlyInFlat)
	sort.Strings(d.OnlyInDB)
	sort.Strings(d.Differing)
	return d
}

func (d storeDiff) inSync() bool {
	return len(d.OnlyInFlat) == 0 && len(d.Differing) == 0
}

// summarize renders the diff for doctor's one-line detail plus, when there is
// something to act on, an indented list. Studios are named rather than counted:
// "14 studios are missing" tells an operator they have a problem, not which
// one, and the URL is what `fss import` is pointed at.
func (d storeDiff) summarize(w *strings.Builder, maxList int, dir string) {
	list := func(label string, urls []string, remedy string) {
		if len(urls) == 0 {
			return
		}
		fmt.Fprintf(w, "\n    %s (%d):", label, len(urls))
		shown := urls
		if len(shown) > maxList {
			shown = shown[:maxList]
		}
		for _, u := range shown {
			fmt.Fprintf(w, "\n      %s", u)
		}
		if len(urls) > len(shown) {
			fmt.Fprintf(w, "\n      … and %d more", len(urls)-len(shown))
		}
		if remedy != "" {
			fmt.Fprintf(w, "\n      %s", remedy)
		}
	}

	if len(d.Forgotten) > 0 {
		fmt.Fprintf(w, "\n    forgotten, file left in %s (%d):", dir, len(d.Forgotten))
		for i, f := range d.Forgotten {
			if i == maxList {
				fmt.Fprintf(w, "\n      … and %d more", len(d.Forgotten)-i)
				break
			}
			fmt.Fprintf(w, "\n      %s", f.note(dir))
		}
	}
	list("only in JSON", d.OnlyInFlat, "run `fss import` to bring these into the database")
	list("scene counts differ", d.Differing, "re-run `fss import` for these, or `fss import --dry-run` to see what would change")
	// Not a problem by itself: exporting or deleting a JSON file after
	// importing is a normal thing to do. Reported so the picture is complete.
	list("only in the database", d.OnlyInDB, "")
}
