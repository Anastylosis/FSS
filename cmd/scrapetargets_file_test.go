package cmd

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func TestReadTargetsFile(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"plain", "https://a.example/x\nhttps://b.example/y\n", []string{"https://a.example/x", "https://b.example/y"}},
		{"crlf and bom", "\xef\xbb\xbfhttps://a.example/x\r\n\r\nb.example\r\n", []string{"https://a.example/x", "b.example"}},
		{"comments and blanks", "# mine\n\n  # indented comment\nhttps://a.example/x\n\t\n", []string{"https://a.example/x"}},
		{"hash inside a url is kept", "https://a.example/x#top\n", []string{"https://a.example/x#top"}},
		{"no trailing newline", "https://a.example/x", []string{"https://a.example/x"}},
		{"empty", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := readTargetsFile(write(tc.name, tc.body))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
	if _, err := readTargetsFile(filepath.Join(dir, "missing")); err == nil {
		t.Error("a missing file must be an error")
	}
}

// A list read from a file goes through the same normalisation and
// de-duplication as positional URLs, so the run is the one the golden pins.
func TestScrapeTargetsFromMatchesPositional(t *testing.T) {
	const url = "https://example.com/golden-scrape"
	goldenScrapeOnce.Do(func() {
		scraper.Register(&urlStampScraper{id: "goldenscrape", matchURL: url, stampURL: url, sceneID: "1", siteID: "goldensite"})
	})
	list := filepath.Join(t.TempDir(), "targets.txt")
	if err := os.WriteFile(list, []byte("# studios\n\nexample.com/golden-scrape\r\n"+url+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	out, err := runGolden(t, "scrape", "--delay", "0", "--db=", "--creators-dir", t.TempDir(), "--out-dir", dir,
		"--format", "json", "--output", "json", "--targets-from", list, url)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "scrape.json.golden", normalizeOut(out, dir))

	dir = t.TempDir()
	out, err = runGolden(t, "scrape", "--delay", "0", "--db=", "--creators-dir", t.TempDir(), "--out-dir", dir,
		"--format", "json", "--output", "json", "--targets-from", list)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "scrape.json.golden", normalizeOut(out, dir))
}

func TestGoldenScrapeTargetsFromUnreadable(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope.txt")
	out, err := runGolden(t, "scrape", "--db=", "--format", "json", "--targets-from", missing)
	if err == nil {
		t.Fatal("an unreadable list must fail")
	}
	checkGolden(t, "scrape_targets_from_missing.json.golden", normalizeOut(out, filepath.Dir(missing)))
}
