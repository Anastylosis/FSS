package config

import (
	"errors"
	"strings"
	"testing"
)

func TestSetKeyRewritesOnlyThatLine(t *testing.T) {
	for _, tc := range []struct {
		name, in, key, value, want string
	}{
		{"plain", "# top\ndelay: 500\noutput: json\n", "delay", "900", "# top\ndelay: 900\noutput: json\n"},
		{"comment on the line", "db: \"\"   # flat files\nx: 1\n", "db", "default", "db: 'default'   # flat files\nx: 1\n"},
		{"single quoted", "db: '/old/path'\n", "db", "/new/it's", "db: '/new/it''s'\n"},
		{"double quoted windows path", "db: \"C:\\Users\\a\\fss.db\"\n", "db", `D:\x\fss.db`, "db: 'D:\\x\\fss.db'\n"},
		{"crlf", "a: 1\r\ndb: x\r\nb: 2\r\n", "db", "default", "a: 1\r\ndb: 'default'\r\nb: 2\r\n"},
		{"bom", "\xef\xbb\xbfdb: x\nb: 2\n", "db", "y", "\xef\xbb\xbfdb: 'y'\nb: 2\n"},
		{"no trailing newline", "a: 1\ndb: x", "db", "y", "a: 1\ndb: 'y'"},
		{"null value", "db:\nb: 2\n", "db", "default", "db: 'default'\nb: 2\n"},
		{"null value with comment", "db: # later\nb: 2\n", "db", "default", "db: 'default' # later\nb: 2\n"},
		{"spaces before colon", "db  : x\n", "db", "y", "db  : 'y'\n"},
		{"empty to value", "db: ''\n", "db", "", "db: ''\n"},
		{"unknown keys kept", "zzz: [1, 2]\nnested:\n  db: inner\ndb: x\n", "db", "y", "zzz: [1, 2]\nnested:\n  db: inner\ndb: 'y'\n"},
		{"append when absent", "a: 1\n", "db", "default", "a: 1\ndb: 'default'\n"},
		{"append crlf no newline", "a: 1\r\nb: 2", "delay", "0", "a: 1\r\nb: 2\r\ndelay: 0\r\n"},
		{"append after nested block", "stash:\n  url: x\n", "output", "json,csv", "stash:\n  url: x\noutput: 'json,csv'\n"},
		{"append to empty file", "", "db", "default", "db: 'default'\n"},
		{"append to comments only", "# nothing\n", "db", "default", "# nothing\ndb: 'default'\n"},
		{"unicode before", "ä: 1\ndb: x # ü\n", "db", "ż", "ä: 1\ndb: 'ż' # ü\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := SetKey([]byte(tc.in), tc.key, tc.value, false)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Fatalf("got  %q\nwant %q", got, tc.want)
			}
			if _, err := VerifyEdit([]byte(tc.in), got, "test", tc.key, tc.value, false); err != nil {
				t.Fatalf("verify: %v", err)
			}
		})
	}
}

func TestSetKeyRefusesWhatItCannotEditSafely(t *testing.T) {
	for _, tc := range []struct {
		name, in, key, value, reason string
	}{
		{"duplicate", "db: a\ndb: b\n", "db", "x", EditDuplicateKey},
		{"anchor", "db: &p /x\n", "db", "x", EditUnsupported},
		{"alias", "base: &p /x\ndb: *p\n", "db", "x", EditUnsupported},
		{"tag", "db: !!str x\n", "db", "x", EditUnsupported},
		{"block scalar", "db: |\n  /x\n", "db", "x", EditUnsupported},
		{"folded", "output: >\n  json\n", "output", "csv", EditUnsupported},
		{"flow value", "output: [json]\n", "output", "csv", EditUnsupported},
		{"flow root", "{db: x}\n", "db", "y", EditUnsupported},
		{"multi-line plain", "db: /a\n  /b\n", "db", "x", EditUnsupported},
		{"multi-line quoted", "db: \"/a\n  b\"\n", "db", "x", EditUnsupported},
		{"value on next line", "db:\n  /x\n", "db", "y", EditUnsupported},
		{"merge key", "base: &b {db: x}\n<<: *b\n", "db", "y", EditUnsupported},
		{"quoted key", "\"db\": x\n", "db", "y", EditUnsupported},
		{"two documents", "db: x\n---\ndb: y\n", "db", "z", EditUnsupported},
		{"not a mapping", "- a\n- b\n", "db", "x", EditUnreadable},
		{"broken yaml", "db: [\n", "db", "x", EditUnreadable},
		{"unknown key", "a: 1\n", "stash", "/x", EditUnknownKey},
		{"bad delay", "a: 1\n", "delay", "-5", EditInvalidValue},
		{"delay not a number", "a: 1\n", "delay", "fast", EditInvalidValue},
		{"newline in value", "a: 1\n", "db", "a\nb: 1", EditInvalidValue},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := SetKey([]byte(tc.in), tc.key, tc.value, false)
			var ee *EditError
			if !errors.As(err, &ee) || ee.Reason != tc.reason {
				t.Fatalf("got %v, want reason %s", err, tc.reason)
			}
		})
	}
}

func TestSetKeyUnset(t *testing.T) {
	got, err := SetKey([]byte("a: 1\r\ndb: '' # flat\r\nb: 2\r\n"), "db", "", true)
	if err != nil || string(got) != "a: 1\r\nb: 2\r\n" {
		t.Fatalf("%q %v", got, err)
	}
	same, err := SetKey([]byte("a: 1\n"), "db", "", true)
	if err != nil || string(same) != "a: 1\n" {
		t.Fatalf("%q %v", same, err)
	}
}

// An absent db: and an explicit db: "" mean different things (DBSetting), and
// an edit must produce exactly the one asked for.
func TestSetKeyKeepsAbsentAndEmptyDistinct(t *testing.T) {
	in := []byte("db: default\n")
	empty, err := SetKey(in, "db", "", false)
	if err != nil {
		t.Fatal(err)
	}
	c, err := VerifyEdit(in, empty, "t", "db", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if v, set := c.DBSetting(); !set || v != "" {
		t.Fatalf("db \"\" read as %q set=%v", v, set)
	}
	gone, err := SetKey(in, "db", "", true)
	if err != nil {
		t.Fatal(err)
	}
	c, err = VerifyEdit(in, gone, "t", "db", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, set := c.DBSetting(); set {
		t.Fatal("unset db still reads as set")
	}
}

func TestVerifyEditCatchesInvalidResult(t *testing.T) {
	in := []byte("output: json\n")
	if _, err := SetKey(in, "output", "xml", false); !hasReason(err, EditInvalidValue) {
		t.Fatalf("SetKey output xml: %v", err)
	}
	out := []byte("output: xml\n")
	_, err := VerifyEdit(in, out, "t", "output", "xml", false)
	if !hasReason(err, EditInvalidValue) || !strings.Contains(err.Error(), "nothing was written") {
		t.Fatalf("an invalid output format must be refused as an invalid value: %v", err)
	}
	if _, err := VerifyEdit(in, []byte("output: csv\nx: 2\n"), "t", "output", "csv", false); err == nil {
		t.Fatal("a change to another key must be refused")
	}
}

// The shipped default config must take every editable key in place.
func TestSetKeyOnTheDefaultTemplateShape(t *testing.T) {
	tmpl := "# c\nworkers: 0\noutput: json\nout_dir: \".\"\n# db\ndb: \"\"\ndelay: 500\nsite_delays:\n  # manyvids: 0\nstash:\n  url: \"http://localhost:9999\"\n"
	for _, kv := range [][2]string{{"db", "default"}, {"delay", "750"}, {"output", "json,csv"}} {
		out, err := SetKey([]byte(tmpl), kv[0], kv[1], false)
		if err != nil {
			t.Fatalf("%s: %v", kv[0], err)
		}
		if _, err := VerifyEdit([]byte(tmpl), out, "t", kv[0], kv[1], false); err != nil {
			t.Fatalf("%s: %v", kv[0], err)
		}
		if strings.Count(string(out), "\n") != strings.Count(tmpl, "\n") {
			t.Fatalf("%s: line count changed", kv[0])
		}
	}
}

func TestTopKeys(t *testing.T) {
	got := TopKeys([]byte("\xef\xbb\xbfout_dir: \"D:\\data\\fss\"\ndb:\ndelay: 5\nstash:\n  url: x\n"))
	if !got["out_dir"] || got["db"] || !got["delay"] || !got["stash"] || got["url"] {
		t.Fatalf("%v", got)
	}
}

func hasReason(err error, reason string) bool {
	var ee *EditError
	return errors.As(err, &ee) && ee.Reason == reason
}

func TestSetKeyRejectsBadValues(t *testing.T) {
	for _, tc := range []struct{ key, value string }{
		{"output", "csv,xml"},
		{"delay", "3600001"},
		{"delay", "9223372036854775807"},
		{"db", "/a\u2028b"},
		{"db", "/a\u2029b"},
	} {
		if _, err := SetKey([]byte("db: x\n"), tc.key, tc.value, false); !hasReason(err, EditInvalidValue) {
			t.Errorf("%s=%q: %v", tc.key, tc.value, err)
		}
	}
	if _, err := SetKey(nil, "delay", "3600000", false); err != nil {
		t.Errorf("one hour must be accepted: %v", err)
	}
}

func TestSetKeyOutDir(t *testing.T) {
	abs := t.TempDir()
	got, err := SetKey([]byte("out_dir: .\ndelay: 5\n"), "out_dir", abs, false)
	if err != nil {
		t.Fatal(err)
	}
	if want := "out_dir: '" + abs + "'\ndelay: 5\n"; string(got) != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if _, err := VerifyEdit([]byte("out_dir: .\ndelay: 5\n"), got, "test", "out_dir", abs, false); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"", "export", ".", "./export", "../x", "~/x", abs + "\n", abs + "\u2028", abs + "\u2029", abs + "\u0085"} {
		if _, err := SetKey(nil, "out_dir", v, false); !hasReason(err, EditInvalidValue) {
			t.Errorf("out_dir=%q: %v", v, err)
		}
	}
	if _, err := SetKey([]byte("out_dir: /x\n"), "out_dir", "", true); !hasReason(err, EditInvalidValue) {
		t.Errorf("--unset must be refused: %v", err)
	}
}
