package cmd

import (
	"fmt"
	"hash/maphash"
	"net/url"
	"slices"
	"sort"
	"strings"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

// minDuplicateScenes and duplicateOverlap are what the scene-overlap signal
// asks of a pair: a model page that is a subset of the studio's listing, or a
// small studio, must not read as a duplicate. See docs/usage.md#fss-doctor.
const (
	minDuplicateScenes = 5
	duplicateOverlap   = 0.9
)

// Reasons of a duplicate group.
const (
	dupIdentity = "identity"
	dupScenes   = "scenes"
)

// doctorDuplicate is one set of stored studio keys that are really one studio.
type doctorDuplicate struct {
	Reason string   `json:"reason"`
	URLs   []string `json:"urls"`
	// Shared is, for reason "scenes", the live scenes two of the keys have in
	// common (the smallest such overlap among the flagged pairs); absent for
	// "identity", which reads no scenes.
	Shared int `json:"shared,omitempty"`
}

// duplicateScan is the studios and counts the signals read.
type duplicateScan struct {
	studios []models.Studio
	counts  map[string]int
	// refs streams every live scene's studio URL, site ID and ID.
	refs func(fn func(studioURL, siteID, id string) error) error
}

// duplicateStudios finds studios stored under more than one key. The first
// result is the text detail; the duplicates are empty when there is nothing
// to report.
func duplicateStudios(c *config.Config) (string, []doctorDuplicate) {
	db, _, err := openConfiguredDB(c, false)
	if err != nil || db == nil {
		return "", nil // the SQLite check reports an unopenable database
	}
	defer func() { _ = db.Close() }()
	studios, err := db.ListStudios()
	if err != nil {
		return "", nil
	}
	counts, err := db.SceneCounts()
	if err != nil {
		return "", nil
	}
	scan := duplicateScan{studios: studios, counts: counts, refs: db.LiveSceneRefs}
	dups, err := scan.find()
	if err != nil {
		return "could not read scenes: " + err.Error(), nil
	}
	if len(dups) == 0 {
		return "", nil
	}
	return duplicatesDetail(dups, studios, counts), dups
}

// duplicatesCheck adds the "studios stored twice" check when there is
// something to report; set attaches the groups to the check just added.
func duplicatesCheck(c *config.Config, checkS func(string, func() (string, string)), set func([]doctorDuplicate)) {
	detail, dups := duplicateStudios(c)
	if detail == "" {
		return
	}
	checkS("studios stored twice", func() (string, string) { return detail, statusWarn })
	set(dups)
}

func (d duplicateScan) find() ([]doctorDuplicate, error) {
	out := d.byIdentity()
	more, err := d.byScenes()
	if err != nil {
		return nil, err
	}
	for _, g := range more {
		if !coveredBy(out, g.URLs) {
			out = append(out, g)
		}
	}
	return out, nil
}

// coveredBy reports whether urls all sit in one identity group already.
func coveredBy(groups []doctorDuplicate, urls []string) bool {
	for _, g := range groups {
		if g.Reason != dupIdentity {
			continue
		}
		in := map[string]bool{}
		for _, u := range g.URLs {
			in[u] = true
		}
		all := true
		for _, u := range urls {
			all = all && in[u]
		}
		if all {
			return true
		}
	}
	return false
}

// byIdentity groups keys whose scraper names the same studio for them.
func (d duplicateScan) byIdentity() []doctorDuplicate {
	// ForURL runs every scraper's matcher; only the few scrapers that can
	// name an identity are tried first, so a store of 100,000 keys does not
	// pay for all of them on each.
	var idfs []scraper.StudioScraper
	for _, sc := range scraper.All() {
		if _, ok := sc.(studioIdentifier); ok {
			idfs = append(idfs, sc)
		}
	}
	groups := map[string][]string{}
	for _, s := range d.studios {
		if !slices.ContainsFunc(idfs, func(sc scraper.StudioScraper) bool { return sc.MatchesURL(s.URL) }) {
			continue
		}
		sc, err := scraper.ForURL(s.URL)
		if err != nil {
			continue
		}
		idf, ok := sc.(studioIdentifier)
		if !ok {
			continue
		}
		if id := idf.StudioIdentity(s.URL); id != "" {
			k := sc.ID() + "\x00" + id
			groups[k] = append(groups[k], s.URL)
		}
	}
	var out []doctorDuplicate
	for _, urls := range groups {
		if len(urls) > 1 {
			sort.Strings(urls)
			out = append(out, doctorDuplicate{Reason: dupIdentity, URLs: urls})
		}
	}
	sortDuplicates(out)
	return out
}

// hostOf is the host a key is stored under, without a leading www.
func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
}

// maxSceneFanout is how many keys may hold one scene before it stops
// counting towards pairs. A true two-key duplicate shares nearly all of its
// scenes, so one scene on nine or more keys can only hide a pair whose
// shared scenes are mostly on nine or more keys, which is a studio stored
// under nine spellings, not a pair; and it keeps a scene stored under
// thousands of keys from costing a pair per combination.
const maxSceneFanout = 8

// byScenes groups keys on one host whose live scenes (site ID and ID) are
// nearly the same set. One pass over the scene refs builds, per scene, the
// keys holding it (the host is part of the hash, so holders share a host);
// shared scenes are then counted only for keys that share at least one.
func (d duplicateScan) byScenes() ([]doctorDuplicate, error) {
	idx := map[string]int32{}
	var urls []string
	var hosts []string
	for _, s := range d.studios {
		if h := hostOf(s.URL); h != "" && d.counts[s.URL] >= minDuplicateScenes {
			idx[s.URL] = int32(len(urls))
			urls = append(urls, s.URL)
			hosts = append(hosts, h)
		}
	}
	one := map[uint64]int32{}
	many := map[uint64][]int32{}
	over := map[uint64]bool{}
	var seed = maphash.MakeSeed()
	var h maphash.Hash
	h.SetSeed(seed)
	err := d.refs(func(u, site, id string) error {
		i, ok := idx[u]
		if !ok {
			return nil
		}
		h.Reset()
		_, _ = h.WriteString(hosts[i])
		_ = h.WriteByte(0)
		_, _ = h.WriteString(site)
		_ = h.WriteByte(0)
		_, _ = h.WriteString(id)
		k := h.Sum64()
		switch first, seen := one[k]; {
		case over[k]:
		case !seen:
			one[k] = i
		case many[k] != nil:
			if len(many[k]) == maxSceneFanout {
				delete(many, k)
				over[k] = true
			} else {
				many[k] = append(many[k], i)
			}
		case first != i:
			many[k] = []int32{first, i}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	shared := map[studioPair]int{}
	for _, hs := range many {
		for x, a := range hs {
			for _, b := range hs[x+1:] {
				shared[studioPair{min(a, b), max(a, b)}]++
			}
		}
	}
	return groupOverlaps(urls, d.counts, shared), nil
}

type studioPair struct{ a, b int32 }

// groupOverlaps joins the pairs that each share duplicateOverlap of both
// keys' live scenes into groups; shared holds the scene count per pair.
func groupOverlaps(urls []string, counts map[string]int, shared map[studioPair]int) []doctorDuplicate {
	parent := map[int32]int32{}
	var find func(int32) int32
	find = func(x int32) int32 {
		if p, ok := parent[x]; ok && p != x {
			parent[x] = find(p)
			return parent[x]
		}
		parent[x] = x
		return x
	}
	var flagged []studioPair
	for p, n := range shared {
		if float64(n) < duplicateOverlap*float64(counts[urls[p.a]]) || float64(n) < duplicateOverlap*float64(counts[urls[p.b]]) {
			continue
		}
		parent[find(p.a)] = find(p.b)
		flagged = append(flagged, p)
	}
	members := map[int32][]string{}
	for i := range parent {
		r := find(i)
		members[r] = append(members[r], urls[i])
	}
	smallest := map[int32]int{}
	for _, p := range flagged {
		r := find(p.a)
		if n := shared[p]; smallest[r] == 0 || n < smallest[r] {
			smallest[r] = n
		}
	}
	var out []doctorDuplicate
	for r, us := range members {
		sort.Strings(us)
		out = append(out, doctorDuplicate{Reason: dupScenes, URLs: us, Shared: smallest[r]})
	}
	sortDuplicates(out)
	return out
}

func sortDuplicates(d []doctorDuplicate) {
	sort.Slice(d, func(i, j int) bool { return d[i].URLs[0] < d[j].URLs[0] })
}

// duplicatesDetail lists each group with its keys' scene counts and last
// scrape, and what to do about it.
func duplicatesDetail(dups []doctorDuplicate, studios []models.Studio, counts map[string]int) string {
	last := map[string]string{}
	for _, s := range studios {
		last[s.URL] = "never scraped"
		if s.LastScrapedAt != nil {
			last[s.URL] = "last scraped " + s.LastScrapedAt.UTC().Format("2006-01-02")
		}
	}
	lines := make([]string, len(dups))
	for i, g := range dups {
		parts := make([]string, len(g.URLs))
		for j, u := range g.URLs {
			parts[j] = fmt.Sprintf("%s (%d scenes, %s)", u, counts[u], last[u])
		}
		why := "the same studio"
		if g.Reason == dupScenes {
			why = fmt.Sprintf("the same scenes, at least %d shared", g.Shared)
		}
		lines[i] = why + ": " + strings.Join(parts, "; ")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d studio(s) stored under more than one URL; fss never merges or deletes them", len(dups))
	writeFlags(&b, "", lines)
	b.WriteString("\n    keep the URL to scrape from now on; preview removing the other with `fss forget <url>`, then add --apply")
	return b.String()
}
