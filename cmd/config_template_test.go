package cmd

import (
	"bytes"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/Anastylosis/FSS/internal/config"
)

// yamlKeys lists the yaml keys of a struct type, recursing into nested structs
// and slices of structs.
func yamlKeys(t reflect.Type, top bool, out map[string]bool) {
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name := strings.Split(f.Tag.Get("yaml"), ",")[0]
		if name == "" || name == "-" {
			continue
		}
		if top {
			out[name] = true
		}
		ft := f.Type
		for ft.Kind() == reflect.Pointer || ft.Kind() == reflect.Slice {
			ft = ft.Elem()
		}
		if ft.Kind() == reflect.Struct {
			sub := map[string]bool{}
			yamlKeys(ft, true, sub)
			for k := range sub {
				out[name+"."+k] = true
			}
		}
	}
}

// Both shipped config files must show every Config key (commented out is
// fine) and mention no key Config does not know.
func TestConfigTemplatesMatchConfigStruct(t *testing.T) {
	want := map[string]bool{}
	yamlKeys(reflect.TypeOf(config.Config{}), true, want)

	// Blocks that are maps (site_delays...) have free-form keys.
	structKeys := map[string]bool{}
	for k := range want {
		if p, _, ok := strings.Cut(k, "."); ok {
			structKeys[p] = true
		}
	}

	example, err := os.ReadFile("../config.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"cmd/config_default.yaml": []byte(defaultConfig), "config.example.yaml": example} {
		// Uncommented keys must decode strictly: catches unknown keys and
		// wrong shapes at any depth.
		dec := yaml.NewDecoder(bytes.NewReader(data))
		dec.KnownFields(true)
		var c config.Config
		if err := dec.Decode(&c); err != nil {
			t.Errorf("%s: %v", name, err)
		}

		// Commented-out keys count: "# key:" is a top-level key, "#   key:"
		// or "  key:" belongs to the block above it.
		seen := map[string]bool{}
		top := regexp.MustCompile(`^(?:# ?)?([a-z][a-z_]*):`)
		nested := regexp.MustCompile(`^(?:#\s+|\s+(?:#\s*)?)(?:- )?([a-z][a-z_]*):`)
		parent := ""
		for _, line := range strings.Split(string(data), "\n") {
			if m := top.FindStringSubmatch(line); m != nil {
				parent = m[1]
				seen[parent] = true
			} else if m := nested.FindStringSubmatch(line); m != nil && structKeys[parent] {
				seen[parent+"."+m[1]] = true
			}
		}
		for k := range want {
			if !seen[k] {
				t.Errorf("%s: no entry for config key %q", name, k)
			}
		}
		for k := range seen {
			if !want[k] {
				t.Errorf("%s: key %q is not a Config key", name, k)
			}
		}
	}
}
