package fssrunner

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

var (
	goldenDir   = filepath.Join("..", "..", "testdata", "golden")
	fixtureDir  = filepath.Join("..", "..", "testdata", "fixtures")
	upstreamDir = filepath.Join("..", "..", "..", "cmd", "testdata", "golden")
)

// fss's golden harness writes <TS> for timestamps; it is not a valid time.
func readContract(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	b, _ = splitExit(b)
	return bytes.ReplaceAll(b, []byte(`"<TS>"`), []byte(`"2026-01-02T03:04:05Z"`))
}

// splitExit drops the "exit: N" line some goldens end with and returns N.
func splitExit(b []byte) ([]byte, int) {
	trimmed := bytes.TrimRight(b, "\r\n")
	i := bytes.LastIndexByte(trimmed, '\n')
	if i < 0 {
		return b, 0
	}
	n, ok := bytes.CutPrefix(trimmed[i+1:], []byte("exit: "))
	if !ok {
		return b, 0
	}
	code, err := strconv.Atoi(string(n))
	if err != nil {
		return b, 0
	}
	return b[:i+1], code
}

// decodeStrict fails on fields the types do not know, so a field fss adds
// shows up here. The runner itself always tolerates unknown fields.
func decodeStrict[T any](t *testing.T, b []byte) Envelope[T] {
	t.Helper()
	var env Envelope[T]
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&env); err != nil {
		t.Fatalf("strict decode: %v", err)
	}
	var lax Envelope[T]
	if err := json.Unmarshal(b, &lax); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if env.FormatVersion != 1 || env.Command == "" {
		t.Fatalf("envelope header: %+v", env)
	}
	return env
}

var goldenDecoders = map[string]func(t *testing.T, b []byte){
	"check_supported.json.golden": func(t *testing.T, b []byte) {
		r := decodeStrict[CheckResult](t, b).Result
		if !r.Supported || r.Scraper != "brazzers" || len(r.Patterns) == 0 {
			t.Errorf("%+v", r)
		}
	},
	"check_unsupported.json.golden": func(t *testing.T, b []byte) {
		r := decodeStrict[CheckResult](t, b).Result
		if r.Supported || r.RequestSupportURL == "" {
			t.Errorf("%+v", r)
		}
	},
	"config_path.json.golden": func(t *testing.T, b []byte) {
		r := decodeStrict[ConfigPathResult](t, b).Result
		if r.Exists || r.Path == "" || len(r.Searched) != 2 {
			t.Errorf("%+v", r)
		}
	},
	"config_path_inuse.json.golden": func(t *testing.T, b []byte) {
		if r := decodeStrict[ConfigPathResult](t, b).Result; !r.Exists {
			t.Errorf("%+v", r)
		}
	},
	"config_get.json.golden": func(t *testing.T, b []byte) {
		r := decodeStrict[ConfigGetResult](t, b).Result
		db := r.Values["db"]
		if !r.Exists || !db.Set || db.Value != "default" || r.Database == "" || r.DatabaseExists || r.Values["delay"].Value != float64(500) {
			t.Errorf("%+v", r)
		}
	},
	"config_get_none.json.golden": func(t *testing.T, b []byte) {
		r := decodeStrict[ConfigGetResult](t, b).Result
		if r.Exists || r.Values["db"].Set || r.Database != "" || r.DefaultDatabase == "" || len(r.Values) != 4 {
			t.Errorf("%+v", r)
		}
	},
	"config_init_db.json.golden": func(t *testing.T, b []byte) {
		if r := decodeStrict[ConfigInitResult](t, b).Result; !r.Created || r.DB != "default" || r.Path == "" {
			t.Errorf("%+v", r)
		}
	},
	"config_set.json.golden": func(t *testing.T, b []byte) {
		if r := decodeStrict[ConfigSetResult](t, b).Result; r.Key != "delay" || r.Value != float64(750) || r.Previous != float64(500) {
			t.Errorf("%+v", r)
		}
	},
	"config_set_unset.json.golden": func(t *testing.T, b []byte) {
		if r := decodeStrict[ConfigSetResult](t, b).Result; r.Key != "db" || r.Value != nil || r.Previous != "default" {
			t.Errorf("%+v", r)
		}
	},
	"creators.json.golden": func(t *testing.T, b []byte) {
		r := decodeStrict[CreatorsResult](t, b).Result
		if r.Count != 1 || len(r.Creators[0].Stores) != 2 {
			t.Fatalf("%+v", r)
		}
		s := r.Creators[0].Stores
		if s[0].Delay == nil || *s[0].Delay != 1500 || s[0].Language != "de" || s[1].Enabled || s[1].Delay != nil {
			t.Errorf("%+v", s)
		}
	},
	"creators_empty.json.golden": func(t *testing.T, b []byte) {
		r := decodeStrict[CreatorsResult](t, b).Result
		if r.Count != 0 || r.Creators == nil {
			t.Errorf("%+v", r)
		}
	},
	"doctor.json.golden": func(t *testing.T, b []byte) {
		r := decodeStrict[DoctorResult](t, b).Result
		if !r.AllOK || len(r.Checks) == 0 || r.Checks[0].Section != "Config" {
			t.Errorf("%+v", r)
		}
	},
	"list_studios.json.golden": func(t *testing.T, b []byte) {
		r := decodeStrict[StudiosResult](t, b).Result
		if r.Count != 2 || r.Total != nil || r.HasMore != nil || r.Studios[0].LastScrapedAt == nil || r.Studios[1].LastScrapedAt != nil {
			t.Errorf("%+v", r)
		}
	},
	"list_studios_paged.json.golden": func(t *testing.T, b []byte) {
		r := decodeStrict[StudiosResult](t, b).Result
		if r.Total == nil || *r.Total != 3 || *r.Offset != 1 || *r.Limit != 2 || *r.HasMore {
			t.Errorf("%+v", r)
		}
	},
	"version.json.golden": func(t *testing.T, b []byte) {
		r := decodeStrict[VersionResult](t, b).Result
		if r.Version != "v9.9.9" || r.Latest != nil || r.UpdateAvailable {
			t.Errorf("%+v", r)
		}
	},
	"version-offline.json.golden": func(t *testing.T, b []byte) {
		r := decodeStrict[BuildInfo](t, b).Result
		if r.OS != "linux" || r.Arch != "amd64" || r.Channel != "test" {
			t.Errorf("%+v", r)
		}
	},
	"scrape_progress.json.golden": func(t *testing.T, b []byte) {
		lines := strings.Split(strings.TrimSpace(string(b)), "\n")
		if len(lines) != 15 {
			t.Fatalf("%d lines", len(lines))
		}
		counts := map[EventType]int{}
		for _, l := range lines {
			ev := ParseLine([]byte(l))
			if ev.Type == EventUnknown || ev.DecodeError != "" {
				t.Fatalf("line not understood: %s (%s)", l, ev.DecodeError)
			}
			counts[ev.Type]++
			switch ev.Type {
			case EventStart:
				decodeStrict[StartInfo](t, []byte(l))
			case EventTotal:
				decodeStrict[TotalInfo](t, []byte(l))
			case EventProgress:
				decodeStrict[ProgressInfo](t, []byte(l))
			case EventWarning:
				decodeStrict[WarningInfo](t, []byte(l))
			case EventTarget:
				decodeStrict[TargetResult](t, []byte(l))
			case EventSummary:
				decodeStrict[Summary](t, []byte(l))
			}
		}
		want := map[EventType]int{EventStart: 3, EventTotal: 1, EventProgress: 4, EventWarning: 3, EventTarget: 3, EventSummary: 1}
		for k, n := range want {
			if counts[k] != n {
				t.Errorf("%s lines: %d, want %d", k, counts[k], n)
			}
		}
		st := ParseLine([]byte(lines[0])).Start
		if *st != (StartInfo{URL: "https://gp-saved.example", SiteID: "gpscript", Mode: "full", Index: 1, Count: 3}) {
			t.Errorf("start %+v", st)
		}
		if tot := ParseLine([]byte(lines[1])).Total; tot.Total != 3 {
			t.Errorf("total %+v", tot)
		}
		if w := ParseLine([]byte(lines[2])).Warning; w.Code != "fetch_error" || w.Level != "warn" || w.URL != "https://gp-saved.example" {
			t.Errorf("warning %+v", w)
		}
		if p := ParseLine([]byte(lines[3])).Progress; p.Scenes != 2 || p.Total != 3 || p.Final {
			t.Errorf("progress %+v", p)
		}
		if p := ParseLine([]byte(lines[5])).Progress; p.Scenes != 3 || p.Total != 3 || !p.Final {
			t.Errorf("final %+v", p)
		}
		if p := ParseLine([]byte(lines[8])).Progress; p.Scenes != 0 || p.Total != 0 || !p.Final {
			t.Errorf("empty final %+v", p)
		}
	},
	"forget_dry_run.json.golden": func(t *testing.T, b []byte) {
		r := decodeStrict[ForgetResult](t, b).Result
		if r.Mode != "forget" || r.Applied || len(r.Studios) != 2 || r.Trash != "" || r.TrashName() != "" {
			t.Fatalf("%+v", r)
		}
		if s := r.Studios[0]; s.Status != ForgetWouldRemove || s.Scenes != 2 || s.Name != "Zzforget Studio" || r.Studios[1].Status != ForgetNotFound {
			t.Errorf("%+v", r.Studios)
		}
		if r.Totals.Studios != 1 || r.Totals.Scenes != 2 || r.Totals.NotFound != 1 {
			t.Errorf("%+v", r.Totals)
		}
	},
	"forget_orphan_mark_dry_run.json.golden": func(t *testing.T, b []byte) {
		r := decodeStrict[ForgetResult](t, b).Result
		if r.Applied || len(r.Studios) != 1 || r.Studios[0].Status != ForgetWouldClearMark || r.Totals.Studios != 0 || r.Trash != "" {
			t.Errorf("%+v", r)
		}
	},
	"forget_orphan_mark_all_dry_run.json.golden": func(t *testing.T, b []byte) {
		r := decodeStrict[ForgetResult](t, b).Result
		if !r.All || len(r.Studios) != 3 || r.Studios[2].Status != ForgetWouldClearMark || r.Totals.Studios != 2 {
			t.Errorf("%+v", r)
		}
	},
	"forget_orphan_mark_apply.json.golden": func(t *testing.T, b []byte) {
		r := decodeStrict[ForgetResult](t, b).Result
		if !r.Applied || len(r.Studios) != 1 || r.Studios[0].Status != ForgetMarkCleared || r.Totals.Studios != 0 || r.TrashName() != "" {
			t.Errorf("%+v", r)
		}
	},
	"doctor_duplicates.json.golden": func(t *testing.T, b []byte) {
		var c DoctorCheck
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&c); err != nil {
			t.Fatal(err)
		}
		if c.Name != "studios stored twice" || c.Status != "warn" || len(c.Duplicates) != 2 {
			t.Fatalf("%+v", c)
		}
		if d := c.Duplicates[0]; d.Reason != "identity" || len(d.URLs) != 2 {
			t.Errorf("%+v", d)
		}
	},
	"doctor_interrupted.json.golden": func(t *testing.T, b []byte) {
		var checks []DoctorCheck
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&checks); err != nil {
			t.Fatal(err)
		}
		if len(checks) != 1 || checks[0].Name != "interrupted scrapes" || checks[0].Status != "warn" || len(checks[0].Interrupted) != 2 {
			t.Fatalf("%+v", checks)
		}
		if i := checks[0].Interrupted[1]; i.URL != "https://b.example.com/s" || !i.Since.Equal(time.Date(2026, 12, 1, 10, 30, 0, 0, time.UTC)) {
			t.Errorf("%+v", i)
		}
	},
	"forget_apply.json.golden": func(t *testing.T, b []byte) {
		r := decodeStrict[ForgetResult](t, b).Result
		if !r.Applied || r.Studios[0].Status != ForgetRemoved || len(r.Studios[0].TrashFiles) != 1 || r.TrashName() != "20260102T030405Z" || r.Pruned["tags"] != 1 {
			t.Errorf("%+v", r)
		}
	},
	"forget_not_found.json.golden": func(t *testing.T, b []byte) {
		env := decodeStrict[ForgetResult](t, b)
		if env.OK || env.Error.Code != CodeInvalidArgs || env.Result.Totals.NotFound != 1 || env.Result.Totals.Studios != 0 {
			t.Errorf("%+v", env)
		}
	},
	"forget_all_refused.json.golden": func(t *testing.T, b []byte) {
		env := decodeStrict[ForgetResult](t, b)
		r := env.Result
		if env.OK || env.Error.Code != CodeRefused || env.Error.Reason != ReasonNotConfirmed || !r.All || len(r.Studios) != 2 || r.Studios[0].Input != "" {
			t.Fatalf("%+v", env)
		}
		if r.Database == nil || r.Database.FreeBytes == nil || r.Database.Copy != "" || r.Trash != "" {
			t.Errorf("%+v", r.Database)
		}
	},
	"forget_restore.json.golden": func(t *testing.T, b []byte) {
		r := decodeStrict[ForgetResult](t, b).Result
		rs := r.Restore
		if r.Mode != "restore" || !r.Applied || rs == nil || rs.Chosen != "20260102T030405Z" || len(rs.Available) != 1 || !rs.Available[0].Complete || rs.Available[0].CreatedAt.IsZero() {
			t.Fatalf("%+v", r)
		}
		if s := rs.Studios[0]; s.Status != ForgetRestored || s.Scenes != 2 || s.Runs != 1 {
			t.Errorf("%+v", s)
		}
	},
	"forget_restore_skipped.json.golden": func(t *testing.T, b []byte) {
		r := decodeStrict[ForgetResult](t, b).Result
		if s := r.Restore.Studios[0]; s.Status != ForgetSkipped || s.Reason == "" || s.Scenes != 0 {
			t.Errorf("%+v", s)
		}
	},
	"scrape_marketplace.json.golden": func(t *testing.T, b []byte) {
		lines := strings.Split(strings.TrimSpace(string(b)), "\n")
		if len(lines) != 3 {
			t.Fatalf("%d lines", len(lines))
		}
		decodeStrict[TargetResult](t, []byte(lines[0]))
		m := decodeStrict[Summary](t, []byte(lines[2])).Result.Marketplace
		if m == nil || m.CreatorsFound != 3 || m.Queued != 2 || m.Limit != 2 || m.DelayMs != 2000 {
			t.Errorf("marketplace %+v", m)
		}
	},
	"scrape_marketplace_shortcut.json.golden": func(t *testing.T, b []byte) {
		lines := strings.Split(strings.TrimSpace(string(b)), "\n")
		m := decodeStrict[Summary](t, []byte(lines[len(lines)-1])).Result.Marketplace
		if m == nil || m.RefreshShortcut == nil || !m.RefreshShortcut.Used || m.Unchanged == 0 {
			t.Errorf("marketplace %+v", m)
		}
	},
	"scrape.json.golden": func(t *testing.T, b []byte) {
		lines := strings.Split(strings.TrimSpace(string(b)), "\n")
		if len(lines) != 2 {
			t.Fatalf("%d lines", len(lines))
		}
		decodeStrict[TargetResult](t, []byte(lines[0]))
		decodeStrict[Summary](t, []byte(lines[1]))
		tgt, sum := ParseLine([]byte(lines[0])), ParseLine([]byte(lines[1]))
		if tgt.Type != EventTarget || tgt.Target.Status != StatusSaved || tgt.Target.Coverage.Fresh != 1 || !*tgt.Target.Complete {
			t.Errorf("target %+v", tgt)
		}
		if sum.Type != EventSummary || !sum.OK || sum.Summary.Saved != 1 {
			t.Errorf("summary %+v", sum)
		}
	},
}

// No fss golden shows a stopped marketplace run, so its shape is pinned here.
func TestStoppedMarketplaceDecodes(t *testing.T) {
	line := `{"formatVersion":1,"command":"scrape","type":"summary","ok":false,"result":{"targets":3,"saved":1,"failed":0,"refused":0,"skipped":0,"interrupted":true,"marketplace":{"url":"https://x.test","siteId":"x","creatorsFound":3,"upToDate":0,"due":3,"queued":3,"suggestedDelayMs":2000,"delayMs":2000,"database":"/d.db","repairs":1,"stopped":{"reason":"interrupted","finished":1,"remaining":2,"cutOff":"https://x.test/c/b"}}},"error":{"code":"interrupted","message":"interrupted"}}`
	st := decodeStrict[Summary](t, []byte(line)).Result.Marketplace.Stopped
	if st == nil || st.Reason != "interrupted" || st.Finished != 1 || st.Remaining != 2 || st.CutOff == "" {
		t.Errorf("%+v", st)
	}
}

func TestGoldensDecode(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(goldenDir, "*.json.golden"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != len(goldenDecoders) {
		t.Errorf("%d golden files, %d decoders", len(files), len(goldenDecoders))
	}
	for _, f := range files {
		name := filepath.Base(f)
		t.Run(name, func(t *testing.T) {
			dec, ok := goldenDecoders[name]
			if !ok {
				t.Fatal("no decoder for this golden")
			}
			dec(t, readContract(t, f))
		})
	}
}

// TestGoldensMatchUpstream fails when fss changes a golden the GUI copied:
// update the copy and the types together.
func TestGoldensMatchUpstream(t *testing.T) {
	if _, err := os.Stat(upstreamDir); err != nil {
		t.Skip("fss tree not present:", err)
	}
	for name := range goldenDecoders {
		mine, err := os.ReadFile(filepath.Join(goldenDir, name))
		if err != nil {
			t.Fatal(err)
		}
		theirs, err := os.ReadFile(filepath.Join(upstreamDir, name))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if !bytes.Equal(mine, theirs) {
			t.Errorf("%s differs from cmd/testdata/golden: copy it and update the types", name)
		}
	}
}

func TestFixturesDecode(t *testing.T) {
	sc := decodeStrict[ScenesResult](t, readContract(t, filepath.Join(fixtureDir, "scenes.json"))).Result
	if sc.Total != 120 || !sc.HasMore || len(sc.Scenes) != 1 {
		t.Fatalf("%+v", sc)
	}
	s := sc.Scenes[0]
	if s.Date == nil || s.FirstSeenAt == nil || s.ExternalIDs["stashdb"] != "abc" || s.PriceHistory[0].Currency != "USD" {
		t.Errorf("%+v", s)
	}

	env := decodeStrict[*StudiosResult](t, readContract(t, filepath.Join(fixtureDir, "error_envelope.json")))
	if env.OK || env.Result != nil || env.Error.Code != CodeInvalidArgs {
		t.Errorf("%+v", env)
	}
}

func TestUnknownFieldsTolerated(t *testing.T) {
	line := `{"formatVersion":1,"command":"scrape","type":"target","ok":true,"newTop":1,"result":{"url":"u","mode":"full","status":"saved","newField":{"x":1}},"error":null}`
	ev := ParseLine([]byte(line))
	if ev.Type != EventTarget || ev.Target == nil || ev.DecodeError != "" {
		t.Fatalf("%+v", ev)
	}
	var env Envelope[CheckResult]
	if err := json.Unmarshal([]byte(`{"formatVersion":2,"command":"check","ok":true,"result":{"url":"u","supported":true,"extra":[1]},"error":null}`), &env); err != nil || !env.Result.Supported {
		t.Fatalf("%v %+v", err, env)
	}
}

func TestParseLineBadPayload(t *testing.T) {
	ev := ParseLine([]byte(`{"formatVersion":1,"command":"scrape","type":"progress","ok":true,"result":{"scenes":"many"},"error":null}`))
	if ev.Type != EventProgress || ev.Progress != nil || ev.DecodeError == "" {
		t.Fatalf("%+v", ev)
	}
	ev = ParseLine([]byte(`[1,2]`))
	if ev.Type != EventUnknown || ev.DecodeError == "" {
		t.Fatalf("%+v", ev)
	}
}
