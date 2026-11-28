package cmd

import (
	"bytes"
	"context"
	"io"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/models"
)

const pkgcStashScene = `[{"id":"7","title":"","files":[{"path":"/v/Some Title.mp4","basename":"Some Title.mp4"}]}]`

func importCoreFixture(t *testing.T) (*config.Config, stashImportOpts) {
	t.Helper()
	dir := t.TempDir()
	writeScenesFile(t, dir, "s.json", "https://example.com", []models.Scene{{
		ID: "1", SiteID: "example", StudioURL: "https://example.com", Title: "Some Title",
		URL: "https://example.com/1", Performers: []string{"Jane"}, Tags: []string{"Tag One"},
		Description: "d", Date: time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC), ScrapedAt: time.Now().UTC(),
	}})
	srv := stashJSONServer(t, pkgcStashScene)
	c := &config.Config{OutDir: dir, Stash: config.StashConfig{URL: srv.URL, Tag: "fss-imported"}}
	return c, stashImportOpts{src: sourceOpts{dir: dir}}
}

func TestStashImportCoreDryRun(t *testing.T) {
	c, o := importCoreFixture(t)
	var prose bytes.Buffer
	o.prose = &prose
	res, err := stashImportCore(context.Background(), c, o)
	if err != nil {
		t.Fatal(err)
	}
	if res.Apply || res.WouldCreate == nil || res.Stats.Total != 1 || res.Stats.Matched != 1 {
		t.Fatalf("res = %+v", res)
	}
	p := prose.String()
	for _, want := range []string{"Connected to Stash", "DRY RUN", "Would create on apply:", "Dry-run: 1 would match"} {
		if !strings.Contains(p, want) {
			t.Errorf("prose lacks %q:\n%s", want, p)
		}
	}

	// Change lines come out in sorted field order.
	var fields []string
	for _, l := range strings.Split(p, "\n") {
		if strings.HasPrefix(l, "    ") && strings.Contains(l, ": ") && !strings.HasPrefix(l, "    ~") {
			fields = append(fields, strings.TrimSpace(strings.SplitN(l, ":", 2)[0]))
		}
	}
	if len(fields) < 2 || !sort.StringsAreSorted(fields) {
		t.Errorf("change fields = %v, want >=2 in sorted order", fields)
	}
}

func TestStashImportCoreQuietSkipsReport(t *testing.T) {
	c, o := importCoreFixture(t)
	var prose bytes.Buffer
	o.prose, o.quiet = &prose, true
	res, err := stashImportCore(context.Background(), c, o)
	if err != nil {
		t.Fatal(err)
	}
	if res.Stats.Matched != 1 {
		t.Errorf("stats = %+v", res.Stats)
	}
	if strings.Contains(prose.String(), "Dry-run:") || strings.Contains(prose.String(), "Would create") {
		t.Errorf("quiet run printed the report:\n%s", prose.String())
	}
}

func TestStashImportCoreErrors(t *testing.T) {
	c, o := importCoreFixture(t)
	o.fields = []string{"bogus"}
	if _, err := stashImportCore(context.Background(), c, o); err == nil || toJSONError(err).Code != codeInvalidArgs {
		t.Errorf("bad --fields: err = %v", err)
	}

	c, o = importCoreFixture(t)
	c.Stash.URL = "http://127.0.0.1:1"
	if _, err := stashImportCore(context.Background(), c, o); err == nil || toJSONError(err).Code != codeStashUnreachable {
		t.Errorf("unreachable: err = %v", err)
	}
}

func TestStashImportOptsFromResolutionTagsTriState(t *testing.T) {
	c := newImportTestCmd(t)
	if o := stashImportOptsFrom(c); o.resolutionTags != nil {
		t.Errorf("absent flag = %v, want nil", *o.resolutionTags)
	}
	for _, v := range []string{"true", "false"} {
		c := newImportTestCmd(t)
		setFlag(t, c, "resolution-tags", v)
		o := stashImportOptsFrom(c)
		if o.resolutionTags == nil || *o.resolutionTags != (v == "true") {
			t.Errorf("--resolution-tags=%s copied as %v", v, o.resolutionTags)
		}
	}

	yes, no := true, false
	cfgTrue := &config.Config{Stash: config.StashConfig{ResolutionTags: true}}
	for name, tc := range map[string]struct {
		in   *bool
		want bool
	}{"absent uses config": {nil, true}, "explicit false beats config": {&no, false}, "explicit true": {&yes, true}} {
		got, err := resolveImportOptsFrom(cfgTrue, stashImportOpts{resolutionTags: tc.in})
		if err != nil || got.resolutionTags != tc.want {
			t.Errorf("%s: got %v, %v", name, got.resolutionTags, err)
		}
	}
}

func TestStashImportOptsFromCopiesFlags(t *testing.T) {
	c := newImportTestCmd(t)
	for k, v := range map[string]string{
		"apply": "true", "cover": "true", "tag": "t", "stashbox-tag": "sb", "performer": "P",
		"studio": "S", "filter": "f", "top": "3", "fields": "title,tags", "dir": "/x", "url": "http://h",
	} {
		if c.Flags().Lookup(k) == nil {
			continue
		}
		setFlag(t, c, k, v)
	}
	o := stashImportOptsFrom(c)
	if !o.apply || !o.cover || o.tag != "t" || o.stashboxTag != "sb" || o.performer != "P" || o.studio != "S" ||
		o.filter != "f" || o.top != 3 || len(o.fields) != 2 || o.src.dir != "/x" {
		t.Errorf("opts = %+v", o)
	}
}

// Both cores must keep stdout clean: it is the MCP protocol channel.
func TestCoresWriteNothingToStdout(t *testing.T) {
	c, o := importCoreFixture(t)
	_, src := flatScenesCfg(t)
	out := captureStdout(t, func() {
		if _, err := stashImportCore(context.Background(), c, o); err != nil {
			t.Error(err)
		}
		if _, err := scenesCore(context.Background(), c, scenesOpts{src: src}); err != nil {
			t.Error(err)
		}
		o.quiet, o.prose = true, io.Discard
		if _, err := stashImportCore(context.Background(), c, o); err != nil {
			t.Error(err)
		}
	})
	if out != "" {
		t.Errorf("cores wrote %d bytes to stdout: %q", len(out), out)
	}
}
