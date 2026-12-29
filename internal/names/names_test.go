package names

import (
	"fmt"
	"reflect"
	"sync"
	"testing"
)

func people(names ...string) []Person {
	var out []Person
	for _, n := range names {
		out = append(out, Person{Name: n})
	}
	return out
}

func list(s ...string) []string { return s }

func TestFind(t *testing.T) {
	both := people("Hester", "Hester Prynne")
	aliased := []Person{
		{Name: "Hester Prynne", Aliases: []string{"Pearl Harrow", "Hettie", "hester prynne"}},
		{Name: "Ismay Thornquist", Aliases: []string{"Hettie", "Ismay Vale"}},
	}
	tests := []struct {
		name      string
		people    []Person
		text      string
		tags, pos []string
		want      Hits
	}{
		{"longest name only", both, "Hester Prynne at Sea", nil, nil, Hits{Certain: list("Hester Prynne")}},
		{"short name alone", both, "Hester at Sea", nil, nil, Hits{Possible: list("Hester")}},
		{"both present", both, "Hester meets Hester Prynne", nil, nil,
			Hits{Certain: list("Hester Prynne"), Possible: list("Hester")}},
		{"longer name starts with the tag", both, "At Sea", list("hester"), nil, Hits{Possible: list("Hester")}},
		{"longer name ends with the tag", people("Hester", "Prynne Hester"), "At Sea", list("hester"), nil,
			Hits{Possible: list("Hester")}},
		{"longer name blocks a position", both, "Hester - At Sea", nil, list("Hester"), Hits{Possible: list("Hester")}},
		{"longer name merely contains it", people("Hester", "Ada Hester Prynne"), "", list("hester"), nil,
			Hits{Possible: list("Hester")}},
		{"longer name merely contains the position", people("Hester", "Ada Hester Prynne"), "", nil, list("hester"),
			Hits{Certain: list("Hester")}},
		{"own longer alias does not block", []Person{{Name: "Hester", Aliases: []string{"Hester Prynne"}}},
			"At Sea", nil, list("hester"), Hits{Certain: list("Hester")}},

		{"one word in a title", people("Hester"), "Hester at Sea", nil, nil, Hits{Possible: list("Hester")}},
		{"one word as a tag", people("Hester"), "Hester at Sea", list("hester"), nil, Hits{Possible: list("Hester")}},
		{"one word as a position", people("Hester"), "Hester - At Sea", nil, list(" Hester "), Hits{Certain: list("Hester")}},
		{"part of a tag", people("Hester"), "At Sea", list("hester.fans"), nil, Hits{}},
		{"part of a word", people("Hester", "Ada Vale"), "Chesterfield Ada Valent", nil, nil, Hits{}},

		{"run together", people("Hester Prynne"), "hesterprynne_at_sea", nil, nil, Hits{Certain: list("Hester Prynne")}},
		{"run together inside a word", people("Hester Prynne"), "hesterprynnes hesterprynne2", nil, nil, Hits{}},
		{"run together too short", people("Jo Li", "Rose Mary"), "joli rosemary", list("joli"), nil,
			Hits{Possible: list("Jo Li", "Rose Mary")}},
		{"nine letters", people("Abcd Efghi"), "abcdefghi", nil, nil, Hits{Possible: list("Abcd Efghi")}},
		{"ten letters", people("Abcde Fghij"), "abcdefghij", nil, nil, Hits{Certain: list("Abcde Fghij")}},
		{"short name spaced", people("Jo Li"), "Jo Li at Sea", nil, nil, Hits{Certain: list("Jo Li")}},
		{"short name in camelCase", people("Jo Li"), "JoLi - At Sea", nil, nil, Hits{Certain: list("Jo Li")}},
		{"run together shared", people("Annabel Eversley", "Annabele Versley"), "annabeleversley", nil, nil,
			Hits{Ambiguous: list("Annabel Eversley")}},
		{"spaces tell them apart", people("Annabel Eversley", "Annabele Versley"), "Annabele Versley", nil, nil,
			Hits{Certain: list("Annabele Versley")}},
		{"camelCase tells them apart", people("Annabel Eversley", "Annabele Versley"), "AnnabeleVersley", nil, nil,
			Hits{Certain: list("Annabele Versley")}},
		{"joined name is another person's", people("Jane Doe", "JaneDoe"), "JaneDoe at Sea", list("janedoe"), list("JaneDoe"),
			Hits{Certain: list("JaneDoe")}},
		{"joined name listed first", people("JaneDoe", "Jane Doe"), "JaneDoe at Sea", nil, list("JaneDoe"),
			Hits{Certain: list("JaneDoe")}},
		{"spaced name beside a joined one", people("Jane Doe", "JaneDoe"), "Jane Doe at Sea", list("jane.doe"), nil,
			Hits{Certain: list("Jane Doe")}},
		{"camelCase title", people("Hester Prynne"), "HesterPrynneAtSea", nil, nil, Hits{Possible: list("Hester Prynne")}},
		{"camelCase surname", people("Ada Mac"), "Ada MacVale", nil, nil, Hits{Possible: list("Ada Mac")}},
		{"whole word before camelCase part", people("Ada Mac", "Ada MacVale"), "ada.macvale Ada MacVale", nil, nil,
			Hits{Certain: list("Ada MacVale")}},
		{"camelCase part does not use up words", people("Bartholomea Mac", "MacVale Oz"), "Bartholomea MacVale Oz", nil, nil,
			Hits{Certain: list("MacVale Oz")}},

		{"alias", aliased, "Pearl Harrow at Sea", nil, nil, Hits{Certain: list("Hester Prynne")}},
		{"alias and main name", aliased, "Pearl Harrow, Hester Prynne", list("pearl.harrow"), nil,
			Hits{Certain: list("Hester Prynne")}},
		{"shared alias", aliased, "Hettie and Hettie", list("hettie"), list("Hettie"), Hits{Ambiguous: list("Hettie")}},
		{"main name is another's alias", []Person{{Name: "Pearl Harrow"}, {Name: "Hester Prynne", Aliases: []string{"pearl harrow"}}},
			"Pearl Harrow", list("pearl.harrow"), nil, Hits{Ambiguous: list("Pearl Harrow")}},
		{"alias listed before the main name", []Person{{Name: "Hester Prynne", Aliases: []string{"pearl harrow"}}, {Name: "Pearl Harrow"}},
			"pearl harrow", nil, nil, Hits{Ambiguous: list("Pearl Harrow")}},
		{"shared alias inside a longer name", append(people("Hettie Lune"), aliased...), "Hettie Lune", nil, nil,
			Hits{Certain: list("Hettie Lune")}},
		{"shared long name uses up its words",
			[]Person{{Name: "Ada Vale", Aliases: []string{"Miss Ada Vale"}}, {Name: "Una Roe", Aliases: []string{"Miss Ada Vale"}}},
			"Miss Ada Vale", nil, nil, Hits{Ambiguous: list("Miss Ada Vale")}},
		{"same person listed twice", people("Hester Prynne", "hester.prynne"), "Hester Prynne", nil, nil,
			Hits{Certain: list("Hester Prynne")}},

		{"accents and case", people("Zoë Brontée"), "ZOE.BRONTEE at sea", nil, nil, Hits{Certain: list("Zoë Brontée")}},
		{"decomposed accents", people("Zoe Brontee"), "Zoe\u0308 Bronte\u0301e", nil, nil, Hits{Certain: list("Zoe Brontee")}},
		{"hyphen and underscore", people("Hester Prynne"), "at_sea_hester_prynne hester-prynne", nil, nil,
			Hits{Certain: list("Hester Prynne")}},
		{"possessive", people("Hester Prynne"), "Hester Prynne’s Day", nil, nil, Hits{Certain: list("Hester Prynne")}},
		{"apostrophe left out", people("Una O'Dell"), "una.odell", nil, nil, Hits{Certain: list("Una O'Dell")}},
		{"apostrophe as a dot", people("Una O'Dell"), "una.o.dell", nil, nil, Hits{Certain: list("Una O'Dell")}},
		{"other apostrophes", people("Una O'Dell"), "Una OʼDell", nil, nil, Hits{Certain: list("Una O'Dell")}},
		{"apostrophe name is one word", people("O'Dell"), "O'Dell at Sea", nil, nil, Hits{Possible: list("O'Dell")}},
		{"hyphen left out", people("Ada-Mae Vale"), "AdaMae Vale", nil, nil, Hits{Certain: list("Ada-Mae Vale")}},
		{"inner capital", people("Una McVale"), "una mcvale", nil, nil, Hits{Certain: list("Una McVale")}},
		{"cyrillic", people("Анна Ветрова"), "АННА ВЕТРОВА на море", nil, nil, Hits{Certain: list("Анна Ветрова")}},
		{"han run together", people("海野 月子"), "海野月子 - 01", nil, nil, Hits{Certain: list("海野 月子")}},
		{"han one word", people("月子"), "月子 01", nil, nil, Hits{Possible: list("月子")}},

		{"comma separates", people("Anna Lee"), "Anna, Lee and Bo", nil, nil, Hits{}},
		{"dash separates", people("Anna Lee"), "Anna - Lee Shore", nil, nil, Hits{}},
		{"bracket separates", people("Anna Lee"), "[Anna] Lee Shore", nil, nil, Hits{}},
		{"ellipsis separates", people("Anna Lee"), "Anna... Lee Shore", nil, nil, Hits{}},

		{"equal names share a word", people("Mary Anne", "Anne Lune"), "Mary Anne Lune", nil, nil,
			Hits{Possible: list("Mary Anne", "Anne Lune")}},
		{"longer of two that share a word", people("Mary Anne", "Anne Lunette"), "Mary Anne Lunette", nil, nil,
			Hits{Certain: list("Anne Lunette")}},

		{"initial in a title", people("Jane D"), "Jane D Vale", nil, nil, Hits{Possible: list("Jane D")}},
		{"initial as a tag", people("Jane D"), "At Sea", list("jane.d"), nil, Hits{Certain: list("Jane D")}},
		{"two letters in a title", people("Jo"), "Jo at Sea", nil, nil, Hits{}},
		{"two letters as a tag", people("Jo", "X"), "At Sea", list("jo"), list("X"), Hits{Possible: list("X", "Jo")}},
		{"numbers", people("2024", "50 50"), "2024 50 50", list("2024"), nil, Hits{}},
		{"word and number", people("Agent 99"), "Agent 99 at Sea", nil, nil, Hits{Possible: list("Agent 99")}},

		{"order of text, positions, tags", people("Ada Vale", "Una Roe", "Ismay", "Hester Prynne"),
			"Una Roe & Ada Vale", list("hester.prynne", "ada.vale"), list("Ismay"),
			Hits{Certain: list("Una Roe", "Ada Vale", "Ismay", "Hester Prynne")}},
		{"empty input", both, "", list(""), list(" - "), Hits{}},
		{"unusable people", []Person{{Name: " ", Aliases: []string{"Ada Vale"}}, {}}, "Ada Vale", nil, nil, Hits{}},
		{"invalid UTF-8", people("Ada Vale"), "Ada Vale \xff", nil, nil, Hits{Certain: list("Ada Vale")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := New(tt.people).Find(tt.text, tt.tags, tt.pos); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Find = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestNilAndEmptyMatcher(t *testing.T) {
	for _, m := range []*Matcher{nil, {}, New(nil)} {
		if got := m.Find("Hester Prynne", list("hester"), nil); !reflect.DeepEqual(got, Hits{}) {
			t.Errorf("Find = %q, want nothing", got)
		}
	}
}

func TestConcurrentFind(t *testing.T) {
	m := New(people("Hester Prynne", "Hester", "Ada Vale"))
	want := m.Find("AdaVale, Hester", list("hester.prynne"), nil)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 50 {
				if got := m.Find("AdaVale, Hester", list("hester.prynne"), nil); !reflect.DeepEqual(got, want) {
					t.Errorf("Find = %q, want %q", got, want)
				}
			}
		})
	}
	wg.Wait()
}

// many returns n people, all sharing a first name so lookups cannot rely on it.
func many(n int) []Person {
	out := people("Hester Prynne")
	for i := 1; i < n; i++ {
		out = append(out, Person{Name: fmt.Sprintf("Hester Surname%d", i), Aliases: []string{fmt.Sprintf("Alias%d Roe", i)}})
	}
	return out
}

const benchText = "[Studio] Hester Prynne & Hester Surname7 - A Long Day at Sea - 2024-05-06 - 1080p"

func TestLookupsDoNotGrowWithNames(t *testing.T) {
	words, _ := tokenize(benchText)
	_, few := New(many(10)).scan(words)
	_, lots := New(many(10_000)).scan(words)
	if few != lots {
		t.Errorf("%d lookups with 10 people, %d with 10,000", few, lots)
	}
	if lots > 3*len(words) {
		t.Errorf("%d lookups for %d words", lots, len(words))
	}
}

func BenchmarkFind(b *testing.B) {
	for _, n := range []int{100, 10_000} {
		m := New(many(n))
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				m.Find(benchText, nil, nil)
			}
		})
	}
}

func BenchmarkNew(b *testing.B) {
	p := many(10_000)
	for b.Loop() {
		New(p)
	}
}

func TestFindInTitle(t *testing.T) {
	m := New(people("Scarlet Thread", "Hester Prynne"))
	tests := []struct {
		text string
		tags []string
		want Hits
	}{
		{"The Scarlet Thread", nil, Hits{Possible: list("Scarlet Thread")}},
		{"Lost in a Scarlet Thread", nil, Hits{Possible: list("Scarlet Thread")}},
		{"The Scarlet Thread", list("scarlet.thread"), Hits{Certain: list("Scarlet Thread")}},
		{"An Evening With Hester Prynne", nil, Hits{Certain: list("Hester Prynne")}},
		{"Vitamin A - Hester Prynne", nil, Hits{Certain: list("Hester Prynne")}},
	}
	for _, tt := range tests {
		if got := m.FindInTitle(tt.text, tt.tags, nil); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%q %q = %q, want %q", tt.text, tt.tags, got, tt.want)
		}
	}
	if got := m.Find("The Hester Prynne Story", nil, nil).Certain; !reflect.DeepEqual(got, list("Hester Prynne")) {
		t.Errorf("Find = %q", got)
	}
}
