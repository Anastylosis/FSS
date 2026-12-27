package all

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/creatoractivity"
	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/scraper"
)

func directories(t *testing.T) []scraper.CreatorDirectory {
	t.Helper()
	var out []scraper.CreatorDirectory
	for _, s := range scraper.All() {
		if d, ok := s.(scraper.CreatorDirectory); ok {
			out = append(out, d)
		}
	}
	if len(out) == 0 {
		t.Fatal("no registered scraper implements scraper.CreatorDirectory")
	}
	return out
}

// rootForms spells a directory's root URL the ways an operator types it, from
// the host of its first pattern.
func rootForms(t *testing.T, d scraper.CreatorDirectory) []string {
	t.Helper()
	pats := d.Patterns()
	if len(pats) == 0 {
		t.Fatalf("%s: no patterns to take the host from", d.ID())
	}
	host, _, _ := strings.Cut(schemeRe.ReplaceAllString(pats[0], ""), "/")
	host = strings.TrimPrefix(host, "www.")
	return []string{
		"https://" + host, "https://" + host + "/", "http://" + host + "/",
		"https://www." + host, "https://www." + host + "/", host,
	}
}

// The root URL is claimed only through MatchesRootURL, so ForURL, check and
// detect answer for it exactly as they would without the directory.
func TestDirectoryRootIsNotAStudio(t *testing.T) {
	dirs := directories(t)
	for _, d := range dirs {
		for _, root := range rootForms(t, d) {
			if !d.MatchesRootURL(root) {
				t.Errorf("%s: MatchesRootURL(%q) = false", d.ID(), root)
			}
			for _, s := range scraper.All() {
				if s.MatchesURL(root) {
					t.Errorf("%s: root URL %q is claimed by %s's MatchesURL", d.ID(), root, s.ID())
				}
			}
			for _, other := range dirs {
				if other.ID() != d.ID() && other.MatchesRootURL(root) {
					t.Errorf("%s: root URL %q is also claimed by %s", d.ID(), root, other.ID())
				}
			}
			if got, err := scraper.DirectoryForURL(root); err != nil || got.ID() != d.ID() {
				t.Errorf("DirectoryForURL(%q) = %v, %v; want %s", root, got, err, d.ID())
			}
		}
	}
}

// Every creator URL a directory emits is one its own scraper accepts, and
// ForURL resolves to that scraper, so the per-studio pipeline takes it as is.
// The fixture is a replay directory at <scraper>/testdata/directory.
func TestDirectoryEmitsURLsItsScraperAccepts(t *testing.T) {
	for _, d := range directories(t) {
		t.Run(d.ID(), func(t *testing.T) {
			dir := filepath.Join("..", d.ID(), "testdata", "directory")
			if _, err := os.Stat(dir); err != nil {
				t.Fatalf("no offline fixture for %s's creator directory: %v", d.ID(), err)
			}
			httpx.ReplayFixtures(t, dir)
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			ch, err := d.ListCreators(ctx, scraper.DirectoryOpts{})
			if err != nil {
				t.Fatal(err)
			}
			var n int
			for r := range ch {
				if r.Err != nil {
					t.Errorf("error result: %v", r.Err)
					continue
				}
				n++
				if !d.MatchesURL(r.URL) {
					t.Errorf("emitted %q, which its own MatchesURL rejects", r.URL)
				}
				if d.MatchesRootURL(r.URL) {
					t.Errorf("emitted %q, which is also its root URL", r.URL)
				}
				if s, err := scraper.ForURL(r.URL); err != nil || s.ID() != d.ID() {
					t.Errorf("ForURL(%q) = %v, %v; want %s", r.URL, s, err, d.ID())
				}
			}
			if n == 0 {
				t.Error("the fixture yielded no creators")
			}
		})
	}
}

// spellings writes u the trivially different ways a store may already hold
// it: www. or not, http or https, with or without a trailing slash.
func spellings(t *testing.T, u string) []string {
	t.Helper()
	p, err := url.Parse(u)
	if err != nil {
		t.Fatalf("emitted %q, which does not parse: %v", u, err)
	}
	// The path is kept byte for byte: re-escaping it is not a trivial change.
	_, rest, _ := strings.Cut(u, "://"+p.Host)
	rest = strings.TrimSuffix(rest, "/")
	var out []string
	for _, scheme := range []string{"https", "http"} {
		for _, host := range []string{strings.TrimPrefix(p.Host, "www."), "www." + strings.TrimPrefix(p.Host, "www.")} {
			for _, path := range []string{rest, rest + "/"} {
				out = append(out, scheme+"://"+host+path)
			}
		}
	}
	return out
}

// A marketplace run compares a listed creator with the stored studios through
// StudioIdentity, so every directory has one: it names every creator its
// fixture lists, tells them apart, and ignores the trivial spellings.
func TestDirectoryStudioIdentity(t *testing.T) {
	type identifier interface{ StudioIdentity(string) string }
	for _, d := range directories(t) {
		t.Run(d.ID(), func(t *testing.T) {
			idf, ok := d.(identifier)
			if !ok {
				t.Fatalf("%s lists creators but has no StudioIdentity, so a studio stored under another spelling gets a second row", d.ID())
			}
			httpx.ReplayFixtures(t, filepath.Join("..", d.ID(), "testdata", "directory"))
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			ch, err := d.ListCreators(ctx, scraper.DirectoryOpts{})
			if err != nil {
				t.Fatal(err)
			}
			owner := map[string]string{}
			for r := range ch {
				if r.Err != nil {
					t.Errorf("error result: %v", r.Err)
					continue
				}
				id := idf.StudioIdentity(r.URL)
				if id == "" {
					t.Errorf("StudioIdentity(%q) is empty", r.URL)
					continue
				}
				if prev, dup := owner[id]; dup {
					t.Errorf("%q and %q share the identity %q", prev, r.URL, id)
				}
				owner[id] = r.URL
				for _, v := range spellings(t, r.URL) {
					if got := idf.StudioIdentity(v); got != id {
						t.Errorf("StudioIdentity(%q) = %q, want %q as for %q", v, got, id, r.URL)
					}
				}
			}
			if len(owner) == 0 {
				t.Error("the fixture yielded no creators")
			}
		})
	}
}

// Which directories offer an activity source for the refresh shortcut. Adding
// one is a deliberate act: it needs the evidence CONTRIBUTING.md § 4g asks for.
func TestCreatorActivityListers(t *testing.T) {
	var got []string
	for _, d := range directories(t) {
		if _, ok := d.(creatoractivity.Lister); ok {
			got = append(got, d.ID())
		}
	}
	if want := []string{"yourvids"}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("creatoractivity.Lister implemented by %v, want %v", got, want)
	}
}
