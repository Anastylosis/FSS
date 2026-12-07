package bridge

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Anastylosis/FSS/gui/internal/fssrunner"
)

func TestParseFssConfig(t *testing.T) {
	type want struct {
		delay  IntSetting
		output ListSetting
		db     DatabaseSetting
		outDir TextSetting
	}
	abs := want{
		delay: IntSetting{State: CfgAbsent}, output: ListSetting{State: CfgAbsent},
		db: DatabaseSetting{State: CfgAbsent}, outDir: TextSetting{State: CfgAbsent},
	}
	with := func(f func(*want)) want { w := abs; f(&w); return w }
	bad := unreadableConfig()
	badW := want(bad)

	tests := []struct {
		name string
		in   string
		want want
	}{
		{"empty file", "", abs},
		{"only comments", "# delay: 5\n# db: x\n", abs},
		{"generated default", "# FSS configuration file.\nworkers: 0\noutput: json\nout_dir: \".\"\ndb: \"\"\ndelay: 500\n",
			want{IntSetting{CfgSet, 500}, ListSetting{CfgSet, []string{"json"}}, DatabaseSetting{State: DBOff}, TextSetting{CfgSet, "."}}},
		{"reordered with comments and blanks", "\n\n# first\ndelay: 250   # polite\n\n\noutput: json,csv\ndb: default # standard\n",
			with(func(w *want) {
				w.delay = IntSetting{CfgSet, 250}
				w.output = ListSetting{CfgSet, []string{"json", "csv"}}
				w.db = DatabaseSetting{State: DBDefault}
			})},
		{"CRLF and BOM", "\ufeffdelay: 100\r\ndb: /data/fss.db\r\n",
			with(func(w *want) { w.delay = IntSetting{CfgSet, 100}; w.db = DatabaseSetting{DBCustom, "/data/fss.db"} })},
		{"document start", "---\ndelay: 7\n", with(func(w *want) { w.delay = IntSetting{CfgSet, 7} })},
		{"second document ignored", "delay: 7\n---\ndelay: 9\n", with(func(w *want) { w.delay = IntSetting{CfgSet, 7} })},
		{"delay zero", "delay: 0\n", with(func(w *want) { w.delay = IntSetting{CfgSet, 0} })},
		{"nested keys do not count", "site_delays:\n  delay: 9\n  db: x\n  output: csv\n", abs},
		{"indented top level is not a key", "  delay: 9\n", abs},
		{"db absent vs empty vs null", "db:\n", with(func(w *want) { w.db = DatabaseSetting{State: CfgAbsent} })},
		{"db tilde", "db: ~\n", with(func(w *want) { w.db = DatabaseSetting{State: CfgAbsent} })},
		{"db null", "db: null # none\n", with(func(w *want) { w.db = DatabaseSetting{State: CfgAbsent} })},
		{"db single-quoted empty", "db: ''\n", with(func(w *want) { w.db = DatabaseSetting{State: DBOff} })},
		{"db true means default", "db: true\n", with(func(w *want) { w.db = DatabaseSetting{State: DBDefault} })},
		{"db quoted default", "db: \"default\"\n", with(func(w *want) { w.db = DatabaseSetting{State: DBDefault} })},
		{"db windows path in double quotes", "db: \"C:\\Users\\me\\fss.db\"\n", with(func(w *want) { w.db = DatabaseSetting{DBCustom, `C:\Users\me\fss.db`} })},
		{"db windows path plain", "db: C:\\Users\\me\\fss.db\n", with(func(w *want) { w.db = DatabaseSetting{DBCustom, `C:\Users\me\fss.db`} })},
		{"db single-quoted with apostrophe", "db: '/home/o''neil/fss.db'\n", with(func(w *want) { w.db = DatabaseSetting{DBCustom, "/home/o'neil/fss.db"} })},
		{"hash inside a path is kept", "db: /data/a#b/fss.db\n", with(func(w *want) { w.db = DatabaseSetting{DBCustom, "/data/a#b/fss.db"} })},
		{"quoted key", "\"delay\": 12\n'db': ''\n", with(func(w *want) { w.delay = IntSetting{CfgSet, 12}; w.db = DatabaseSetting{State: DBOff} })},
		{"output with spaces", "output: json, csv\n", with(func(w *want) { w.output = ListSetting{CfgSet, []string{"json", "csv"}} })},
		{"output csv quoted", "output: \"csv\"\n", with(func(w *want) { w.output = ListSetting{CfgSet, []string{"csv"}} })},
		{"output unknown format", "output: xml\n", with(func(w *want) { w.output = ListSetting{State: CfgUnreadable} })},
		{"output yaml list", "output: [json, csv]\n", with(func(w *want) { w.output = ListSetting{State: CfgUnreadable} })},
		{"output block list", "output:\n  - json\n", with(func(w *want) { w.output = ListSetting{State: CfgUnreadable} })},
		{"output block list at column 0", "output:\n- json\n", with(func(w *want) { w.output = ListSetting{State: CfgUnreadable} })},
		{"delay quoted string", "delay: \"500\"\n", with(func(w *want) { w.delay = IntSetting{State: CfgUnreadable} })},
		{"delay with unit", "delay: 500ms\n", with(func(w *want) { w.delay = IntSetting{State: CfgUnreadable} })},
		{"delay float", "delay: 0.5\n", with(func(w *want) { w.delay = IntSetting{State: CfgUnreadable} })},
		{"delay leading zero is ambiguous", "delay: 010\n", with(func(w *want) { w.delay = IntSetting{State: CfgUnreadable} })},
		{"delay hex", "delay: 0x1F4\n", with(func(w *want) { w.delay = IntSetting{State: CfgUnreadable} })},
		{"delay anchor", "delay: &d 500\n", with(func(w *want) { w.delay = IntSetting{State: CfgUnreadable} })},
		{"delay alias", "delay: *d\n", with(func(w *want) { w.delay = IntSetting{State: CfgUnreadable} })},
		{"delay tag", "delay: !!int 5\n", with(func(w *want) { w.delay = IntSetting{State: CfgUnreadable} })},
		{"delay block scalar", "delay: |\n  500\n", with(func(w *want) { w.delay = IntSetting{State: CfgUnreadable} })},
		{"delay nested mapping", "delay:\n  ms: 5\n", with(func(w *want) { w.delay = IntSetting{State: CfgUnreadable} })},
		{"delay duplicated", "delay: 1\ndelay: 2\n", with(func(w *want) { w.delay = IntSetting{State: CfgUnreadable} })},
		{"unterminated quote", "db: \"abc\n", with(func(w *want) { w.db = DatabaseSetting{State: CfgUnreadable} })},
		{"junk after quote", "db: \"abc\" def\n", with(func(w *want) { w.db = DatabaseSetting{State: CfgUnreadable} })},
		{"bad escape", "out_dir: \"a\\qb\"\n", with(func(w *want) { w.outDir = TextSetting{State: CfgUnreadable} })},
		{"flow mapping value", "db: {a: b}\n", with(func(w *want) { w.db = DatabaseSetting{State: CfgUnreadable} })},
		{"nested colon-space in plain value", "db: a: b\n", with(func(w *want) { w.db = DatabaseSetting{State: CfgUnreadable} })},
		{"merge key hides absent values", "base: &b\n  delay: 1\n<<: *b\ndelay: 3\n",
			want{IntSetting{CfgSet, 3}, ListSetting{State: CfgUnreadable}, DatabaseSetting{State: CfgUnreadable}, TextSetting{State: CfgUnreadable}}},
		{"whole file is a flow mapping", "{delay: 5}\n", badW},
		{"whole file is a list", "- a\n- b\n", badW},
		{"key without colon", "delay 5\n", badW},
		{"value of other keys does not leak", "language: ko\nuser_agent: \"delay: 9\"\nstash:\n  url: x\n", abs},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := parseFssConfig(tc.in)
			if !reflect.DeepEqual(got.delay, tc.want.delay) {
				t.Errorf("delay = %+v, want %+v", got.delay, tc.want.delay)
			}
			if !reflect.DeepEqual(got.output, tc.want.output) {
				t.Errorf("output = %+v, want %+v", got.output, tc.want.output)
			}
			if !reflect.DeepEqual(got.db, tc.want.db) {
				t.Errorf("db = %+v, want %+v", got.db, tc.want.db)
			}
			if !reflect.DeepEqual(got.outDir, tc.want.outDir) {
				t.Errorf("outDir = %+v, want %+v", got.outDir, tc.want.outDir)
			}
		})
	}
}

type cfgRunner struct {
	*fakeRunner
	cp   fssrunner.ConfigPathResult
	text func(args ...string) (TextResult, error)
	ran  [][]string
	// onText runs after a command, e.g. to create the file.
	onText func()
}

func (c *cfgRunner) ConfigPath(context.Context) (fssrunner.ConfigPathResult, error) {
	return c.cp, nil
}

func (c *cfgRunner) RunText(_ context.Context, args ...string) (TextResult, error) {
	c.ran = append(c.ran, args)
	res, err := c.text(args...)
	if c.onText != nil {
		c.onText()
	}
	return res, err
}

func TestLibrarySettings(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "config.yaml")
	must(t, os.WriteFile(file, []byte("db: default\ndelay: 300\n"), 0o600))

	t.Run("file present", func(t *testing.T) {
		h := newHarness(t, nil)
		h.runner = nil
		cr := &cfgRunner{fakeRunner: &fakeRunner{}, cp: fssrunner.ConfigPathResult{Path: file, Exists: true}}
		h.svc.newRunner = func(string) Runner { return cr }
		got, err := h.svc.LibrarySettings(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if got.Path != file || !got.Exists || got.Unreadable || got.Delay.Value != 300 || got.Database.State != DBDefault {
			t.Fatalf("got %+v", got)
		}
		if got.Output.State != CfgAbsent {
			t.Errorf("output = %+v", got.Output)
		}
	})
	t.Run("no file", func(t *testing.T) {
		h := newHarness(t, nil)
		cr := &cfgRunner{fakeRunner: &fakeRunner{}, cp: fssrunner.ConfigPathResult{Path: filepath.Join(dir, "none.yaml")}}
		h.svc.newRunner = func(string) Runner { return cr }
		got, err := h.svc.LibrarySettings(context.Background())
		if err != nil || got.Exists || got.Delay.State != CfgAbsent || got.Database.State != CfgAbsent {
			t.Fatalf("got %+v, %v", got, err)
		}
	})
	t.Run("exists but cannot be read", func(t *testing.T) {
		h := newHarness(t, nil)
		cr := &cfgRunner{fakeRunner: &fakeRunner{}, cp: fssrunner.ConfigPathResult{Path: dir, Exists: true}}
		h.svc.newRunner = func(string) Runner { return cr }
		got, err := h.svc.LibrarySettings(context.Background())
		if err != nil || !got.Unreadable || got.Delay.State != CfgUnreadable {
			t.Fatalf("got %+v, %v", got, err)
		}
	})
	t.Run("too large", func(t *testing.T) {
		big := filepath.Join(dir, "big.yaml")
		must(t, os.WriteFile(big, make([]byte, maxConfigBytes+10), 0o600))
		h := newHarness(t, nil)
		cr := &cfgRunner{fakeRunner: &fakeRunner{}, cp: fssrunner.ConfigPathResult{Path: big, Exists: true}}
		h.svc.newRunner = func(string) Runner { return cr }
		got, _ := h.svc.LibrarySettings(context.Background())
		if !got.Unreadable {
			t.Fatalf("got %+v", got)
		}
	})
}

func TestCreateConfigFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "fss", "config.yaml")
	h := newHarness(t, nil)
	cr := &cfgRunner{fakeRunner: &fakeRunner{}, cp: fssrunner.ConfigPathResult{Path: file}}
	cr.text = func(...string) (TextResult, error) { return TextResult{Output: "Created " + file + "\n"}, nil }
	cr.onText = func() { cr.cp.Exists = true }
	h.svc.newRunner = func(string) Runner { return cr }

	got, err := h.svc.CreateConfigFile(context.Background())
	if err != nil || got.Path != file {
		t.Fatalf("got %+v, %v", got, err)
	}
	if len(cr.ran) != 1 || !reflect.DeepEqual(cr.ran[0], []string{"config", "init"}) {
		t.Fatalf("ran %v", cr.ran)
	}
	// A second click must not run anything: the file now exists.
	if _, err := h.svc.CreateConfigFile(context.Background()); MapError(err) == nil || MapError(err).Code != "config_exists" {
		t.Fatalf("err = %v", err)
	}
	if len(cr.ran) != 1 {
		t.Fatalf("ran again: %v", cr.ran)
	}
}

func TestCreateConfigFileFailure(t *testing.T) {
	h := newHarness(t, nil)
	cr := &cfgRunner{fakeRunner: &fakeRunner{}, cp: fssrunner.ConfigPathResult{Path: "/x/config.yaml"}}
	cr.text = func(...string) (TextResult, error) {
		return TextResult{Output: "Error: creating config directory: denied", ExitCode: 1}, nil
	}
	h.svc.newRunner = func(string) Runner { return cr }
	_, err := h.svc.CreateConfigFile(context.Background())
	be := MapError(err)
	if be == nil || be.Code != "config_init_failed" || be.Detail == "" {
		t.Fatalf("err = %v", err)
	}
}

func TestOpenConfigFile(t *testing.T) {
	var gotPath string
	var gotReveal bool
	h := newHarness(t, nil)
	h.svc.openFile = func(p string) error { gotPath, gotReveal = p, false; return nil }
	h.svc.revealFile = func(p string) error { gotPath, gotReveal = p, true; return nil }
	cr := &cfgRunner{fakeRunner: &fakeRunner{}, cp: fssrunner.ConfigPathResult{Path: "/x/config.yaml", Exists: true}}
	h.svc.newRunner = func(string) Runner { return cr }
	if err := h.svc.OpenConfigFile(context.Background()); err != nil || gotPath != "/x/config.yaml" || gotReveal {
		t.Fatalf("open: %q %v %v", gotPath, gotReveal, err)
	}
	if err := h.svc.RevealConfigFile(context.Background()); err != nil || !gotReveal {
		t.Fatalf("reveal: %v %v", gotReveal, err)
	}
	cr.cp.Exists = false
	gotPath = ""
	if err := h.svc.OpenConfigFile(context.Background()); MapError(err) == nil || gotPath != "" {
		t.Fatalf("opened a missing file: %v", err)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
