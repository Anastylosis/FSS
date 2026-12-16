package all

import (
	"bufio"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

// repoDirs are the top-level directories of this repository. A backticked
// token whose first path segment is one of them is read as a claim that the
// file or directory exists. The list is explicit rather than read from disk so
// that a stray local directory cannot change what the test checks.
var repoDirs = []string{
	".github", "cmd", "docs", "identify", "internal", "llm", "match", "models",
	"nfo", "output", "packaging", "parseutil", "scraper", "scrapers", "scripts",
}

// docRefAllowed lists references the docs make on purpose to something that is
// not in the tree at HEAD. Each needs a reason; prefer fixing the doc.
var docRefAllowed = map[string]string{}

var (
	docTestNameRe = regexp.MustCompile(`^(?:Test|Fuzz|Benchmark)[A-Z][A-Za-z0-9_]*$`)
	docTestDefRe  = regexp.MustCompile(`(?m)^func ((?:Test|Fuzz|Benchmark)[A-Z][A-Za-z0-9_]*)\(`)
	docSpanRe     = regexp.MustCompile("`([^`\n]+)`")
)

// TestDocsReferenceRealSymbols fails when a tracked doc names a Test, Fuzz or
// Benchmark function, or a path inside this repository, that does not exist.
// It reads only inline code spans (not fenced blocks, which hold example
// commands and sample output) and skips any token that is a pattern rather than
// a name: one containing <, {, *, an ellipsis or whitespace.
func TestDocsReferenceRealSymbols(t *testing.T) {
	root := repoRootDir(t)
	for _, d := range repoDirs {
		if st, err := os.Stat(filepath.Join(root, d)); err != nil || !st.IsDir() {
			t.Fatalf("repoDirs lists %q, which is not a directory at the repo root; update the list", d)
		}
	}

	tests := indexTestFuncs(t, root)
	files := docFiles(t, root)

	var problems []string
	var nTests, nPaths int
	for _, rel := range files {
		for _, ref := range docSpans(t, filepath.Join(root, rel)) {
			tok := cleanDocToken(ref.text)
			if tok == "" || strings.ContainsAny(tok, "<>{}*…$|") || strings.Contains(tok, "..") || strings.ContainsAny(tok, " \t") {
				continue
			}
			if _, ok := docRefAllowed[tok]; ok {
				continue
			}
			where := rel + ":" + strconv.Itoa(ref.line)

			if name, _, _ := strings.Cut(tok, "/"); docTestNameRe.MatchString(name) {
				nTests++
				if !tests[name] {
					problems = append(problems, where+": test "+name+" does not exist")
				}
				continue
			}

			path := tok
			if i := strings.Index(path, ":"); i >= 0 {
				path = path[:i]
			}
			first, _, hasSlash := strings.Cut(path, "/")
			if !hasSlash || !isRepoDir(first) {
				continue
			}
			nPaths++
			if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(strings.TrimSuffix(path, "/")))); err != nil {
				problems = append(problems, where+": path "+path+" does not exist")
			}
		}
	}

	t.Logf("checked %d test names and %d paths in %d files", nTests, nPaths, len(files))
	if len(problems) > 0 {
		sort.Strings(problems)
		t.Errorf("docs reference things that are not in the tree (fix the doc, or add a reason to docRefAllowed):\n  %s",
			strings.Join(problems, "\n  "))
	}
}

// TestDocRefAllowListHasReasons keeps the allow-list honest.
func TestDocRefAllowListHasReasons(t *testing.T) {
	for tok, why := range docRefAllowed {
		if strings.TrimSpace(why) == "" {
			t.Errorf("docRefAllowed[%q] has no reason", tok)
		}
	}
}

type docSpan struct {
	text string
	line int
}

func docSpans(t *testing.T, path string) []docSpan {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()

	var out []docSpan
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 16<<20)
	inFence := false
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		for _, m := range docSpanRe.FindAllStringSubmatch(line, -1) {
			out = append(out, docSpan{text: m[1], line: n})
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// cleanDocToken strips what commonly trails a name in prose: call parentheses,
// a sub-test suffix, an anchor, and sentence punctuation.
func cleanDocToken(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimSuffix(s, "()")
	s = strings.TrimRight(s, ".,;:")
	if i := strings.Index(s, "#"); i >= 0 {
		s = s[:i]
	}
	if i := strings.Index(s, "/"); i >= 0 && docTestNameRe.MatchString(s[:i]) {
		s = s[:i] // TestFoo/subtest
	}
	return s
}

func isRepoDir(s string) bool {
	for _, d := range repoDirs {
		if d == s {
			return true
		}
	}
	return false
}

func docFiles(t *testing.T, root string) []string {
	t.Helper()
	files := []string{"README.md", "CONTRIBUTING.md"}
	docs, err := filepath.Glob(filepath.Join(root, "docs", "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range docs {
		files = append(files, filepath.ToSlash(filepath.Join("docs", filepath.Base(d))))
	}
	return files
}

func indexTestFuncs(t *testing.T, root string) map[string]bool {
	t.Helper()
	found := map[string]bool{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != root && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, m := range docTestDefRe.FindAllSubmatch(b, -1) {
			found[string(m[1])] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func repoRootDir(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate the test file")
	}
	return filepath.Join(filepath.Dir(file), "..", "..", "..")
}

// docsCoverageAllowed lists registered scrapers deliberately absent from
// docs/scrapers.md, keyed by ID, each with a reason.
var docsCoverageAllowed = map[string]string{}

// TestScrapersDocCoversEveryScraper fails for a registered scraper that
// docs/scrapers.md names neither by ID nor by any of its advertised hosts.
func TestScrapersDocCoversEveryScraper(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRootDir(t), "docs", "scrapers.md"))
	if err != nil {
		t.Fatal(err)
	}
	// Only live table rows count: the prose sections below the table name
	// hosts that are deliberately not covered, and a struck-through row is
	// retired.
	table := string(data)
	if i := strings.Index(table, "\n## "); i >= 0 {
		table = table[:i]
	}
	var live []string
	for _, line := range strings.Split(table, "\n") {
		if strings.HasPrefix(line, "|") && !strings.HasPrefix(line, "| ~~") {
			live = append(live, line)
		}
	}
	doc := strings.ToLower(strings.Join(live, "\n"))
	// One pass over the table instead of a regexp per scraper: under -race the
	// per-ID regexps took minutes.
	isWord := func(r rune) bool { return r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' }
	words := map[string]bool{}
	for _, w := range strings.FieldsFunc(doc, func(r rune) bool { return !isWord(r) }) {
		words[w] = true
	}
	plain := func(id string) bool { return strings.IndexFunc(id, func(r rune) bool { return !isWord(r) }) < 0 }
	var missing []string
	for _, s := range scraper.All() {
		id := s.ID()
		if _, ok := docsCoverageAllowed[id]; ok {
			continue
		}
		if lid := strings.ToLower(id); plain(lid) {
			if words[lid] {
				continue
			}
		} else if regexp.MustCompile(`(?:^|[^a-z0-9-])` + regexp.QuoteMeta(lid) + `(?:$|[^a-z0-9-])`).MatchString(doc) {
			continue
		}
		var hostHit bool
		for _, h := range advertisedHosts(s.Patterns()) {
			if strings.Contains(doc, strings.ToLower(strings.TrimPrefix(h, "www."))) {
				hostHit = true
				break
			}
		}
		if !hostHit {
			missing = append(missing, id)
		}
	}
	sort.Strings(missing)
	for _, id := range missing {
		t.Errorf("%s: no row, ID or host in docs/scrapers.md", id)
	}
}
