// Package works groups the listings of one work across the stores that sell
// it, and links the videos of a library to those works. It compares stored
// scenes only and never guesses by similarity: see docs/catalog.md.
package works

import (
	"cmp"
	"html"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/output"
)

// Options says what is known about the scenes beside their own fields.
type Options struct {
	// WholeMinutes holds the stores whose durations are rounded, as
	// WholeMinuteStores finds them; nil looks at the scenes given.
	WholeMinutes map[string]bool
	// OneOwner says that all scenes are one creator's or studio's. Otherwise a
	// title joins two stores only when they share an owner or a name.
	OneOwner bool
	// Owner names the creator a store belongs to, or is "" when unknown.
	Owner func(studioURL string) string
	// Names are further names of the scenes' people and studios, such as the
	// scope they were chosen by.
	Names []string
}

// Work is one work and every listing of it.
type Work struct {
	Title string
	// Date is the earliest one any listing gives, or zero.
	Date time.Time
	// Duration is in seconds, 0 when no listing gives one.
	Duration int
	// Listings holds one scene per listing, in the order given. A listing
	// stored more than once is represented by its live, newest copy.
	Listings []models.Scene
	// Hidden is true when no listing has a title that can be compared: starred
	// out, or without a letter or digit.
	Hidden bool
	// Common is true when so many listings have this title that it names none.
	Common bool

	names   []string
	lengths []length
	within  []string // NameKeys to look for inside other names
	unsure  []int    // indexes into Catalogue.groups
}

// Gone reports a work that its stores no longer list, by their own record.
func (w *Work) Gone() bool {
	return !slices.ContainsFunc(w.Listings, func(sc models.Scene) bool { return sc.DeletedAt == nil })
}

type length struct {
	seconds      float64
	wholeMinutes bool
}

// Catalogue is the grouped works, ready to link videos to.
type Catalogue struct {
	Works []Work
	// NotVideo counts the scenes left out because they are audio or files.
	NotVideo int

	scope   []string // nameKeys of Options.Names
	groups  [][]int  // works of one title that cannot be told apart
	byURL   map[string][]int
	byID    map[string][]int
	byTitle map[string][]int
	byPeel  map[string][]int // titles without the names in front
	byStep  map[string][]int // titles without "step" before a family word
	byLoose map[string][]int // titles as looseKey compares them
}

// commonTitle is how many listings may share a title before it names none of
// them.
const commonTitle = 50

// The tolerances, in seconds. A store that rounds to the minute rounds either
// way.
const (
	exactSeconds  = 15
	minuteSeconds = 60
	looseSeconds  = 120
	looseShare    = 0.10
	shortShare    = 0.25
)

// agree reports two lengths that confirm each other.
func agree(a, b float64, wholeMinutes bool) bool {
	diff := math.Abs(a - b)
	if wholeMinutes {
		return diff <= minuteSeconds
	}
	return diff <= min(exactSeconds, shortShare*max(a, b))
}

// near reports two lengths that do not contradict each other: another intro or
// trailer makes that much difference.
func near(a, b float64, wholeMinutes bool) bool {
	return agree(a, b, wholeMinutes) || math.Abs(a-b) <= min(looseSeconds, looseShare*max(a, b))
}

// WholeMinuteStores finds the stores, by canonical studio URL, that give every
// duration in whole minutes. One scene proves nothing.
func WholeMinuteStores(scenes []models.Scene) map[string]bool {
	known, exact := map[string]int{}, map[string]bool{}
	for i := range scenes {
		if d := scenes[i].Duration; d > 0 {
			u := output.CanonicalStudioURL(scenes[i].StudioURL)
			known[u]++
			exact[u] = exact[u] || d%60 != 0
		}
	}
	out := map[string]bool{}
	for u, n := range known {
		if n > 1 && !exact[u] {
			out[u] = true
		}
	}
	return out
}

// notVideoFormats are the formats of listings without a picture. Clips4Sale
// calls its audio files OTHER.
var notVideoFormats = map[string]bool{
	"OTHER": true, "MP3": true, "WAV": true, "M4A": true, "AAC": true, "FLAC": true, "OGG": true, "AUDIO": true,
	"PDF": true, "ZIP": true, "JPG": true, "JPEG": true, "PNG": true,
}

// builder holds what Group works out about each scene.
type builder struct {
	o       Options
	scenes  []models.Scene
	titles  []title
	keys    []string
	stores  []string // canonical studio URLs
	parent  []int
	low     []int // per root: the durations known in its set
	high    []int
	minutes map[string]bool
	unsure  map[int][]int   // scene to groups
	groups  [][]int         // of scenes
	common  map[string]bool // title keys
}

// Group finds the works in scenes.
func Group(scenes []models.Scene, o Options) *Catalogue {
	c := &Catalogue{
		byURL: map[string][]int{}, byID: map[string][]int{}, byTitle: map[string][]int{},
		byPeel: map[string][]int{}, byStep: map[string][]int{}, byLoose: map[string][]int{},
	}
	for _, n := range o.Names {
		if k := nameKey(n); k != "" {
			c.scope = append(c.scope, k)
		}
	}
	b := &builder{o: o, minutes: o.WholeMinutes, unsure: map[int][]int{}, common: map[string]bool{}}
	if b.minutes == nil {
		b.minutes = WholeMinuteStores(scenes)
	}
	for _, sc := range scenes {
		if notVideoFormats[strings.ToUpper(strings.TrimSpace(sc.Format))] {
			c.NotVideo++
			continue
		}
		i := len(b.scenes)
		t := parseTitle(sc.Title)
		b.scenes = append(b.scenes, sc)
		b.titles, b.keys = append(b.titles, t), append(b.keys, t.key())
		b.stores = append(b.stores, output.CanonicalStudioURL(sc.StudioURL))
		b.parent = append(b.parent, i)
		b.low, b.high = append(b.low, max(sc.Duration, 0)), append(b.high, max(sc.Duration, 0))
	}
	b.joinIdentities()
	b.joinTitles()
	b.fill(c)
	return c
}

func (b *builder) find(i int) int {
	for b.parent[i] != i {
		b.parent[i] = b.parent[b.parent[i]]
		i = b.parent[i]
	}
	return i
}

func (b *builder) join(i, j int) {
	i, j = b.find(i), b.find(j)
	if i == j {
		return
	}
	if j < i {
		i, j = j, i
	}
	b.parent[j] = i
	b.high[i] = max(b.high[i], b.high[j])
	if b.low[i] == 0 || b.low[j] > 0 && b.low[j] < b.low[i] {
		b.low[i] = b.low[j]
	}
}

func (b *builder) whole(i int) bool { return b.minutes[b.stores[i]] }

// joinIdentities joins the copies of one listing, and listings that name the
// same entry of a metadata server.
func (b *builder) joinIdentities() {
	first := map[string]int{}
	join := func(key string, i int, same func(i, j int) bool) {
		if j, ok := first[key]; !ok {
			first[key] = i
		} else if same == nil || same(i, j) {
			b.join(i, j)
		}
	}
	for i := range b.scenes {
		sc := &b.scenes[i]
		if sc.ID != "" {
			// An id counts within its site, and a network can have several.
			id := sc.SiteID + "\x00" + sc.ID + "\x00"
			join("store\x00"+id+b.stores[i], i, nil)
			if p, ok := parseURL(sc.URL); ok {
				join("host\x00"+id+p.host, i, nil)
			}
		}
		if u := b.listingURL(i); u != "" {
			join("url\x00"+u, i, func(i, j int) bool { return b.keys[i] != "" && b.keys[i] == b.keys[j] })
		}
		for src, id := range sc.ExternalIDs {
			if id != "" {
				join("external\x00"+src+"\x00"+id, i, func(i, j int) bool {
					di, dj := float64(b.scenes[i].Duration), float64(b.scenes[j].Duration)
					return di <= 0 || dj <= 0 || near(di, dj, b.whole(i) || b.whole(j))
				})
			}
		}
	}
}

// listingURL is the key of the scene's own page, or "" when it has none: some
// scrapers only have the store's address to give.
func (b *builder) listingURL(i int) string {
	p, ok := parseURL(b.scenes[i].URL)
	if !ok || len(p.segments) == 0 && p.query == "" || p.key() == URLKey(b.scenes[i].StudioURL) {
		return ""
	}
	return p.key()
}

func (b *builder) joinTitles() {
	buckets := map[string][]int{}
	var order []string
	for i, k := range b.keys {
		if k == "" {
			continue
		}
		if len(buckets[k]) == 0 {
			order = append(order, k)
		}
		buckets[k] = append(buckets[k], i)
	}
	for _, k := range order {
		b.common[k] = len(b.products(buckets[k])) > commonTitle
	}
	for _, k := range order {
		if len(buckets[k]) < 2 {
			continue
		}
		for _, same := range b.byOwner(buckets[k]) {
			b.joinByDuration(same)
		}
	}
}

// byOwner splits scenes of one title into those of people who have something
// to do with each other: two creators may well use the same title.
func (b *builder) byOwner(list []int) [][]int {
	if b.o.OneOwner {
		return [][]int{list}
	}
	parent := make([]int, len(list))
	for i := range parent {
		parent[i] = i
	}
	find := func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	first := map[string]int{}
	for n, i := range list {
		for _, tok := range b.owners(i) {
			if m, ok := first[tok]; ok {
				a, z := find(n), find(m)
				parent[max(a, z)] = min(a, z)
			} else {
				first[tok] = n
			}
		}
	}
	at := map[int]int{}
	var out [][]int
	for n, i := range list {
		r := find(n)
		pos, ok := at[r]
		if !ok {
			pos = len(out)
			at[r], out = pos, append(out, nil)
		}
		out[pos] = append(out[pos], i)
	}
	return out
}

func (b *builder) owners(i int) []string {
	out := []string{"store " + b.stores[i]}
	if b.o.Owner != nil {
		if o := b.o.Owner(b.scenes[i].StudioURL); o != "" {
			out = append(out, "owner "+o)
		}
	}
	for _, n := range sceneNames(&b.scenes[i]) {
		out = append(out, "name "+n)
	}
	return out
}

func sceneNames(sc *models.Scene) []string {
	var out []string
	for _, n := range append([]string{sc.Studio}, sc.Performers...) {
		if k := nameKey(n); k != "" {
			out = append(out, k)
		}
	}
	return out
}

// product is what one or more stores sell as one thing: scenes joined so far.
type product struct {
	scene     int      // one of its scenes
	stores    []string // that list it
	low, high float64  // the durations known, or 0
	whole     bool     // one of the stores rounds to minutes
}

func (p product) sharesStore(q product) bool {
	return slices.ContainsFunc(p.stores, func(s string) bool { return slices.Contains(q.stores, s) })
}

// products returns what the scenes of list are joined to by now, in order.
func (b *builder) products(list []int) []product {
	at := map[int]int{}
	var out []product
	for _, i := range list {
		r := b.find(i)
		n, ok := at[r]
		if !ok {
			n = len(out)
			at[r] = n
			out = append(out, product{scene: i, low: float64(b.low[r]), high: float64(b.high[r])})
		}
		p := &out[n]
		p.whole = p.whole || b.whole(i)
		if !slices.Contains(p.stores, b.stores[i]) {
			p.stores = append(p.stores, b.stores[i])
		}
	}
	return out
}

// joinByDuration joins scenes of one title and owner whose durations fit. Two
// ids in one store are two things for sale, unless their lengths are the same.
// Where it cannot tell, it keeps them apart and notes that they may be one work.
func (b *builder) joinByDuration(list []int) {
	if len(b.products(list)) > commonTitle {
		return // the title says nothing
	}
	b.joinWithinStores(list)
	b.joinAcrossStores(list)

	var known, unknown []product
	inStore := map[string]int{}
	for _, p := range b.products(list) {
		if p.low > 0 {
			known = append(known, p)
		} else {
			unknown = append(unknown, p)
		}
		for _, s := range p.stores {
			inStore[s]++
		}
	}
	slices.SortStableFunc(known, func(p, q product) int { return cmp.Compare(p.low, q.low) })

	several := len(known) > 1
	for _, n := range inStore {
		several = several || n > 1
	}
	if len(unknown) == 0 {
		for n := 1; n < len(known); n++ {
			from := n - 1
			for n < len(known) && near(known[n-1].high, known[n].low, known[n-1].whole || known[n].whole) {
				n++
			}
			b.doubt(known[from:n])
		}
		return
	}
	if distinctive(b.titles[list[0]].words) {
		first := -1
		if !several && len(known) == 1 {
			first = known[0].scene
		}
		for _, p := range unknown {
			switch {
			case slices.ContainsFunc(p.stores, func(s string) bool { return inStore[s] > 1 }):
			case first < 0:
				first = p.scene
			default:
				b.join(first, p.scene)
			}
		}
	}
	b.doubt(append(known, unknown...))
}

func (b *builder) doubt(list []product) {
	if len(list) < 2 {
		return
	}
	var group []int
	for _, p := range list {
		b.unsure[p.scene] = append(b.unsure[p.scene], len(b.groups))
		group = append(group, p.scene)
	}
	b.groups = append(b.groups, group)
}

func (b *builder) joinWithinStores(list []int) {
	known := b.products(list)
	slices.SortStableFunc(known, func(p, q product) int { return cmp.Compare(p.low, q.low) })
	last := map[string]product{} // the shortest of those joined
	for _, p := range known {
		for _, s := range p.stores {
			if q, ok := last[s]; ok && q.low > 0 && agree(q.low, p.high, false) {
				b.join(q.scene, p.scene)
				continue
			}
			last[s] = p
		}
	}
}

// joinAcrossStores joins what different stores sell, the closest lengths first.
// If two in one store fit equally well, neither is taken.
func (b *builder) joinAcrossStores(list []int) {
	products := b.products(list)
	type pair struct {
		p, q   int
		agrees bool
		diff   float64
	}
	fit := func(p, q product) (agrees bool, diff float64, ok bool) {
		if p.low == 0 || q.low == 0 || p.sharesStore(q) {
			return false, 0, false
		}
		low, high, whole := min(p.low, q.low), max(p.high, q.high), p.whole || q.whole
		return agree(low, high, whole), high - low, near(low, high, whole)
	}
	// rival reports another product, in a store of q, that fits p as well.
	rival := func(p, q int) bool {
		agrees, diff, _ := fit(products[p], products[q])
		return slices.ContainsFunc(products, func(o product) bool {
			if o.scene == products[q].scene || !o.sharesStore(products[q]) {
				return false
			}
			a, d, ok := fit(products[p], o)
			rounded := a && agrees && (products[p].whole || o.whole || products[q].whole)
			return ok && a == agrees && (d == diff || rounded)
		})
	}
	var pairs []pair
	for p := range products {
		for q := range p {
			if agrees, diff, ok := fit(products[q], products[p]); ok && !rival(p, q) && !rival(q, p) {
				pairs = append(pairs, pair{q, p, agrees, diff})
			}
		}
	}
	slices.SortStableFunc(pairs, func(x, y pair) int {
		if x.agrees != y.agrees {
			return btoi(y.agrees) - btoi(x.agrees)
		}
		return cmp.Compare(x.diff, y.diff)
	})
	root := make([]int, len(products))
	for i := range root {
		root[i] = i
	}
	for _, x := range pairs {
		p, q := root[x.p], root[x.q]
		if _, _, ok := fit(products[p], products[q]); p == q || !ok {
			continue
		}
		b.join(products[p].scene, products[q].scene)
		a, z := &products[p], products[q]
		a.low, a.high, a.whole = min(a.low, z.low), max(a.high, z.high), a.whole || z.whole
		a.stores = append(a.stores, z.stores...)
		for i := range root {
			if root[i] == q {
				root[i] = p
			}
		}
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// fill turns the joined scenes into works and indexes them.
func (b *builder) fill(c *Catalogue) {
	at := make([]int, len(b.scenes))
	members := [][]int{}
	for i := range b.scenes {
		r := b.find(i)
		if r == i {
			at[i] = len(members)
			members = append(members, nil)
		}
		at[i] = at[r]
		members[at[r]] = append(members[at[r]], i)
	}
	c.Works = make([]Work, len(members))
	for n, m := range members {
		b.work(&c.Works[n], m)
		b.index(c, n, m)
	}
	for _, g := range b.groups {
		var ws []int
		seen := map[int]bool{}
		for _, i := range g {
			if w := at[i]; !seen[w] {
				seen[w] = true
				ws = append(ws, w)
			}
		}
		if len(ws) > 1 {
			for _, w := range ws {
				c.Works[w].unsure = append(c.Works[w].unsure, len(c.groups))
			}
			c.groups = append(c.groups, ws)
		}
	}
}

func (b *builder) work(w *Work, members []int) {
	w.Hidden = true
	seenName, seenLength := map[string]bool{}, map[length]bool{}
	best := members[0]
	for _, i := range members {
		sc := &b.scenes[i]
		if b.keys[i] != "" {
			w.Hidden = false
		}
		w.Common = w.Common || b.common[b.keys[i]]
		if realDate(sc.Date) && (w.Date.IsZero() || sc.Date.Before(w.Date)) {
			w.Date = sc.Date
		}
		if b.betterTitle(i, best) {
			best = i
		}
		if sc.Duration > 0 {
			l := length{float64(sc.Duration), b.whole(i)}
			if !seenLength[l] {
				seenLength[l] = true
				w.lengths = append(w.lengths, l)
			}
			// Seconds say more than a rounded minute.
			if w.Duration == 0 || w.Duration%60 == 0 && !l.wholeMinutes {
				w.Duration = sc.Duration
			}
		}
		for _, n := range sceneNames(sc) {
			if !seenName[n] {
				seenName[n] = true
				w.names = append(w.names, n)
			}
		}
	}
	w.Title = html.UnescapeString(html.UnescapeString(b.scenes[best].Title))
	w.Listings = b.listings(members)
}

// betterTitle prefers a title that is not starred out, then the earliest dated.
// An undated listing is never the earliest.
func (b *builder) betterTitle(i, best int) bool {
	if (b.keys[i] != "") != (b.keys[best] != "") {
		return b.keys[i] != ""
	}
	di, db := b.scenes[i].Date, b.scenes[best].Date
	if realDate(di) != realDate(db) {
		return realDate(di)
	}
	return di.Before(db)
}

// realDate leaves out the zero date and the epoch some sites give for one.
func realDate(t time.Time) bool { return t.Year() > 1970 }

// listings keeps one copy of each listing.
func (b *builder) listings(members []int) []models.Scene {
	at := map[string]int{}
	var out []models.Scene
	for _, i := range members {
		sc := b.scenes[i]
		key := sc.SiteID + "\x00" + sc.ID
		if sc.ID == "" {
			key = URLKey(sc.URL)
		}
		n, ok := at[key]
		if !ok {
			at[key] = len(out)
			out = append(out, sc)
			continue
		}
		old := &out[n]
		date := old.Date
		if realDate(sc.Date) && (!realDate(date) || sc.Date.Before(date)) {
			date = sc.Date
		}
		if live, was := sc.DeletedAt == nil, old.DeletedAt == nil; live && !was || live == was && sc.ScrapedAt.After(old.ScrapedAt) {
			*old = sc
		}
		old.Date = date
	}
	return out
}

func add(m map[string][]int, key string, w int) {
	if key == "" {
		return
	}
	if l := m[key]; len(l) == 0 || l[len(l)-1] != w {
		m[key] = append(l, w)
	}
}

func (b *builder) index(c *Catalogue, w int, members []int) {
	names := append(slices.Clone(c.scope), c.Works[w].names...)
	for _, i := range members {
		if u := b.listingURL(i); u != "" {
			add(c.byURL, u, w)
			p, _ := parseURL(b.scenes[i].URL)
			add(c.byID, p.idKey(b.scenes[i].ID), w)
		}
		if b.keys[i] == "" {
			continue
		}
		words := b.titles[i].words
		add(c.byTitle, b.keys[i], w)
		if k := joinWords(withoutStep(words)); distinctive(withoutStep(words)) && !slices.Contains(c.Works[w].within, k) {
			c.Works[w].within = append(c.Works[w].within, k)
		}
		if step := joinWords(withoutStep(words)); step != b.keys[i] {
			add(c.byStep, step, w)
		}
		if rest := peelNames(words, names); rest != nil {
			add(c.byPeel, joinWords(rest), w)
			add(c.byLoose, looseKey(rest), w)
		}
		add(c.byLoose, looseKey(words), w)
	}
}

// Unsure returns the other works of the same title that may be the same as w,
// because a duration is missing or falls between two.
func (c *Catalogue) Unsure(w int) []int {
	var out []int
	for _, g := range c.Works[w].unsure {
		for _, o := range c.groups[g] {
			if o != w {
				out = append(out, o)
			}
		}
	}
	return out
}

// Alike returns the other works whose titles differ from w's only in what
// looseKey leaves out, and whose durations agree.
func (c *Catalogue) Alike(w int) []int {
	var out []int
	for _, sc := range c.Works[w].Listings {
		hits := c.byLoose[looseKey(parseTitle(sc.Title).words)]
		if len(hits) > commonTitle {
			continue
		}
		for _, o := range hits {
			if o == w || slices.Contains(out, o) || !c.SamePeople(o, c.Works[w].names) {
				continue
			}
			var lengths []float64
			for _, l := range c.Works[w].lengths {
				lengths = append(lengths, l.seconds)
			}
			if _, exact, _ := c.Works[o].compare(lengths); exact {
				out = append(out, o)
			}
		}
	}
	return out
}

// Carried returns the listings of w whose address is among urls.
func (w *Work) Carried(urls []string) []models.Scene {
	var keys []string
	for _, u := range urls {
		if p, ok := parseURL(u); ok {
			keys = append(append(keys, p.key()), p.idKeys()...)
		}
	}
	var out []models.Scene
	for _, sc := range w.Listings {
		p, ok := parseURL(sc.URL)
		if !ok || len(p.segments) == 0 && p.query == "" || p.key() == URLKey(sc.StudioURL) {
			continue
		}
		if id := p.idKey(sc.ID); slices.Contains(keys, p.key()) || id != "" && slices.Contains(keys, id) {
			out = append(out, sc)
		}
	}
	return out
}

// DatedBy returns the listings to compare a video's date with, given its
// addresses, and the earliest date of those. A store whose listing the video
// names says nothing more by the others it has.
func (w *Work) DatedBy(urls []string) ([]models.Scene, time.Time) {
	list := w.Listings
	if own := w.Carried(urls); len(own) > 0 {
		list = nil
		for _, sc := range w.Listings {
			store := output.CanonicalStudioURL(sc.StudioURL)
			if !slices.ContainsFunc(own, func(o models.Scene) bool { return output.CanonicalStudioURL(o.StudioURL) == store }) ||
				slices.ContainsFunc(own, func(o models.Scene) bool { return o.ID == sc.ID && o.URL == sc.URL }) {
				list = append(list, sc)
			}
		}
	}
	var first time.Time
	for _, sc := range list {
		if realDate(sc.Date) && (first.IsZero() || sc.Date.Before(first)) {
			first = sc.Date
		}
	}
	return list, first
}
