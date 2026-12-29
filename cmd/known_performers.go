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
	ignoredAliases map[string]bool
	matcher        *names.Matcher
}

type targetPerformer struct {
	ID, Name string // ID is empty for one the run has yet to create
	Aliases  []string
	// Ignored is Stash's "ignore auto tag": never attach by name.
	Ignored bool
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
	k := &knownPerformers{owners: map[string][]int{}, ignoredAliases: map[string]bool{}}
	var known []names.Person
	seen := map[string]bool{}
	for _, p := range people {
		if seen[p.ID] { // a page can repeat one when names are equal
			continue
		}
		seen[p.ID] = true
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
	own := func(name string) {
		for _, key := range performerKeys(name) {
			if list := k.owners[key]; len(list) == 0 || list[len(list)-1] != n {
				k.owners[key] = append(list, n)
			}
		}
	}
	own(p.Name)
	for _, a := range p.Aliases {
		if !p.Ignored {
			own(a)
			continue
		}
		for _, key := range performerKeys(a) {
			k.ignoredAliases[key] = true
		}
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

// owning returns the people a name may mean.
func (k *knownPerformers) owning(name string) []int {
	var out []int
	seen := map[int]bool{}
	for _, key := range performerKeys(name) {
		for _, n := range k.owners[key] {
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	return out
}

// sameAsAny reports whether a name, such as a tag, may mean one of performers.
func (k *knownPerformers) sameAsAny(name string, performers []string) bool {
	owners := k.owning(name)
	return len(owners) > 0 && slices.ContainsFunc(performers, func(p string) bool {
		return slices.ContainsFunc(k.owning(p), func(n int) bool { return slices.Contains(owners, n) })
	})
}

// settledPerformers sorts the names found for one video.
type settledPerformers struct {
	write               []targetPerformer
	possible, ambiguous []string
}

// settle decides which names may be written. A name of two performers is
// ambiguous, and one the server ignores is only possible. A name it does not
// know keeps an empty ID, and its first spelling for the rest of the run.
func (k *knownPerformers) settle(found, possible, ambiguous []string) settledPerformers {
	out := settledPerformers{possible: possible, ambiguous: ambiguous}
	seen := map[int]bool{}
	for _, name := range found {
		owners := k.owning(name)
		if len(owners) == 0 {
			keys := performerKeys(name)
			if len(keys) == 0 || k.ignores(keys) {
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
		case k.people[n].Ignored:
			out.possible = appendName(out.possible, name)
		case !seen[n]:
			seen[n] = true
			out.write = append(out.write, k.people[n])
		}
	}
	return out
}

func (k *knownPerformers) ignores(keys []string) bool {
	for _, key := range keys {
		if k.ignoredAliases[key] {
			return true
		}
	}
	return false
}

func appendName(list []string, name string) []string {
	for _, s := range list {
		if match.NormalizeName(s) == match.NormalizeName(name) {
			return list
		}
	}
	return append(list[:len(list):len(list)], name)
}
