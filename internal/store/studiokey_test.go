package store

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/models"
)

var (
	_ Store = (*Flat)(nil)
	_ Store = (*SQLite)(nil)
)

// A StudioKey must be impossible to build outside this package without
// KeyFor: no string conversion and no exported field to set.
func TestStudioKeyOnlyComesFromKeyFor(t *testing.T) {
	kt := reflect.TypeOf(StudioKey{})
	if kt.Kind() != reflect.Struct {
		t.Fatalf("StudioKey is a %s; a named string would accept StudioKey(raw) from any package", kt.Kind())
	}
	if reflect.TypeOf("").ConvertibleTo(kt) {
		t.Error("a string converts to StudioKey")
	}
	for i := 0; i < kt.NumField(); i++ {
		if f := kt.Field(i); f.IsExported() {
			t.Errorf("StudioKey has exported field %s", f.Name)
		}
	}
}

// Every Store method that names a studio takes a StudioKey, so a method added
// later with a raw URL parameter fails here rather than storing under a
// non-canonical spelling. Other string parameters are pinned per method.
func TestStoreMethodsTakeStudioKey(t *testing.T) {
	for _, p := range studioKeyProblems(reflect.TypeOf((*Store)(nil)).Elem()) {
		t.Error(p)
	}

	// The rule itself must catch the shapes it exists for.
	type rawURL interface{ Get(url string) error }
	type rawStudio interface{ Put(s models.Studio) error }
	type extraString interface {
		Lock(k StudioKey, url string) error
	}
	for _, bad := range []reflect.Type{
		reflect.TypeOf((*rawURL)(nil)).Elem(),
		reflect.TypeOf((*rawStudio)(nil)).Elem(),
		reflect.TypeOf((*extraString)(nil)).Elem(),
	} {
		if len(studioKeyProblems(bad)) == 0 {
			t.Errorf("studioKeyProblems accepts %v", bad)
		}
	}
}

func studioKeyProblems(iface reflect.Type) []string {
	otherStrings := map[string]int{
		"MarkDeleted": 1, // siteID
		"Export":      2, // format, path
	}
	keyT := reflect.TypeOf(StudioKey{})
	strT := reflect.TypeOf("")
	studioT := reflect.TypeOf(models.Studio{})

	var out []string
	for i := 0; i < iface.NumMethod(); i++ {
		m := iface.Method(i)
		keys, strs, studios := 0, 0, 0
		for j := 0; j < m.Type.NumIn(); j++ {
			switch m.Type.In(j) {
			case keyT:
				keys++
			case strT:
				strs++
			case studioT:
				studios++
			}
		}
		if strs == 0 && studios == 0 && keys == 0 {
			continue // names no studio, e.g. ListStudios
		}
		if keys != 1 {
			out = append(out, fmt.Sprintf("%s takes %d StudioKey parameters, want 1", m.Name, keys))
		}
		if want := otherStrings[m.Name]; strs != want {
			out = append(out, fmt.Sprintf("%s takes %d string parameters, want %d: a studio URL must be a StudioKey (pin any other string here)", m.Name, strs, want))
		}
	}
	return out
}

// UpsertStudio stores under its key, whatever studio.URL says.
func TestUpsertStudioKeyWinsOverStudioURL(t *testing.T) {
	s := newTestDB(t)
	now := time.Now().UTC().Truncate(time.Second)
	if err := s.UpsertStudio(KeyFor("http://a.example.com/"), models.Studio{URL: "https://b.example.com", SiteID: "x", AddedAt: now}); err != nil {
		t.Fatal(err)
	}
	studios, err := s.ListStudios()
	if err != nil {
		t.Fatal(err)
	}
	if len(studios) != 1 || studios[0].URL != "https://a.example.com" {
		t.Errorf("studios = %+v, want one row at https://a.example.com", studios)
	}
}

// Rows stored under canonical keys must stay reachable: a key built from a
// stored URL is that URL.
func TestKeyForRoundTripsStoredURLs(t *testing.T) {
	for _, raw := range []string{
		"http://www.example.com/",
		"https://WWW.Example.com:443/Studio/",
		"https://example.com/a//",
		"https://example.com/a%2Fb?x=1#frag",
		"not a url",
		"",
	} {
		k := KeyFor(raw)
		if again := KeyFor(k.String()); again != k {
			t.Errorf("KeyFor(%q) = %q, but KeyFor of that = %q", raw, k, again)
		}
	}
	if KeyFor("") != (StudioKey{}) {
		t.Errorf("the zero StudioKey differs from KeyFor(\"\")")
	}
	if got := KeyFor("http://Example.com/x/").String(); got != "https://example.com/x" {
		t.Errorf("KeyFor = %q, want https://example.com/x", got)
	}
}
