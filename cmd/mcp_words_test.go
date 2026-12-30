package cmd

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
)

var namedFlagRe = regexp.MustCompile(`(?:^|[\s(])--[a-z]`)
var quotedRe = regexp.MustCompile("`[^`]*`|\"[^\"]*\"|My --from-studio")

// Errors shared with the commands speak of flags there and of arguments here.
func TestMCPErrorsNameArguments(t *testing.T) {
	f := newCatFixture(t)
	c := *f.cfg
	both := newHideRig(t, &c, "", false)
	db := filepath.Join(t.TempDir(), "empty.db")
	st, err := store.NewSQLite(db)
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	d := c
	d.DB, d.CreatorsDir = &db, t.TempDir()
	withDB := newHideRig(t, &d, db, false)
	for _, tc := range []struct {
		r    *hideRig
		tool string
		args toolArgs
		want string
	}{
		{both, "compare_creator", toolArgs{"from_studio": []string{"My --from-studio"}}, "no scenes matched from_studio My --from-studio\navailable studios: "},
		{both, "compare_creator", toolArgs{"from_performer": []string{"Nobody"}}, "no scenes matched from_performer Nobody\navailable performers: "},
		{both, "find_scenes", toolArgs{"from_creator": []string{"!!"}}, `from_creator "!!" has no letters or digits`},
		{both, "scrape", toolArgs{"creators": []string{"!!"}}, `creators "!!" has no letters or digits`},
		{both, "find_scenes", toolArgs{"since": "a --since"}, `since: "a --since" is not a date`},
		{both, "find_scenes", toolArgs{"added_since": "soon"}, `added_since: "soon" is not a date`},
		{both, "find_scenes", toolArgs{"removed_since": "soon"}, `removed_since: "soon" is not a date`},
		{both, "find_scenes", toolArgs{"limit": -1}, "limit must be 0 (the default, "},
		{both, "find_scenes", toolArgs{"offset": -1}, "offset must not be negative"},
		{both, "find_scenes", toolArgs{"sort": "size"}, "sort must be date,"},
		{withDB, "list_studios", toolArgs{"limit": -1}, "limit must be 0 (the default, "},
		{withDB, "list_studios", toolArgs{"offset": -1}, "offset must not be negative"},
		{withDB, "list_studios", toolArgs{"sort": "size"}, "sort must be added, "},
		{withDB, "find_scenes", nil, "scrape with a database configured, or load existing JSON with `fss import --db`"},
		{both, "list_creators", toolArgs{"limit": 501}, "limit must be 0 (the default, "},
		{both, "stash_unmatched", toolArgs{"offset": -1}, "offset must not be negative"},
		{both, catalogGapsTool, toolArgs{"in": "stash"}, "choose whose catalogue: from_studio, from_performer or from_creator"},
		{both, catalogGapsTool, toolArgs{"from_studio": []string{"x"}}, "with in (stash or cove)"},
		{both, catalogGapsTool, toolArgs{"in": "stash", "from_studio": []string{"x"}, "not_linked": true, "bucket": []string{"gone"}}, "not_linked lists owned works only"},
		{both, findStoresTool, toolArgs{"in": "cove", "min_videos": -2}, "min_videos must be at least 1"},
		{both, "scrape", nil, "nothing to scrape: name at least one in urls or creators"},
		{both, "scrape", toolArgs{"urls": []string{mcpsPrefix + "x"}, "site_languages": []string{"mcps"}}, `site_languages: "mcps" is not in name=language form`},
		{both, "scrape", toolArgs{"urls": []string{mcpsPrefix + "x"}, "site_languages": []string{"nosuch=de"}}, `site_languages: unknown scraper ID "nosuch" (see ` + "`fss list-scrapers`)"},
	} {
		text, bad := tc.r.ask(tc.tool, tc.args)
		var e jsonError
		if err := json.Unmarshal([]byte(text), &e); err != nil || !bad {
			t.Errorf("%s %v: %s", tc.tool, tc.args, text)
			continue
		}
		if !strings.Contains(e.Message, tc.want) {
			t.Errorf("%s %v: %q, want %q", tc.tool, tc.args, e.Message, tc.want)
		}
		if m := namedFlagRe.FindString(quotedRe.ReplaceAllString(e.Message, "")); m != "" {
			t.Errorf("%s %v names a flag: %q", tc.tool, tc.args, e.Message)
		}
	}
	// The command says what it always said.
	_, err = catalogGapsCore(t.Context(), &c, catalogGapsOpts{catalogOpts: catalogOpts{server: "stash"}})
	if err == nil || !strings.Contains(err.Error(), "--from-studio, --from-performer") {
		t.Errorf("the command: %v", err)
	}
}

func TestMCPWords(t *testing.T) {
	args := []string{"limit", "from_studio", "creators", "cover", "tags"}
	for _, tc := range []struct{ in, want string }{
		{"--limit must be 1", "limit must be 1"},
		{"give (--limit) and --tag", "give (limit) and tags"},
		{"--nothing here, --limits", "--nothing here, --limits"},
		{`"--limit" and ` + "`--limit`" + ` at https://shop.test/a--limit --limit`, `"--limit" and ` + "`--limit`" + ` at https://shop.test/a--limit limit`},
		{"run fss scrape --limit 3 --cover", "run fss scrape --limit 3 --cover"},
		{"a--limit", "a--limit"},
		{"no scenes in /data/a --limit b/x.json for --limit", "no scenes in /data/a --limit b/x.json for limit"},
		{"no match for --from-studio My --cover Studio", "no match for from_studio My --cover Studio"},
		{"none\navailable studios: --limit", "none\navailable studios: --limit"},
		{"re-run with --cover", "re-run with cover"},
		{"--save-plan: the changelog folder \"x\" does not exist", "the changelog folder \"x\" does not exist"},
		{"", ""},
	} {
		if got := mcpWords(tc.in, args, []string{"/data/a --limit b", "My --cover Studio", "limit"}); got != tc.want {
			t.Errorf("%q\n got %q\nwant %q", tc.in, got, tc.want)
		}
	}
	for phrase, said := range mcpPhrases {
		if got := mcpWords(phrase, nil, nil); got != said {
			t.Errorf("%q becomes %q", phrase, got)
		}
	}
}

func TestMCPWordsInAnswers(t *testing.T) {
	text := func(code, message string) string {
		return mcpToolError(withCode(code, errors.New(message))).Error()
	}
	args := []string{"limit"}
	if got, want := wordsInError(text(codeInvalidArgs, "--limit <x> & y"), args, nil), text(codeInvalidArgs, "limit <x> & y"); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	for _, same := range []string{text(codeTransport, "--limit"), text(codeStashUnreachable, "--limit"), "--limit, no JSON", `{"message":""}`} {
		if got := wordsInError(same, args, nil); got != same {
			t.Errorf("%s became %s", same, got)
		}
	}
	if got := wordsInError(text(codeCoveUnreachable, "no token; set cove.api_token, FSS_COVE_API_TOKEN or --api-token"), args, nil); strings.Contains(got, "--") {
		t.Errorf("got %s", got)
	}

	job := changeOutput{Job: &jobStatus{
		Kind: stashApplyTool, Error: &jsonError{Code: codeError, Message: "stopped; try --cover"},
		Change: &changeJobResult{Entries: []changeEntry{{ID: "1", Name: "a --cover b", Problems: []string{"cover: re-run with --cover"}}}},
	}}
	b, err := json.Marshal(job)
	if err != nil {
		t.Fatal(err)
	}
	job.Job.Error.Message, job.Job.Change.Entries[0].Problems[0] = "stopped; try cover", "cover: re-run with cover"
	want, err := json.Marshal(job)
	if err != nil {
		t.Fatal(err)
	}
	if got := wordsInJobs(string(b), nil); got != string(want) {
		t.Errorf("\n got %s\nwant %s", got, want)
	}
}

// Every message of the paths is data, wherever the server found them.
func TestConfiguredPathsAreData(t *testing.T) {
	db := "/d/--limit.db"
	c := &config.Config{OutDir: "/o/ --limit", DB: &db, CreatorsDir: "/c/ --limit"}
	c.MCP.IdentifyDirs, c.MCP.TorrentDirs = map[string]string{"a": "/i/ --limit"}, map[string]string{"b": "/t/ --limit"}
	got := configuredPaths(c, "/s/ --limit")
	for _, want := range []string{"/o/ --limit", "/s/ --limit", "/i/ --limit", "/t/ --limit"} {
		if !slices.Contains(got, want) {
			t.Errorf("no %s in %v", want, got)
		}
		if said := mcpWords("opening "+want+" failed", []string{"limit"}, got); said != "opening "+want+" failed" {
			t.Errorf("%q", said)
		}
	}
}
