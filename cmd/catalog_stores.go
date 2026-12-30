package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/works"
	"github.com/Anastylosis/FSS/match"
	"github.com/Anastylosis/FSS/output"
	"github.com/Anastylosis/FSS/scraper"
)

var catalogStoresCmd = &cobra.Command{
	Use:   "stores",
	Short: "Find store pages your library knows for performers whose videos lack metadata",
	Long: `Find store pages your library knows for performers whose videos lack metadata.

It takes the performers with the most videos that are not linked to a metadata
server such as StashDB, and lists the addresses the server itself has for them,
on the performer and on those videos. Each is scraped already, supported but not
scraped, or unsupported. Links to a single video and to a site's main page are
left out. Nothing is fetched.`,
	Example: `  fss catalog stores
  fss catalog stores --in cove --min-videos 50
  fss catalog stores --performer "Jane Roe"`,
	Args: cobra.NoArgs,
	RunE: runCatalogStores,
}

func init() {
	catalogCmd.AddCommand(catalogStoresCmd)
	addCatalogFlags(catalogStoresCmd, "performers")
	f := catalogStoresCmd.Flags()
	f.StringSlice("json", nil, "specific JSON files to look for scraped stores in")
	f.String("dir", "", "directory containing FSS JSON files (default: config out_dir)")
	f.String("db", "", "look for scraped stores in the SQLite store instead of JSON (no value = the configured db, or the default location)")
	f.Lookup("db").NoOptDefVal = "default"
	f.Int("min-videos", defaultMinVideos, "only performers with at least this many videos without metadata")
	f.String("performer", "", "only this performer, however few videos: a name or an alias on the server")
}

const defaultMinVideos = 10

const (
	pageScraped     = "scraped"
	pageSupported   = "supported"
	pageUnsupported = "unsupported"
)

var pageStatuses = []string{pageSupported, pageScraped, pageUnsupported}

type catalogStoresOpts struct {
	catalogOpts
	performer string
	minVideos int
}

type performerPage struct {
	URL     string `json:"url"`
	Status  string `json:"status"`
	Scraper string `json:"scraper,omitempty"`
	// StoredAs is the address the store was scraped under.
	StoredAs    string     `json:"storedAs,omitempty"`
	LastScraped *time.Time `json:"lastScraped,omitempty"`
	// ScrapeURL is the address of the store, when a supported page is not one
	// that can be scraped itself.
	ScrapeURL   string `json:"scrapeUrl,omitempty"`
	OnPerformer bool   `json:"onPerformer"`
	// OnVideos is how many of the videos read have this address.
	OnVideos int `json:"onVideos"`
}

type performerStores struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Disambiguation string `json:"disambiguation,omitempty"`
	// Unlinked is how many of the performer's videos have no metadata server
	// entry.
	Unlinked  int             `json:"videosNotLinked"`
	Pages     []performerPage `json:"pages"`
	MorePages int             `json:"morePages,omitempty"`
	// SingleVideos and MainPages count the addresses left out.
	SingleVideos int `json:"singleVideos"`
	MainPages    int `json:"mainPages"`
}

type catalogStoresResult struct {
	Library string       `json:"library"`
	Source  scenesSource `json:"source"`
	// MinVideos is 0 when one performer was asked for.
	MinVideos int      `json:"minVideos"`
	Notices   []string `json:"notices"`
	pageJSON
	Performers []performerStores `json:"performers"`
}

const performerPages = 100

func catalogStoresCore(ctx context.Context, c *config.Config, o catalogStoresOpts) (*catalogStoresResult, error) {
	if err := o.check(); err != nil {
		return nil, err
	}
	if o.minVideos < 1 {
		return nil, withCode(codeInvalidArgs, fmt.Errorf("min-videos must be at least 1, not %d", o.minVideos))
	}
	sv, err := catalogServerFor(c, o.server)
	if err != nil {
		return nil, err
	}
	known, src, notice, err := loadKnownStores(c, o.src)
	if err != nil {
		return nil, err
	}
	res := &catalogStoresResult{Library: sv.name, Source: src, MinVideos: o.minVideos, Notices: []string{}}
	if notice != "" {
		res.Notices = append(res.Notices, notice)
	}
	if err := connectTarget(ctx, sv.target, sv.unreachable, io.Discard); err != nil {
		return nil, interruptedOr(ctx, err)
	}
	people, err := sv.target.ListPerformers(ctx, o.report.of("performers"))
	if err != nil {
		return nil, sv.readError(ctx, err)
	}

	unlinked := false
	filter := sceneFilter{HasExternalID: &unlinked}
	if o.performer != "" {
		p, unique, err := performerNamed(people, o.performer, sv.target.Label())
		if err != nil {
			return nil, err
		}
		people, res.MinVideos = []targetPerformer{p}, 0
		if unique && p.Disambiguation == "" {
			filter.PerformerName = p.Name
		}
	}
	videos, err := listAllScenes(ctx, sv.target, filter, o.report.of(sv.target.Noun()))
	if err != nil {
		return nil, sv.readError(ctx, err)
	}
	byPerformer := map[string][]int{}
	for i, v := range videos {
		for _, p := range v.Performers {
			if l := byPerformer[p.ID]; len(l) == 0 || l[len(l)-1] != i {
				byPerformer[p.ID] = append(l, i)
			}
		}
	}

	var list []performerStores
	urls := map[string][]string{}
	for _, p := range people {
		if n := len(byPerformer[p.ID]); n >= res.MinVideos {
			list = append(list, performerStores{ID: p.ID, Name: p.Name, Disambiguation: p.Disambiguation, Unlinked: n, Pages: []performerPage{}})
			urls[p.ID] = p.URLs
		}
	}
	slices.SortStableFunc(list, func(a, b performerStores) int {
		return cmp.Or(cmp.Compare(b.Unlinked, a.Unlinked), cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	res.Performers, res.pageJSON = cutPage(list, o.offset, o.limit)
	for i := range res.Performers {
		p := &res.Performers[i]
		var onVideos [][]string
		for _, v := range byPerformer[p.ID] {
			onVideos = append(onVideos, videos[v].URLs)
		}
		known.pagesOf(p, urls[p.ID], onVideos)
	}
	return res, nil
}

// performerNamed finds one performer by name, or by an alias when no name
// fits. unique is false when another performer has the same name.
func performerNamed(people []targetPerformer, name, label string) (p targetPerformer, unique bool, err error) {
	key := match.NormalizeName(name)
	var byName, byAlias []targetPerformer
	for _, p := range people {
		switch {
		case key == "":
		case match.NormalizeName(p.Name) == key:
			byName = append(byName, p)
		case slices.ContainsFunc(p.Aliases, func(a string) bool { return match.NormalizeName(a) == key }):
			byAlias = append(byAlias, p)
		}
	}
	hits := byName
	if len(hits) == 0 {
		hits = byAlias
	}
	switch len(hits) {
	case 0:
		return p, false, withCode(codeInvalidArgs, fmt.Errorf("%s has no performer %q", label, name))
	case 1:
		p = hits[0]
		n := 0
		for _, o := range people {
			if match.NormalizeName(o.Name) == match.NormalizeName(p.Name) {
				n++
			}
		}
		return p, n == 1, nil
	}
	var names []string
	for _, h := range hits[:min(len(hits), 10)] {
		n := h.Name
		if h.Disambiguation != "" {
			n += " (" + h.Disambiguation + ")"
		}
		names = append(names, n+" [id "+h.ID+"]")
	}
	return p, false, withCode(codeInvalidArgs, fmt.Errorf("%s has %d performers called %q: %s", label, len(hits), name, strings.Join(names, ", ")))
}

// knownStores is what was scraped already.
type knownStores struct {
	records  map[string]storeRecord // by canonical address
	identity map[string]string      // a site's own name for a store, to that address
	listings map[string]bool        // works.URLKey of every stored scene
}

func loadKnownStores(c *config.Config, o sourceOpts) (*knownStores, scenesSource, string, error) {
	k := &knownStores{records: map[string]storeRecord{}, identity: map[string]string{}, listings: map[string]bool{}}
	scenes, src, _, err := loadRawScenes(c, o)
	from := scenesSource{Kind: src.kind, Path: src.desc}
	var none *noScenesError
	if errors.As(err, &none) || err == nil && len(scenes) == 0 {
		return k, from, "nothing was scraped into " + src.desc + " yet, so no store counts as scraped", nil
	}
	if err != nil {
		return nil, from, "", err
	}
	if k.records, err = storeRecords(o, src, scenes); err != nil {
		return nil, from, "", codeSourceError(err)
	}
	for u, r := range k.records {
		id := storeIdentity(u)
		if old, ok := k.identity[id]; id != "" && (!ok || r.last.After(k.records[old].last) || r.last.Equal(k.records[old].last) && u < old) {
			k.identity[id] = u
		}
	}
	for i := range scenes {
		if key := works.URLKey(scenes[i].URL); key != "" && key != works.URLKey(scenes[i].StudioURL) {
			k.listings[key] = true
		}
	}
	return k, from, "", nil
}

// storeIdentity is the site's own name for a store that has several addresses,
// or the one address its scraper prefers.
func storeIdentity(u string) string {
	if _, id, _ := scraper.StoreOfProfile(u); id != "" {
		return id
	}
	s, err := scraper.ForURL(u)
	if err != nil {
		return ""
	}
	if idf, ok := s.(studioIdentifier); ok {
		return idf.StudioIdentity(u)
	}
	if c, ok := s.(scraper.StudioURLCanonicalizer); ok {
		return c.PreferredStudioURL(u)
	}
	return ""
}

// pagesOf fills in the performer's pages from the addresses on the performer
// and on each of the videos.
func (k *knownStores) pagesOf(p *performerStores, own []string, onVideos [][]string) {
	at := map[string]*performerPage{}
	var order []string
	visit := func(raw string) *performerPage {
		raw = strings.TrimSpace(raw)
		if u, err := url.Parse(normalizeInputURL(raw)); err != nil || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https" {
			return nil
		}
		u := normalizeInputURL(raw)
		key := works.URLKey(u)
		if at[key] == nil {
			at[key] = &performerPage{URL: u}
			order = append(order, key)
		}
		return at[key]
	}
	for _, u := range own {
		if page := visit(u); page != nil {
			page.OnPerformer = true
		}
	}
	for _, list := range onVideos {
		seen := map[*performerPage]bool{}
		for _, u := range list {
			if page := visit(u); page != nil && !seen[page] {
				seen[page] = true
				page.OnVideos++
			}
		}
	}

	stores := map[string]int{} // stores already listed, under any address
	for _, key := range order {
		page := at[key]
		switch k.classify(page, key) {
		case pageIsMain:
			p.MainPages++
			continue
		case pageIsVideo:
			p.SingleVideos++
			continue
		}
		store := page.StoredAs
		if store == "" && page.Status == pageSupported {
			store = storeIdentity(page.URL)
		}
		if store != "" {
			if n, ok := stores[store]; ok {
				old := &p.Pages[n]
				old.OnPerformer = old.OnPerformer || page.OnPerformer
				old.OnVideos += page.OnVideos
				if old.ScrapeURL != "" && page.ScrapeURL == "" {
					old.URL, old.ScrapeURL = page.URL, ""
				}
				continue
			}
			stores[store] = len(p.Pages)
		}
		p.Pages = append(p.Pages, *page)
	}
	slices.SortStableFunc(p.Pages, func(a, b performerPage) int {
		return cmp.Or(
			cmp.Compare(slices.Index(pageStatuses, a.Status), slices.Index(pageStatuses, b.Status)),
			cmp.Compare(btoi(b.OnPerformer), btoi(a.OnPerformer)),
			cmp.Compare(b.OnVideos, a.OnVideos),
			cmp.Compare(a.URL, b.URL))
	})
	if n := len(p.Pages) - performerPages; n > 0 {
		p.Pages, p.MorePages = p.Pages[:performerPages], n
	}
}

type pageKind int

const (
	pageIsStore pageKind = iota
	pageIsMain
	pageIsVideo
)

// classify fills in a page's status and says what kind of page it is.
func (k *knownStores) classify(page *performerPage, key string) pageKind {
	stored := output.CanonicalStudioURL(page.URL)
	_, known := k.records[stored]
	if !known && (k.listings[key] || looksLikeVideo(page.URL)) {
		return pageIsVideo
	}
	if !known {
		if id := storeIdentity(page.URL); id != "" {
			stored, known = k.identity[id]
		}
	}
	if known {
		page.Status, page.StoredAs = pageScraped, stored
		if last := k.records[stored].last; !last.IsZero() {
			last = last.UTC()
			page.LastScraped = &last
		}
		if s, err := scraper.ForURL(stored); err == nil {
			page.Scraper = s.ID()
		}
		return pageIsStore
	}
	profile, _, scrape := scraper.StoreOfProfile(page.URL)
	if profile != nil && !profile.MatchesURL(page.URL) || profile != nil && scrape == "" {
		page.Status, page.Scraper, page.ScrapeURL = pageUnsupported, profile.ID(), scrape
		if scrape != "" {
			page.Status = pageSupported
		}
		return pageIsStore
	}
	main := works.IsMainPage(page.URL)
	s, err := scraper.ForURL(page.URL)
	if err != nil {
		if main {
			return pageIsMain // a marketplace's as well: no scraper takes one for a store
		}
		// Nothing says what this is. On one video only, it is most likely that
		// video's page.
		if !page.OnPerformer && page.OnVideos < 2 {
			return pageIsVideo
		}
		page.Status = pageUnsupported
		return pageIsStore
	}
	page.Status, page.Scraper = pageSupported, s.ID()
	if !main && !page.OnPerformer && page.OnVideos < 2 && matchesMainPage(s, page.URL) {
		return pageIsVideo // this scraper takes any address of its site
	}
	return pageIsStore
}

func matchesMainPage(s scraper.StudioScraper, raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && s.MatchesURL(u.Scheme+"://"+u.Host+"/")
}

var videoSegments = map[string]bool{
	"video": true, "videos": true, "scene": true, "scenes": true, "clip": true, "clips": true, "movie": true, "movies": true,
	"film": true, "films": true, "watch": true, "trailer": true, "trailers": true, "update": true, "updates": true,
	"episode": true, "episodes": true, "post": true, "posts": true, "v": true,
}

// looksLikeVideo reports an address with the form of one video's page: a word
// such as "video" with something after it, or two ids.
func looksLikeVideo(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	var parts []string
	for s := range strings.SplitSeq(strings.ToLower(u.Path), "/") {
		if s != "" {
			parts = append(parts, s)
		}
	}
	ids := 0
	for i, s := range parts {
		paging := i > 0 && (parts[i-1] == "page" || parts[i-1] == "p")
		if strings.Trim(s, "0123456789") == "" && !paging {
			ids++
		}
		if videoSegments[s] && i+1 < len(parts) && parts[i+1] != "page" && parts[i+1] != "p" && !videoSegments[parts[i+1]] {
			return true
		}
	}
	return ids > 1 || strings.HasPrefix(u.Path, "/view_video") || strings.HasPrefix(u.Path, "/watch") && u.RawQuery != ""
}

func runCatalogStores(cmd *cobra.Command, _ []string) error {
	ctx, stop := signal.NotifyContext(cmdContext(cmd), os.Interrupt, syscall.SIGTERM)
	defer stop()
	o := catalogStoresOpts{catalogOpts: catalogOptsFrom(cmd)}
	o.performer, _ = cmd.Flags().GetString("performer")
	o.minVideos, _ = cmd.Flags().GetInt("min-videos")
	res, err := catalogStoresCore(ctx, cfg, o)
	switch {
	case jsonMode(cmd) && err != nil:
		return emitJSON(cmd, nil, err)
	case jsonMode(cmd):
		return emitJSON(cmd, res, nil)
	case err != nil:
		return err
	}
	renderPerformerStores(os.Stdout, res)
	return nil
}

func renderPerformerStores(w io.Writer, res *catalogStoresResult) {
	renderNotices(w, res.Notices)
	for _, p := range res.Performers {
		name := p.Name
		if p.Disambiguation != "" {
			name += " (" + p.Disambiguation + ")"
		}
		_, _ = fmt.Fprintf(w, "%s: %s without metadata\n", oneLine(name), plural(p.Unlinked, "video"))
		for _, g := range p.Pages {
			note := ""
			if g.LastScraped != nil {
				note = "  (last scraped " + g.LastScraped.Format("2006-01-02") + ")"
			}
			if g.Status == pageSupported {
				note = "  (" + g.Scraper + ")"
			}
			if g.ScrapeURL != "" {
				note = "  (" + g.Scraper + ", scrape " + oneLine(g.ScrapeURL) + ")"
			}
			_, _ = fmt.Fprintf(w, "  %-11s  %s%s\n", g.Status, oneLine(g.URL), note)
		}
		if p.MorePages > 0 {
			_, _ = fmt.Fprintf(w, "  and %d more\n", p.MorePages)
		}
		if len(p.Pages) == 0 {
			_, _ = fmt.Fprintln(w, "  no store page known")
		}
		if n := p.SingleVideos + p.MainPages; n > 0 {
			_, _ = fmt.Fprintf(w, "  left out: %s, %s\n", plural(p.SingleVideos, "link")+" to one video", plural(p.MainPages, "main page"))
		}
		_, _ = fmt.Fprintln(w)
	}
	if len(res.Performers) == 0 && res.Total == 0 {
		_, _ = fmt.Fprintf(w, "No performer has %d or more videos without metadata.\n", res.MinVideos)
		return
	}
	renderPageEnd(w, res.pageJSON, "performers")
}
