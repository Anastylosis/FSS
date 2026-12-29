package match

import (
	"regexp"
	"strings"

	"github.com/Anastylosis/FSS/models"
)

// sequenceWords maps a word that introduces a sequence number to its canonical
// form. "episode" is absent: sites use it for site-wide numbering.
var sequenceWords = map[string]string{
	"part": "part", "pt": "part",
	"vol": "volume", "volume": "volume",
	"chapter": "chapter",
	"day":     "day",
	"night":   "night",
	"week":    "week",
}

var (
	numberRe        = regexp.MustCompile(`^[0-9]+$`)
	gluedSequenceRe = regexp.MustCompile(`^([a-z]+)([0-9]+)$`)
)

// titleNumbers holds the numbers that tell one title of a series from another.
type titleNumbers struct {
	sequence map[string]map[string]bool // "day" -> {"3"}
	stem     string                     // the title without its trailing number
	trailing string                     // "" when the title does not end in a number
}

func numbersIn(words []string) titleNumbers {
	n := titleNumbers{sequence: map[string]map[string]bool{}}
	add := func(word, number string) {
		kind, ok := sequenceWords[word]
		if !ok {
			return
		}
		if n.sequence[kind] == nil {
			n.sequence[kind] = map[string]bool{}
		}
		n.sequence[kind][trimZeros(number)] = true
	}
	for i, w := range words {
		if m := gluedSequenceRe.FindStringSubmatch(w); m != nil {
			add(m[1], m[2])
		} else if i > 0 && numberRe.MatchString(w) {
			add(words[i-1], w)
		}
	}
	if last := len(words) - 1; last > 0 && numberRe.MatchString(words[last]) {
		n.trailing = trimZeros(words[last])
		n.stem = stripNoise(strings.Join(words[:last], " "))
	}
	return n
}

func trimZeros(s string) string {
	if t := strings.TrimLeft(s, "0"); t != "" {
		return t
	}
	return "0"
}

// conflicts reports whether a and b name different entries of one series:
// "Day 1" and "Day 2", or the same title ending in another number.
func (a titleNumbers) conflicts(b titleNumbers) bool {
	for kind, numbers := range a.sequence {
		others := b.sequence[kind]
		if len(others) == 0 {
			continue
		}
		shared := false
		for number := range numbers {
			shared = shared || others[number]
		}
		if !shared {
			return true
		}
	}
	return a.trailing != "" && b.trailing != "" && a.trailing != b.trailing && a.stem == b.stem
}

func filterByNumbers(scenes []models.Scene, file titleNumbers) []models.Scene {
	var out []models.Scene
	conflicts := map[string]bool{}
	for _, s := range scenes {
		conflict, known := conflicts[s.Title]
		if !known {
			conflict = file.conflicts(numbersIn(strings.Fields(Normalize(s.Title))))
			conflicts[s.Title] = conflict
		}
		if !conflict {
			out = append(out, s)
		}
	}
	return out
}
