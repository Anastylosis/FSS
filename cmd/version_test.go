package cmd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/internal/selfupdate"
)

// The v-prefix handling is the reason this is worth pinning: the tags carry one
// and buildVersion may or may not, so a comparison on the raw strings reports an
// update on every run for a user who is already current.
func TestUpdateLines(t *testing.T) {
	cases := []struct {
		name    string
		current string
		latest  string
		want    string // substring the first line must contain
		wantURL bool
	}{
		{"same version, both prefixed", "v1.2.3", "v1.2.3", "latest version", false},
		{"same version, current unprefixed", "1.2.3", "v1.2.3", "latest version", false},
		{"same version, tag unprefixed", "v1.2.3", "1.2.3", "latest version", false},
		{"newer release available", "v1.2.3", "v1.3.0", "Update available: v1.2.3 → v1.3.0", true},
		{"dev build", "dev", "v1.3.0", "running dev build", false},
		{"dev build, prefixed", "vdev", "v1.3.0", "running dev build", false},

		// Not "up to date" and not a bogus update — see updateLines.
		{"empty tag", "v1.2.3", "", "Could not determine", false},
		{"whitespace tag", "v1.2.3", "   ", "Could not determine", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := updateLines(c.current, c.latest, "")
			if len(got) == 0 {
				t.Fatal("no output lines")
			}
			if !strings.Contains(got[0], c.want) {
				t.Errorf("first line = %q, want it to contain %q", got[0], c.want)
			}
			hasURL := false
			for _, l := range got {
				if strings.Contains(l, "releases/latest") {
					hasURL = true
				}
			}
			if hasURL != c.wantURL {
				t.Errorf("release URL present = %v, want %v (lines: %q)", hasURL, c.wantURL, got)
			}
		})
	}
}

// A user who is up to date must not be told to go somewhere, and a user who is
// behind must be given the link. Stated separately from the table because it is
// the property that matters rather than the wording.
func TestUpdateLinesOnlyLinksWhenBehind(t *testing.T) {
	if lines := updateLines("v2.0.0", "v2.0.0", ""); len(lines) != 1 {
		t.Errorf("an up-to-date build printed %d lines, want 1: %q", len(lines), lines)
	}
	if lines := updateLines("v1.0.0", "v2.0.0", ""); len(lines) != 2 {
		t.Errorf("a stale build printed %d lines, want 2 (notice + link): %q", len(lines), lines)
	}
}

// The annotation is what the maintainer wanted said about the release that the
// commit list cannot say on its own, so it has to survive into the output — and
// the link has to stay last, after it rather than buried above it.
func TestUpdateLinesShowsAnnotation(t *testing.T) {
	lines := updateLines("v1.0.0", "v2.0.0", "maintenance only\n\nno scraper changes")
	joined := strings.Join(lines, "\n")

	for _, want := range []string{"maintenance only", "no scraper changes"} {
		if !strings.Contains(joined, want) {
			t.Errorf("output missing %q:\n%s", want, joined)
		}
	}
	if !strings.Contains(lines[0], "Update available") {
		t.Errorf("first line = %q, want the update notice", lines[0])
	}
	if !strings.Contains(lines[len(lines)-1], "releases/latest") {
		t.Errorf("last line = %q, want the release link", lines[len(lines)-1])
	}
}

// A release with no annotation must look exactly as it did before the feature
// existed — no stray blank lines padding the notice.
func TestUpdateLinesWithoutAnnotationIsUnpadded(t *testing.T) {
	if lines := updateLines("v1.0.0", "v2.0.0", ""); len(lines) != 2 {
		t.Errorf("an un-annotated release printed %d lines, want 2: %q", len(lines), lines)
	}
	if lines := updateLines("dev", "v2.0.0", ""); len(lines) != 1 {
		t.Errorf("an un-annotated release printed %d lines on a dev build, want 1: %q", len(lines), lines)
	}
}

// Re-printing the annotation on every `fss version` for someone already running
// that release is noise, not news.
func TestUpdateLinesHidesAnnotationWhenCurrent(t *testing.T) {
	lines := updateLines("v2.0.0", "v2.0.0", "maintenance only")
	if joined := strings.Join(lines, "\n"); strings.Contains(joined, "maintenance only") {
		t.Errorf("annotation shown to a user already on that release:\n%s", joined)
	}
}

// The annotation is only reachable because the release payload is decoded with
// a `body` field — a rename or a dropped tag there would silently stop the
// callout from ever appearing, with every releaseNote unit test still green.
func TestLatestReleaseDecodesAnnotatedBody(t *testing.T) {
	payload := `{
		"tag_name": "v1.29.0",
		"body": "> **maintenance only, no new scrapers**\n>\n> Existing scrapers are unaffected.\n\n## Changes\n\n- fix a thing\n"
	}`

	var rel latestRelease
	if err := json.Unmarshal([]byte(payload), &rel); err != nil {
		t.Fatalf("decoding release payload: %v", err)
	}
	if rel.TagName != "v1.29.0" {
		t.Errorf("TagName = %q, want v1.29.0", rel.TagName)
	}

	lines := updateLines("v1.28.1", rel.TagName, releaseNote(rel.Body))
	joined := strings.Join(lines, "\n")
	for _, want := range []string{
		"Update available: v1.28.1 → v1.29.0",
		"  maintenance only, no new scrapers",
		"  Existing scrapers are unaffected.",
		"https://github.com/Anastylosis/FSS/releases/latest",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("output missing %q:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "## Changes") || strings.Contains(joined, "fix a thing") {
		t.Errorf("commit list leaked into the annotation block:\n%s", joined)
	}
}

func TestReleaseNote(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{
			name: "subject and body",
			body: "> **maintenance only**\n>\n> Existing scrapers are unaffected.\n\n## Changes\n\n- fix a thing\n",
			want: "maintenance only\n\nExisting scrapers are unaffected.",
		},
		{
			name: "subject alone",
			body: "> **maintenance only**\n\n## Changes\n",
			want: "maintenance only",
		},
		// A lightweight tag: release.yml emits an empty note, so the body
		// opens straight onto the generated notes.
		{"lightweight tag", "\n\n## Changes\n\n- fix a thing\n", ""},
		{"empty body", "", ""},

		// GitHub's generated notes quote commit bodies. Only the callout at
		// the very top is the annotation.
		{
			name: "quote further down is not the annotation",
			body: "## Changes\n\n- fix a thing\n\n> quoted from a commit message\n",
			want: "",
		},
		// CRLF is what the API returns in practice.
		{"crlf", "> **maintenance only**\r\n\r\n## Changes\r\n", "maintenance only"},

		// Trailing `>` lines would otherwise render as blank padding.
		{"trailing empty quote lines", "> **note**\n>\n>\n\n## Changes\n", "note"},

		// Printed verbatim to a terminal, so escape sequences must not survive.
		{"control characters stripped", "> **red\x1b[31m alert**\n", "red[31m alert"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := releaseNote(c.body); got != c.want {
				t.Errorf("releaseNote() = %q, want %q", got, c.want)
			}
		})
	}
}

// A build that stamps no channel must print exactly what it printed before the
// field existed — every release up to v1.31.0 is such a build.
func TestVersionLine(t *testing.T) {
	cases := []struct {
		name                           string
		version, commit, date, channel string
		want                           string
	}{
		{"unstamped", "v1.31.0", "abc1234", "2026-09-11", "", "v1.31.0 (abc1234, 2026-09-11)"},
		{"blank channel", "v1.31.0", "abc1234", "2026-09-11", "  ", "v1.31.0 (abc1234, 2026-09-11)"},
		{"stamped", "v1.31.0", "abc1234", "2026-09-11", "deb", "v1.31.0 (abc1234, 2026-09-11, deb)"},
		{"dev", "dev", "none", "unknown", "", "dev (none, unknown)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := versionLine(c.version, c.commit, c.date, c.channel); got != c.want {
				t.Errorf("versionLine = %q, want %q", got, c.want)
			}
		})
	}
}

func TestSetVersionStampsTheChannel(t *testing.T) {
	prev := []string{buildVersion, buildCommit, buildDate, buildChannel, rootCmd.Version}
	t.Cleanup(func() {
		buildVersion, buildCommit, buildDate, buildChannel = prev[0], prev[1], prev[2], prev[3]
		rootCmd.Version = prev[4]
	})

	SetVersion("v1.31.0", "abc1234", "2026-09-11", "aur")
	if buildChannel != "aur" {
		t.Errorf("buildChannel = %q, want aur", buildChannel)
	}
	if rootCmd.Version != "v1.31.0 (abc1234, 2026-09-11, aur)" {
		t.Errorf("--version prints %q", rootCmd.Version)
	}
}

func TestUpdateLinesNewerBuildThanRelease(t *testing.T) {
	lines := updateLines("v1.35.0-dev", "v1.34.0", "")
	if len(lines) != 1 || !strings.Contains(lines[0], "newer build") {
		t.Errorf("got %v", lines)
	}
}

func TestCheckDowngrade(t *testing.T) {
	if err := checkDowngrade("v1.32.0", "v1.31.0", false); err == nil || !strings.Contains(err.Error(), "--allow-downgrade") {
		t.Errorf("downgrade not refused: %v", err)
	}
	if err := checkDowngrade("v1.32.0", "v1.31.0", true); err != nil {
		t.Errorf("allowed downgrade refused: %v", err)
	}
	if err := checkDowngrade("v1.31.0", "v1.32.0", false); err != nil {
		t.Errorf("upgrade refused: %v", err)
	}
}

func TestIsSystemPackageOnlyWhenPackageManagerOwnsTheCopy(t *testing.T) {
	linux := runtime.GOOS != "windows"
	cases := []struct {
		name string
		env  selfupdate.Env
		want bool
	}{
		{"deb in /usr/bin", selfupdate.Env{Path: "/usr/bin/fss", Channel: "deb"}, linux},
		{"rpm in /usr/bin", selfupdate.Env{Path: "/usr/bin/fss", Channel: "rpm"}, linux},
		{"deb copied to ~/bin updates in place", selfupdate.Env{Path: "/home/u/bin/fss", Channel: "deb"}, false},
		{"rpm copied to ~/bin updates in place", selfupdate.Env{Path: "/home/u/bin/fss", Channel: "rpm"}, false},
		{"homebrew", selfupdate.Env{Path: "/opt/homebrew/Cellar/fss/1/bin/fss", Channel: "release"}, false},
		{"scoop", selfupdate.Env{Path: `C:\s\apps\fss\current\fss.exe`, Channel: "release", FileExists: func(string) bool { return true }}, false},
	}
	for _, c := range cases {
		if got := isSystemPackage(selfupdate.Detect(c.env)); got != c.want {
			t.Errorf("%s: isSystemPackage = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestPickRelease(t *testing.T) {
	rel := func(tag string, draft, pre bool) listedRelease {
		return listedRelease{latestRelease: latestRelease{TagName: tag}, Draft: draft, Prerelease: pre}
	}
	tests := []struct {
		name string
		list []listedRelease
		want string
	}{
		{"empty", nil, ""},
		{"only gui", []listedRelease{rel("gui/v1.0.0", false, false)}, ""},
		{"only draft and prerelease", []listedRelease{rel("v2.0.0", true, false), rel("v2.1.0-rc1", false, true)}, ""},
		{"mixed, unsorted", []listedRelease{
			rel("gui/v9.9.9", false, false),
			rel("v9.0.0-rc1", false, true),
			rel("v1.9.0", false, false),
			rel("v8.0.0", true, false),
			rel("v1.10.0", false, false),
			rel("v1.2.0", false, false),
		}, "v1.10.0"},
		{"unparseable tag skipped", []listedRelease{rel("v1.0.0", false, false), rel("vNEXT", false, false)}, "v1.0.0"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := pickRelease(tc.list).TagName; got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFetchLatestReleaseHTTP(t *testing.T) {
	var gotQuery string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		_, _ = w.Write([]byte(`[
			{"tag_name":"gui/v9.9.9","draft":false,"prerelease":false},
			{"tag_name":"v9.0.0-rc1","draft":false,"prerelease":true},
			{"tag_name":"v7.0.0","draft":true,"prerelease":false},
			{"tag_name":"v1.3.0","draft":false,"prerelease":false},
			{"tag_name":"v1.4.0","body":"> note\n","draft":false,"prerelease":false,"assets":[{"name":"a"}]},
			{"tag_name":"v1.1.0","draft":false,"prerelease":false}
		]`))
	}))
	defer ts.Close()
	prev := releasesURL
	t.Cleanup(func() { releasesURL = prev })
	releasesURL = ts.URL + "/releases?per_page=30"

	got, err := fetchLatestReleaseHTTP(context.Background())
	if err != nil || got.TagName != "v1.4.0" || got.Body != "> note\n" || len(got.Assets) != 1 {
		t.Fatalf("got %+v, %v; want v1.4.0 with body and assets", got, err)
	}
	if gotQuery != "per_page=30" {
		t.Errorf("query = %q", gotQuery)
	}

	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`[]`)) }))
	defer empty.Close()
	releasesURL = empty.URL
	got, err = fetchLatestReleaseHTTP(context.Background())
	if err != nil || got.TagName != "" {
		t.Fatalf("empty list: got %+v, %v", got, err)
	}
	if lines := updateLines("v1.0.0", got.TagName, ""); len(lines) != 1 || lines[0] != "Could not determine the latest release." {
		t.Errorf("empty list should read as no release found: %v", lines)
	}
}
