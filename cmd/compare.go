package cmd

import (
	"context"
	"encoding/csv"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/creators"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/output"
)

var compareCmd = &cobra.Command{
	Use:   "compare",
	Short: "Compare a creator's catalogue across the storefronts they sell it on",
	Long: `Compare a creator's catalogue across the storefronts they sell it on.

Creators list the same clips on several sites at different prices, and each site
also carries some the others do not. For every creator this reports what each
store holds, which titles are on more than one, where each shared title is
cheapest, and what only one store has.

Storefronts are grouped using creators.d. Without any creator files, the studios
are clustered by the same heuristic as ` + "`fss creators suggest`" + `, and the report
says so — define the creators to make the grouping exact.`,
	RunE: runCompare,
}

func init() {
	addFormatFlag(compareCmd)
	rootCmd.AddCommand(compareCmd)
	addSceneSourceFlags(compareCmd)
	compareCmd.Flags().Int("top", 10, "how many of the widest price spreads to list per creator")
	compareCmd.Flags().String("csv", "", "also write every shared title to this CSV file")
	compareCmd.Flags().Bool("exclusives", false, "list the titles only one storefront carries")
}

// offer is one storefront's listing of a title.
type offer struct {
	storeURL string
	sceneURL string
	price    float64
	currency string
	priced   bool
}

// titleGroup is one title as carried across a creator's storefronts. A store
// listing the same title twice contributes only its cheapest listing.
type titleGroup struct {
	title  string
	offers map[string]offer
}

func (g titleGroup) stores() []string {
	out := make([]string, 0, len(g.offers))
	for k := range g.offers {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// pricedOffers returns only the offers carrying a usable price. A store that
// lists a title without exposing a price cannot be compared on price, but still
// counts as carrying it.
func (g titleGroup) pricedOffers() []offer {
	out := make([]offer, 0, len(g.offers))
	for _, o := range g.offers {
		if o.priced {
			out = append(out, o)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].price != out[j].price {
			return out[i].price < out[j].price
		}
		return out[i].storeURL < out[j].storeURL
	})
	return out
}

// mixedCurrency reports whether the priced offers are in more than one
// currency, in which case they cannot be ranked against each other.
func (g titleGroup) mixedCurrency() bool {
	cur := ""
	seen := false
	for _, o := range g.offers {
		if !o.priced {
			continue
		}
		if seen && o.currency != cur {
			return true
		}
		cur, seen = o.currency, true
	}
	return false
}

// spread reports the price gap across stores, and whether one store is strictly
// the cheapest. A tie has no winner — two stores at the same price give the
// buyer no reason to prefer either. Offers in different currencies are never
// ranked.
func (g titleGroup) spread() (low, high offer, gap float64, uniqueLow bool) {
	p := g.pricedOffers()
	if len(p) < 2 || g.mixedCurrency() {
		return offer{}, offer{}, 0, false
	}
	low, high = p[0], p[len(p)-1]
	return low, high, high.price - low.price, p[0].price < p[1].price
}

type storeStat struct {
	url        string
	scenes     int
	shared     int
	exclusive  int
	priced     int
	priceTotal float64
	currency   string
	mixed      bool
	cheapest   int
	savings    float64
}

func (s storeStat) avgPrice() (float64, bool) {
	if s.priced == 0 || s.mixed {
		return 0, false
	}
	return s.priceTotal / float64(s.priced), true
}

type creatorReport struct {
	name   string
	mixed  int
	stores []storeStat
	groups []titleGroup
	labels map[string]string
	// exclusive holds, per store, the titles no other store carries.
	exclusive map[string][]string
}

// label names a storefront for display, falling back to the raw URL for a store
// that produced no scenes and so was never labelled.
func (r creatorReport) label(url string) string {
	if l, ok := r.labels[url]; ok {
		return l
	}
	return storeHost(url)
}

// labelWidth is the column width the store labels need.
func (r creatorReport) labelWidth() int {
	w := len("store")
	for _, l := range r.labels {
		if len(l) > w {
			w = len(l)
		}
	}
	return w
}

type compareOpts struct {
	src        sourceOpts
	top        int
	exclusives bool
	csv        string
}

func compareOptsFrom(cmd *cobra.Command) compareOpts {
	o := compareOpts{src: sourceOptsFrom(cmd)}
	o.top, _ = cmd.Flags().GetInt("top")
	o.exclusives, _ = cmd.Flags().GetBool("exclusives")
	o.csv, _ = cmd.Flags().GetString("csv")
	return o
}

// compareCore builds the report. When only the CSV write fails, the result and
// reports are still returned alongside the error.
func compareCore(ctx context.Context, c *config.Config, o compareOpts) (compareResultJSON, []creatorReport, error) {
	if err := ctx.Err(); err != nil {
		return compareResultJSON{}, nil, err
	}
	reports, inferred, message, err := compareReports(c, o.src)
	if err != nil {
		return compareResultJSON{}, nil, err
	}
	res := buildCompareResult(reports, inferred, message, o)
	if o.csv != "" && len(reports) > 0 {
		if err := writeCompareCSV(o.csv, reports); err != nil {
			return res, reports, err
		}
		res.CSVPath = o.csv
	}
	return res, reports, nil
}

func runCompare(cmd *cobra.Command, _ []string) error {
	o := compareOptsFrom(cmd)
	res, reports, err := compareCore(cmdContext(cmd), cfg, o)
	if jsonMode(cmd) {
		if reports == nil && err != nil {
			return emitJSON(cmd, nil, err)
		}
		return emitJSON(cmd, res, err)
	}
	if reports == nil && err != nil {
		return err
	}
	if res.Message != "" {
		fmt.Println(res.Message)
		return nil
	}

	if len(res.Notices) > 0 {
		for _, line := range inferredNotice {
			fmt.Println(line)
		}
		fmt.Println()
	}

	for i, r := range reports {
		if i > 0 {
			fmt.Println()
		}
		printReport(r, o.top, o.exclusives)
	}
	if err != nil {
		return err
	}
	if res.CSVPath != "" {
		fmt.Printf("\nShared titles written to %s\n", res.CSVPath)
	}
	return nil
}

var inferredNotice = []string{
	"[notice] No creators defined — storefronts were grouped by the `fss creators suggest`",
	"         heuristic. Run `fss creators suggest --write` to make the grouping exact.",
}

// compareReports loads the scenes and builds one report per creator. A
// non-empty message means there was nothing to compare.
func compareReports(c *config.Config, src sourceOpts) (reports []creatorReport, inferred bool, message string, err error) {
	scenes, source, err := loadScenes(c, src)
	if err != nil {
		return nil, false, "", err
	}

	groups, inferred, err := creatorGroupings(c, src, scenes)
	if err != nil {
		return nil, false, "", err
	}
	if len(groups) == 0 {
		return nil, inferred, fmt.Sprintf("Nothing to compare in %s: no creator has more than one storefront.", source), nil
	}

	byStudio := map[string][]models.Scene{}
	for _, sc := range scenes {
		key := output.CanonicalStudioURL(sc.StudioURL)
		byStudio[key] = append(byStudio[key], sc)
	}

	reports = make([]creatorReport, 0, len(groups))
	for name, urls := range groups {
		if r, ok := buildReport(name, urls, byStudio); ok {
			reports = append(reports, r)
		}
	}
	if len(reports) == 0 {
		return nil, inferred, fmt.Sprintf("Nothing to compare in %s: no creator has scenes on more than one storefront.", source), nil
	}
	sort.Slice(reports, func(i, j int) bool {
		return creators.Key(reports[i].name) < creators.Key(reports[j].name)
	})
	return reports, inferred, "", nil
}

// creatorGroupings returns creator name → store URLs, from creators.d when it
// is populated and from the clustering heuristic when it is not. The second
// return value reports which, so the output can say so.
func creatorGroupings(c *config.Config, src sourceOpts, scenes []models.Scene) (map[string][]string, bool, error) {
	list, err := loadCreatorsFrom(c, src.creatorsDir)
	if err != nil {
		return nil, false, err
	}

	// --from-creator has already narrowed the scene set; the grouping still has
	// to come from the same definitions so the report is grouped, not merged.
	if len(list) > 0 {
		out := map[string][]string{}
		for _, cr := range list {
			out[cr.Name] = cr.URLs()
		}
		return out, false, nil
	}

	if len(src.creators) > 0 {
		return nil, false, fmt.Errorf("--from-creator needs creator definitions — run `fss creators suggest --write` first")
	}

	out := map[string][]string{}
	for _, g := range clusterStudios(profileStudios(scenes)) {
		if len(g) < 2 {
			continue
		}
		cr := proposalFor(g)
		name := cr.Name
		for n := 2; ; n++ {
			if _, taken := out[name]; !taken {
				break
			}
			name = fmt.Sprintf("%s (%d)", cr.Name, n)
		}
		out[name] = cr.URLs()
	}
	return out, true, nil
}

func buildReport(name string, storeURLs []string, byStudio map[string][]models.Scene) (creatorReport, bool) {
	r := creatorReport{name: name, exclusive: map[string][]string{}}

	// One group per title, each store contributing its cheapest listing.
	groups := map[string]*titleGroup{}
	stats := map[string]*storeStat{}
	present := 0

	for _, raw := range storeURLs {
		url := output.CanonicalStudioURL(raw)
		scenes := byStudio[url]
		if len(scenes) == 0 {
			continue
		}
		present++
		st := &storeStat{url: url, scenes: len(scenes)}
		stats[url] = st

		for _, sc := range scenes {
			key := creators.Key(sc.Title)
			if key == "" {
				continue
			}
			g := groups[key]
			if g == nil {
				g = &titleGroup{title: sc.Title, offers: map[string]offer{}}
				groups[key] = g
			}
			price, priced := currentPrice(sc)
			o := offer{storeURL: url, sceneURL: sc.URL, price: price, priced: priced, currency: currentCurrency(sc)}
			// Keep the cheapest listing when a store carries the title more
			// than once; an unpriced listing never displaces a priced one.
			if prev, ok := g.offers[url]; ok {
				if !o.priced || (prev.priced && prev.price <= o.price) {
					continue
				}
			}
			g.offers[url] = o
		}
	}
	if present < 2 {
		return creatorReport{}, false
	}

	// Map order must not leak into the output: walk groups and offers sorted,
	// and settle every store's currency before crediting savings against it.
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		g := groups[k]
		for _, u := range g.stores() {
			if o := g.offers[u]; o.priced {
				stats[u].addPrice(o)
			}
		}
	}

	for _, k := range keys {
		g := groups[k]
		urls := g.stores()
		if len(urls) == 1 {
			stats[urls[0]].exclusive++
			r.exclusive[urls[0]] = append(r.exclusive[urls[0]], g.title)
			continue
		}
		for _, u := range urls {
			stats[u].shared++
		}
		if g.mixedCurrency() {
			r.mixed++
		}
		if low, _, gap, unique := g.spread(); unique {
			stats[low.storeURL].cheapest++
			// A store pricing in several currencies has no single unit to
			// total its savings in.
			if st := stats[low.storeURL]; !st.mixed && low.currency == st.currency {
				st.savings += gap
			}
		}
		r.groups = append(r.groups, *g)
	}

	withScenes := make([]string, 0, len(stats))
	for _, st := range stats {
		r.stores = append(r.stores, *st)
		withScenes = append(withScenes, st.url)
	}
	r.labels = storeLabels(withScenes)
	sort.Slice(r.stores, func(i, j int) bool {
		if r.stores[i].scenes != r.stores[j].scenes {
			return r.stores[i].scenes > r.stores[j].scenes
		}
		return r.stores[i].url < r.stores[j].url
	})
	sort.Slice(r.groups, func(i, j int) bool {
		_, _, gi, _ := r.groups[i].spread()
		_, _, gj, _ := r.groups[j].spread()
		if gi != gj {
			return gi > gj
		}
		return r.groups[i].title < r.groups[j].title
	})
	return r, true
}

// currentPrice returns the price a buyer would pay today: the most recent
// snapshot's effective price.
//
// It is deliberately not Scene.LowestPrice, which is the lowest ever recorded —
// the right answer for "was this ever cheaper", and the wrong one for "where
// should I buy it". A snapshot that records no amount at all ("not free, price
// unknown") reports priced=false rather than zero, which would otherwise make
// the store with the worst data look like the cheapest.
func currentPrice(sc models.Scene) (float64, bool) {
	if n := len(sc.PriceHistory); n > 0 {
		p := sc.PriceHistory[n-1]
		if p.IsFree || (p.IsOnSale && p.DiscountPercent == 100) {
			return 0, true
		}
		if eff := p.Effective(); eff > 0 {
			return eff, true
		}
		return 0, false
	}
	if sc.LowestPriceDate != nil {
		return sc.LowestPrice, true
	}
	return 0, false
}

// currentCurrency is the currency of the snapshot currentPrice reads.
func currentCurrency(sc models.Scene) string {
	if n := len(sc.PriceHistory); n > 0 {
		return sc.PriceHistory[n-1].Currency
	}
	return ""
}

// addPrice folds one offer into the store's average. A store whose listings
// disagree on currency has no meaningful average.
func (s *storeStat) addPrice(o offer) {
	if s.priced > 0 && o.currency != s.currency {
		s.mixed = true
		return
	}
	s.currency = o.currency
	s.priced++
	s.priceTotal += o.price
}

// money renders an amount. An unlabelled amount keeps the historical "$"; a
// labelled one prints its code, since "$" would be wrong for it.
func money(amount float64, currency string) string {
	if currency == "" || currency == "USD" {
		return fmt.Sprintf("$%.2f", amount)
	}
	return fmt.Sprintf("%s %.2f", currency, amount)
}

func printReport(r creatorReport, top int, exclusives bool) {
	total := 0
	for _, s := range r.stores {
		total += s.scenes
	}
	lw := r.labelWidth()
	fmt.Printf("%s — %s across %d storefronts\n\n", r.name, plural(total, "scene"), len(r.stores))

	fmt.Printf("  %-*s %8s %8s %10s %10s\n", lw, "store", "scenes", "shared", "exclusive", "avg price")
	for _, s := range r.stores {
		avg := "—"
		if v, ok := s.avgPrice(); ok {
			avg = money(v, s.currency)
		} else if s.mixed {
			avg = "mixed"
		}
		fmt.Printf("  %-*s %8d %8d %10d %10s\n", lw, r.label(s.url), s.scenes, s.shared, s.exclusive, avg)
	}

	cheapest := make([]storeStat, 0, len(r.stores))
	for _, s := range r.stores {
		if s.cheapest > 0 {
			cheapest = append(cheapest, s)
		}
	}
	sort.Slice(cheapest, func(i, j int) bool {
		if cheapest[i].cheapest != cheapest[j].cheapest {
			return cheapest[i].cheapest > cheapest[j].cheapest
		}
		return cheapest[i].url < cheapest[j].url
	})
	if len(cheapest) > 0 {
		fmt.Printf("\n  Cheapest source for the %s carried by more than one store:\n", plural(len(r.groups), "title"))
		for _, s := range cheapest {
			if s.mixed {
				fmt.Printf("    %-*s  %5d %s, savings not totalled (mixed currencies)\n",
					lw, r.label(s.url), s.cheapest, nounFor(s.cheapest, "title"))
				continue
			}
			fmt.Printf("    %-*s  %5d %s, %s below the dearest in total\n",
				lw, r.label(s.url), s.cheapest, nounFor(s.cheapest, "title"), money(s.savings, s.currency))
		}
	}

	shown := 0
	for _, g := range r.groups {
		if shown >= top {
			break
		}
		low, high, gap, _ := g.spread()
		if gap <= 0 {
			break
		}
		if shown == 0 {
			fmt.Printf("\n  Widest price gaps:\n")
		}
		fmt.Printf("    %-44s  %9s %-*s  vs %9s %s  (-%s)\n",
			truncate(g.title, 44), money(low.price, low.currency), lw, r.label(low.storeURL),
			money(high.price, high.currency), r.label(high.storeURL), money(gap, low.currency))
		shown++
	}

	if r.mixed > 0 {
		fmt.Printf("\n  %s priced in more than one currency — not ranked.\n", plural(r.mixed, "title"))
	}

	if exclusives {
		printExclusives(r, lw)
	}
}

func printExclusives(r creatorReport, lw int) {
	// Exclusive titles are not in r.groups (which holds only shared ones), so
	// they are reported per store from the counts gathered during the build.
	headed := false
	for _, s := range r.stores {
		if s.exclusive == 0 {
			continue
		}
		if !headed {
			fmt.Printf("\n  Carried by one storefront only:\n")
			headed = true
		}
		fmt.Printf("    %-*s  %5d %s\n", lw, r.label(s.url), s.exclusive, nounFor(s.exclusive, "title"))
	}
}

func writeCompareCSV(path string, reports []creatorReport) error {
	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("creating %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	w := csv.NewWriter(f)
	defer w.Flush()
	if err := w.Write([]string{"creator", "title", "stores", "cheapest_store", "cheapest_price", "dearest_store", "dearest_price", "spread", "cheapest_url", "currency"}); err != nil {
		return err
	}
	for _, r := range reports {
		for _, g := range r.groups {
			low, high, gap, _ := g.spread()
			row := []string{
				r.name,
				g.title,
				strconv.Itoa(len(g.offers)),
				r.label(low.storeURL),
				formatPrice(low),
				r.label(high.storeURL),
				formatPrice(high),
				strconv.FormatFloat(gap, 'f', 2, 64),
				low.sceneURL,
				low.currency,
			}
			for i := range row {
				row[i] = output.EscapeCSVFormula(row[i])
			}
			if err := w.Write(row); err != nil {
				return err
			}
		}
	}
	w.Flush()
	return w.Error()
}

func formatPrice(o offer) string {
	if !o.priced {
		return ""
	}
	return strconv.FormatFloat(o.price, 'f', 2, 64)
}

// storeLabels names each storefront as briefly as it can be told apart from the
// others in the same report.
//
// The host alone is usually enough and is what an operator recognises. It is
// not always enough: one creator can run five Clips4Sale studios, so a colliding
// host is qualified with the most identifying path segment.
func storeLabels(urls []string) map[string]string {
	counts := map[string]int{}
	for _, u := range urls {
		counts[storeHost(u)]++
	}
	out := make(map[string]string, len(urls))
	for _, u := range urls {
		h := storeHost(u)
		if counts[h] == 1 {
			out[u] = h
			continue
		}
		if seg := identifyingSegment(u); seg != "" {
			out[u] = h + "/" + seg
		} else {
			out[u] = h
		}
	}
	return out
}

func storeHost(u string) string {
	s := strings.TrimPrefix(u, "https://")
	s = strings.TrimPrefix(s, "http://")
	s = strings.TrimPrefix(s, "www.")
	if i := strings.IndexByte(s, '/'); i >= 0 {
		s = s[:i]
	}
	return s
}

// identifyingSegment picks the longest path segment that is not purely digits.
//
// Store URLs bury the name among structural and numeric segments —
// `/studio/5674/irene-adler-taboo`, `/Profile/38331/jane-eyre/Store/Videos`
// — and in both the longest non-numeric segment is the one a human would read.
// Taking the last segment instead yields "Videos".
func identifyingSegment(u string) string {
	s := u
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	i := strings.IndexByte(s, '/')
	if i < 0 {
		return ""
	}
	best := ""
	for _, seg := range strings.Split(s[i+1:], "/") {
		if seg == "" || isAllDigits(seg) {
			continue
		}
		if len(seg) > len(best) {
			best = seg
		}
	}
	return best
}

func isAllDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

func plural(n int, word string) string {
	return fmt.Sprintf("%d %s", n, nounFor(n, word))
}

// nounFor pluralises word for n. Separate from plural so a caller that formats
// the count itself — to keep a column aligned — still gets the right noun.
func nounFor(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}
