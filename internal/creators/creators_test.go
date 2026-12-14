package creators

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

const maraFile = `name: Jane Eyre
aliases: [JaneEyreVIP]
stores:
  - url: https://clipmarket.example/studio/4021/jane-eyre
  - url: https://janeeyre.example
    delay: 2000
  - url: https://fanhub.example/jane-eyre
    enabled: false
    note: needs a session cookie
`

func TestKeyIgnoresSpacingAndPunctuation(t *testing.T) {
	// The point of the tighter key: one person spelled three ways across three
	// storefronts has to resolve to one lookup value.
	cases := map[string]string{
		"Emma Woodhouse":   "emmawoodhouse",
		"EmmaWoodhouse":    "emmawoodhouse",
		"emma-woodhouse":   "emmawoodhouse",
		"Emma  Woodhouse!": "emmawoodhouse",
		"thegirlupstairs7": "thegirlupstairs7",
		"":                 "",
		"---":              "",
	}
	for in, want := range cases {
		if got := Key(in); got != want {
			t.Errorf("Key(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFilename(t *testing.T) {
	cases := map[string]string{
		"Jane Eyre":     "jane-eyre.yaml",
		"EmmaWoodhouse": "emmawoodhouse.yaml",
		"Irene  Adler":  "irene-adler.yaml",
		"!!!":           "creator.yaml",
		"Zoë Ångström":  "zoë-ångström.yaml",
		"ปู":            "ปู.yaml",
		"ปี":            "ปี.yaml",
		"Cafe\u0301":    "café.yaml", // decomposed spelling files like the precomposed one
	}
	for in, want := range cases {
		if got := Filename(in); got != want {
			t.Errorf("Filename(%q) = %q, want %q", in, got, want)
		}
	}
	if Filename("ปู") == Filename("ปี") {
		t.Error("names differing only by a combining mark share a file name")
	}
}

func TestLoadReadsStoresAndPerStoreSettings(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "jane-eyre.yaml", maraFile)

	list, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("loaded %d creators, want 1", len(list))
	}
	c := list[0]
	if c.Name != "Jane Eyre" {
		t.Errorf("Name = %q", c.Name)
	}
	if len(c.Stores) != 3 {
		t.Fatalf("Stores = %d, want 3", len(c.Stores))
	}
	if c.Stores[1].Delay == nil || *c.Stores[1].Delay != 2000 {
		t.Errorf("per-store delay not read: %v", c.Stores[1].Delay)
	}
	if c.Stores[2].On() {
		t.Error("store with enabled:false reported as on")
	}
	if got := len(c.EnabledStores()); got != 2 {
		t.Errorf("EnabledStores = %d, want 2", got)
	}
	if got := len(c.URLs()); got != 3 {
		t.Errorf("URLs = %d, want 3 (disabled stores still listed)", got)
	}
	// The file name is cosmetic; the name field is authoritative.
	if c.Path != filepath.Join(dir, "jane-eyre.yaml") {
		t.Errorf("Path = %q", c.Path)
	}
}

// An absent directory is the normal state before the first `creators suggest
// --write`, and every command consults creators, so it must not be an error.
func TestLoadMissingDirectoryIsNotAnError(t *testing.T) {
	list, err := Load(filepath.Join(t.TempDir(), "nope"))
	if err != nil {
		t.Fatalf("Load of a missing directory: %v", err)
	}
	if len(list) != 0 {
		t.Errorf("got %d creators from a missing directory", len(list))
	}
}

// A shared creators repository carries a README, a LICENSE and a .git — none of
// which are creators.
func TestLoadSkipsNonYAMLAndDotfiles(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "jane-eyre.yaml", maraFile)
	write(t, dir, "README.md", "# creators")
	write(t, dir, "LICENSE", "MIT")
	write(t, dir, ".hidden.yaml", "name: nope\nstores: []\n")
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}

	list, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("loaded %d creators, want only the YAML one", len(list))
	}
}

func TestLoadRejectsInvalidFiles(t *testing.T) {
	cases := map[string]string{
		"no name":             "stores:\n  - url: https://example.com\n",
		"no stores":           "name: Someone\n",
		"empty stores":        "name: Someone\nstores: []\n",
		"schemeless":          "name: Someone\nstores:\n  - url: example.com\n",
		"duplicate url":       "name: Someone\nstores:\n  - url: https://example.com\n  - url: https://example.com\n",
		"canonical duplicate": "name: Someone\nstores:\n  - url: https://Example.com/x/\n  - url: https://example.com/x\n",
		"negative delay":      "name: Someone\nstores:\n  - url: https://example.com\n    delay: -1\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, "c.yaml", body)
			if _, err := Load(dir); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

// Writing `urls:` instead of `stores:` is the copy-paste mistake this format
// invites. It must fail loudly rather than yield a creator with no storefronts.
func TestLoadRejectsWrongStoresKey(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "c.yaml", "name: Someone\nurls:\n  - https://example.com\n")
	_, err := Load(dir)
	if err == nil {
		t.Fatal("expected an error for a file with no stores")
	}
	if !strings.Contains(err.Error(), "stores") {
		t.Errorf("error should name the missing key, got: %v", err)
	}
}

func TestLoadRejectsDuplicateNamesAcrossFiles(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.yaml", "name: Jane Eyre\nstores:\n  - url: https://a.example.com\n")
	// Different spelling, same key — the collision this is meant to catch.
	write(t, dir, "b.yaml", "name: JaneEyre\nstores:\n  - url: https://b.example.com\n")
	if _, err := Load(dir); err == nil {
		t.Fatal("expected a duplicate-name error")
	}
}

func TestLoadRejectsAliasCollidingWithAnotherName(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.yaml", "name: Alice\nstores:\n  - url: https://a.example.com\n")
	write(t, dir, "b.yaml", "name: Bob\naliases: [alice]\nstores:\n  - url: https://b.example.com\n")
	if _, err := Load(dir); err == nil {
		t.Fatal("expected an alias collision error")
	}
}

func TestLoadAcceptsAliasKeyingLikeOwnName(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.yaml", "name: Jane Eyre\naliases: [JaneEyre, jane eyre]\nstores:\n  - url: https://a.example.com\n")
	list, err := Load(dir)
	if err != nil {
		t.Fatalf("alias keying like the creator's own name collided with its own file: %v", err)
	}
	if got := list[0].Keys(); len(got) != 1 || got[0] != "janeeyre" {
		t.Errorf("Keys() = %v, want one deduplicated key", got)
	}
}

func TestLoadSortsByName(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "z.yaml", "name: Zoe\nstores:\n  - url: https://z.example.com\n")
	write(t, dir, "a.yaml", "name: Amy\nstores:\n  - url: https://a.example.com\n")
	list, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Name != "Amy" {
		t.Fatalf("not sorted by name: %+v", list)
	}
}

func TestFind(t *testing.T) {
	list := []Creator{
		{Name: "Jane Eyre", Aliases: []string{"JaneEyreVIP"}},
		{Name: "Jane Bennet"},
		{Name: "Becky Sharp"},
	}

	t.Run("exact name", func(t *testing.T) {
		c, err := Find(list, "becky sharp")
		if err != nil || c.Name != "Becky Sharp" {
			t.Fatalf("got %q, %v", c.Name, err)
		}
	})
	t.Run("spacing ignored", func(t *testing.T) {
		c, err := Find(list, "BeckySharp")
		if err != nil || c.Name != "Becky Sharp" {
			t.Fatalf("got %q, %v", c.Name, err)
		}
	})
	t.Run("alias", func(t *testing.T) {
		c, err := Find(list, "janeeyrevip")
		if err != nil || c.Name != "Jane Eyre" {
			t.Fatalf("got %q, %v", c.Name, err)
		}
	})
	t.Run("unique prefix", func(t *testing.T) {
		c, err := Find(list, "becky")
		if err != nil || c.Name != "Becky Sharp" {
			t.Fatalf("got %q, %v", c.Name, err)
		}
	})
	// "jane" prefixes two creators: picking one silently would scrape the wrong
	// person's catalogue.
	t.Run("ambiguous prefix is an error", func(t *testing.T) {
		_, err := Find(list, "jane")
		if err == nil {
			t.Fatal("expected an ambiguity error")
		}
		if !strings.Contains(err.Error(), "Jane Eyre") || !strings.Contains(err.Error(), "Jane Bennet") {
			t.Errorf("error should name both candidates, got: %v", err)
		}
	})
	t.Run("no match lists what exists", func(t *testing.T) {
		_, err := Find(list, "nobody")
		if err == nil {
			t.Fatal("expected an error")
		}
		if !strings.Contains(err.Error(), "Becky Sharp") {
			t.Errorf("error should list available creators, got: %v", err)
		}
	})
	// An exact match must beat a prefix match, or a creator whose name prefixes
	// another's becomes unreachable.
	t.Run("exact beats prefix", func(t *testing.T) {
		two := []Creator{{Name: "Ivy"}, {Name: "Ivy Chamberlain"}}
		c, err := Find(two, "Ivy")
		if err != nil || c.Name != "Ivy" {
			t.Fatalf("got %q, %v", c.Name, err)
		}
	})
}

func TestMarshalRoundTrips(t *testing.T) {
	dir := t.TempDir()
	on := false
	delay := 1500
	orig := Creator{
		Name:    "Becky Sharp",
		Aliases: []string{"BeckySharpVIP"},
		Stores: []Store{
			{URL: "https://clipmarket.example/studio/3207/becky-sharp"},
			{URL: "https://clipstore.example/creators/becky-sharp-1", Delay: &delay, Enabled: &on, Note: "slow"},
		},
	}
	body, err := orig.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, Filename(orig.Name), string(body))

	list, err := Load(dir)
	if err != nil {
		t.Fatalf("re-loading marshalled creator: %v\n%s", err, body)
	}
	if len(list) != 1 {
		t.Fatalf("loaded %d", len(list))
	}
	got := list[0]
	if got.Name != orig.Name || len(got.Stores) != 2 || len(got.Aliases) != 1 {
		t.Fatalf("round trip lost data: %+v", got)
	}
	if got.Stores[1].Delay == nil || *got.Stores[1].Delay != 1500 || got.Stores[1].On() || got.Stores[1].Note != "slow" {
		t.Errorf("per-store settings lost: %+v", got.Stores[1])
	}
	// A creator with no optional fields must not emit empty keys that then
	// read back as meaningful.
	plain, err := Creator{Name: "A", Stores: []Store{{URL: "https://a.example.com"}}}.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"aliases", "delay", "enabled", "note", "path"} {
		if strings.Contains(string(plain), key+":") {
			t.Errorf("marshalled a bare creator with a %q key:\n%s", key, plain)
		}
	}
}

func TestNewCanonUsesCallerKey(t *testing.T) {
	c := Creator{Name: "Ann", Stores: []Store{{URL: "https://site.example/ann"}}}
	alias := func(u string) string {
		if strings.HasSuffix(u, "/ann") {
			return "https://site.example/creators/ann"
		}
		return u
	}
	canon := NewCanon([]Creator{c}, alias)
	if !canon.For("https://site.example/creators/ann").Active() {
		t.Error("store not found under the preferred spelling")
	}
}

func TestKeyPinsLatinAndHandlesMarks(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Emma Woodhouse", "emmawoodhouse"},
		{"EmmaWoodhouse", "emmawoodhouse"},
		{"Emma Woodhouse Films", "emmawoodhousefilms"},
		{"Zo\u00eb", "zo\u00eb"},
		{"Zoe\u0308", "zo\u00eb"},
		{"O'Brien-Smith 2", "obriensmith2"},
		{"\u0938\u0940\u092e\u093e", "\u0938\u0940\u092e\u093e"},
		{"\u0e21\u0e32\u0e25\u0e35", "\u0e21\u0e32\u0e25\u0e35"},
		{"!!!", ""},
	}
	for _, c := range cases {
		if got := Key(c.in); got != c.want {
			t.Errorf("Key(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	if Key("\u0938\u0940\u092e\u093e") == Key("\u0938\u094b\u092e\u093e") {
		t.Error("distinct Devanagari names collide")
	}
	if Key("\u0e21\u0e32\u0e25\u0e35") == Key("\u0e21\u0e30\u0e25\u0e34") {
		t.Error("distinct Thai names collide")
	}
}
