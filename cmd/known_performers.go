package cmd

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/Anastylosis/FSS/internal/names"
	"github.com/Anastylosis/FSS/match"
)

// knownPerformers is what a server knows about names: which performer a name
// or an alias means, and which names it cannot decide.
type knownPerformers struct {
	people []targetPerformer
	// owners maps every spelling to people. An ignored performer's aliases are
	// kept apart, so they never make another performer's name ambiguous.
	owners         map[string][]int
	ignoredAliases map[string][]int
	squashed       map[string][]int // owners by squashName
	matcher        *names.Matcher
}

type targetPerformer struct {
	ID, Name string // ID is empty for one the run has yet to create
	Aliases  []string
	// Disambiguation tells this performer from another of the same name, so the
	// name alone does not say which one is meant.
	Disambiguation string
	// Ignored is Stash's "ignore auto tag": never attach by name.
	Ignored bool
	URLs    []string
}

// loadKnownPerformers reads every performer of a server. It only reads.
func loadKnownPerformers(ctx context.Context, t pushTarget, w io.Writer) (*knownPerformers, error) {
	what := fmt.Sprintf("Loading %s performers...", t.Label())
	_, _ = fmt.Fprint(w, what)
	people, err := t.ListPerformers(ctx, func(fetched, total int) {
		_, _ = fmt.Fprintf(w, "\r%s %d / %d", what, fetched, total)
	})
	_, _ = fmt.Fprintln(w)
	if err != nil {
		return nil, fmt.Errorf("loading %s performers: %w", strings.ToLower(t.Label()), err)
	}
	return newKnownPerformers(people), nil
}

func newKnownPerformers(people []targetPerformer) *knownPerformers {
	k := &knownPerformers{owners: map[string][]int{}, ignoredAliases: map[string][]int{}, squashed: map[string][]int{}}
	var known []names.Person
	for _, p := range people {
		k.add(p)
		if !p.Ignored {
			known = append(known, names.Person{Name: p.Name, Aliases: p.Aliases})
		}
	}
	k.matcher = names.New(known)
	return k
}

func (k *knownPerformers) add(p targetPerformer) {
	n := len(k.people)
	k.people = append(k.people, p)
	put := func(m map[string][]int, key string) {
		if list := m[key]; key != "" && (len(list) == 0 || list[len(list)-1] != n) {
			m[key] = append(list, n)
		}
	}
	own := func(name string) {
		for _, key := range performerKeys(name) {
			put(k.owners, key)
		}
		put(k.squashed, squashName(name))
	}
	own(p.Name)
	for _, a := range p.Aliases {
		if !p.Ignored {
			own(a)
			continue
		}
		for _, key := range performerKeys(a) {
			put(k.ignoredAliases, key)
		}
		put(k.ignoredAliases, squashName(a))
	}
}

var (
	letterApostrophes = strings.NewReplacer("\u02bc", "'", "\u02bb", "'")
	nameMarks         = strings.NewReplacer("'", "", "\u2018", "", "\u2019", "", "`", "", "\u00b4", "",
		"-", "", "\u2010", "", "\u2011", "")
)

// performerKeys returns the spellings under which names.New takes two names
// for one person: it merges equal main names, so they have to be told apart
// here.
func performerKeys(name string) []string {
	name = strings.ToLower(letterApostrophes.Replace(name))
	var keys []string
	for _, s := range []string{name, nameMarks.Replace(name)} {
		if key := match.Normalize(s); key != "" && (len(keys) == 0 || keys[0] != key) {
			keys = append(keys, key)
		}
	}
	return keys
}

// owning returns the people a name may mean. Only when none has it does it look
// for one who has it with the words joined otherwise.
func (k *knownPerformers) owning(name string) []int {
	var out []int
	for _, key := range performerKeys(name) {
		for _, n := range k.owners[key] {
			if !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	if len(out) == 0 && !k.ignores(name) {
		out = k.squashed[squashName(name)]
	}
	return out
}

// sameAsAny reports whether a name, such as a tag, may mean one of the people
// in lists, whom the server may not know.
func (k *knownPerformers) sameAsAny(name string, lists ...[]string) bool {
	squashed := squashName(name)
	if squashed == "" {
		return false
	}
	owners := append(slices.Clone(k.owning(name)), k.ignoredAliases[squashed]...)
	return slices.ContainsFunc(slices.Concat(lists...), func(p string) bool {
		return squashName(p) == squashed ||
			slices.ContainsFunc(k.owning(p), func(n int) bool { return slices.Contains(owners, n) })
	})
}

// settledPerformers sorts the names found for one video.
type settledPerformers struct {
	write               []targetPerformer
	possible, ambiguous []string
}

// settle decides which names may be written. A name of two performers is
// ambiguous, and one the server ignores or tells apart by a disambiguation is
// only possible. A name it does not
// know keeps an empty ID, and its first spelling for the rest of the run.
func (k *knownPerformers) settle(found, possible, ambiguous []string) settledPerformers {
	out := settledPerformers{possible: possible, ambiguous: ambiguous}
	seen := map[int]bool{}
	for _, name := range found {
		owners := k.owning(name)
		if len(owners) == 0 {
			if len(performerKeys(name)) == 0 || k.ignores(name) {
				out.possible = appendName(out.possible, name)
				continue
			}
			k.add(targetPerformer{Name: name})
			owners = []int{len(k.people) - 1}
		}
		n := owners[0]
		switch {
		case len(owners) > 1:
			out.ambiguous = appendName(out.ambiguous, name)
		case k.people[n].Ignored, strings.TrimSpace(k.people[n].Disambiguation) != "":
			out.possible = appendName(out.possible, name)
		case !seen[n]:
			seen[n] = true
			out.write = append(out.write, k.people[n])
		}
	}
	out.write = slices.DeleteFunc(out.write, func(p targetPerformer) bool {
		return slices.ContainsFunc(out.ambiguous, func(s string) bool { return match.NormalizeName(s) == match.NormalizeName(p.Name) })
	})
	return out
}

// ignores reports whether a name is an alias of a performer the server ignores.
func (k *knownPerformers) ignores(name string) bool {
	return slices.ContainsFunc(append(performerKeys(name), squashName(name)), func(key string) bool {
		return len(k.ignoredAliases[key]) > 0
	})
}

func appendName(list []string, name string) []string {
	for _, s := range list {
		if match.NormalizeName(s) == match.NormalizeName(name) {
			return list
		}
	}
	return append(list[:len(list):len(list)], name)
}
