package belamionline

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

const siteID = "belamionline"

const tourBase = "https://newtour.belamionline.com"

// perPage is the listing page size the tour renders.
const perPage = 32

type section struct {
	page string
	name string
}

var sections = []section{
	{"latestsexscenes.aspx", "scenes"},
	{"latestsolos.aspx", "solos"},
	{"latestvintage.aspx", "vintage"},
	{"latestbackstage.aspx", "backstage"},
}

type Scraper struct {
	Client *http.Client
	// base is the tour origin, overridable so the listing and model paths can
	// be exercised offline.
	base string

	// rosterMu guards roster, which holds only a complete (or genuinely
	// absent) model index: a failed fetch is retried by the next run.
	rosterMu sync.Mutex
	roster   map[string]bool
}

// runState is one run's bookkeeping, shared by its sections: whether a request
// has gone out yet (the first is not paced, every later one is) and the model
// index as this run loaded it.
type runState struct {
	requested    bool
	rosterLoaded bool
	roster       map[string]bool
	rosterErr    error
}

func New() *Scraper {
	return &Scraper{
		Client: httpx.NewClient(30 * time.Second),
		base:   tourBase,
	}
}

func (s *Scraper) origin() string {
	if s.base == "" {
		return tourBase
	}
	return s.base
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func init() { scraper.Register(New()) }

func (s *Scraper) ID() string { return siteID }

func (s *Scraper) Patterns() []string {
	return []string{
		"belamionline.com",
		"belamionline.com/latestsexscenes.aspx",
		"belamionline.com/latestsolos.aspx",
		"belamionline.com/latestvintage.aspx",
		"belamionline.com/latestbackstage.aspx",
		"belamionline.com/modelsindex.aspx?ModelID={id}",
		"belamionline.com/model/{slug}",
	}
}

var (
	matchRe = lazyre.New(`^https?://(?:(?:www|newtour)\.)?belamionline\.com(?:/|$)`)
	modelRe = lazyre.New(`/(modelsindex\.aspx\?(?:[^#]*&)?ModelID=\d+|model/[^/?#]+)`)
)

func (s *Scraper) MatchesURL(u string) bool { return matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	go s.run(ctx, studioURL, opts, out)
	return out, nil
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	defer close(out)

	st := &runState{}
	if m := modelRe.FindStringSubmatch(studioURL); m != nil {
		scraper.Debugf(1, "belamionline: scraping model page %s", m[1])
		s.runModelState(ctx, studioURL, opts, out, st)
		return
	}

	sec := detectSection(studioURL)
	if sec != nil {
		scraper.Debugf(1, "belamionline: scraping section %s", sec.name)
		s.runSectionState(ctx, studioURL, opts, out, *sec, nil, st)
		return
	}

	scraper.Debugf(1, "belamionline: scraping all sections")
	// Each section is its own paginated listing, so letting Paginate announce
	// each section's own total made the last one overwrite the rest and report
	// a fraction of the catalogue. The sections are summed here instead and
	// re-announced as the running total grows, which the consumer keeps
	// because a later KindTotal replaces the earlier one.
	running := 0
	for _, sec := range sections {
		if ctx.Err() != nil {
			return
		}
		scraper.Debugf(1, "belamionline: starting section %s", sec.name)
		s.runSectionState(ctx, studioURL, opts, out, sec, &running, st)
	}
}

// reportBadDate sends a parse error for a card whose date text was present
// but unreadable; the scene is still sent.
func reportBadDate(ctx context.Context, out chan<- scraper.SceneResult, u string, item listItem) {
	if item.badDate == "" {
		return
	}
	select {
	case out <- scraper.Error(scraper.NonFatal(scraper.ParseError(u, fmt.Errorf("unreadable date %q", item.badDate)))):
	case <-ctx.Done():
	}
}

func detectSection(u string) *section {
	lower := strings.ToLower(u)
	for _, sec := range sections {
		if strings.Contains(lower, strings.ToLower(sec.page)) {
			return &sec
		}
	}
	return nil
}

// runSection walks one section's listing. When running is non-nil the section's
// own total is added to it and the sum is reported, rather than each section
// announcing a total that replaces the previous section's.
func (s *Scraper) runSection(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult, sec section, running *int) {
	s.runSectionState(ctx, studioURL, opts, out, sec, running, &runState{})
}

func (s *Scraper) runSectionState(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult, sec section, running *int, st *runState) {
	now := time.Now().UTC()
	roster, rosterErr := s.rosterFor(ctx, st, opts.Delay)
	maxPage, unparsed := 0, 0
	scraper.Paginate(ctx, opts, siteID, out, func(ctx context.Context, page int) (scraper.PageResult, error) {
		pageURL := s.origin() + "/" + sec.page
		if page > 1 {
			pageURL += "?page=" + strconv.Itoa(page)
		}
		if page == 1 && !paceFirstPage(ctx, st, opts.Delay) {
			return scraper.PageResult{Done: true}, nil
		}
		body, err := s.fetchPage(ctx, pageURL)
		if err != nil {
			return scraper.PageResult{}, err
		}
		items := parseListingPage(body)
		raw := len(contentStartRe.FindAllStringIndex(string(body), -1))
		total := 0
		// Re-read on every page: the pager is windowed, so a later page can
		// link further than the first one did.
		if seen := parseMaxPage(body); seen > maxPage {
			maxPage = seen
		}
		if page == 1 {
			total = maxPage * perPage
			if running != nil {
				*running += total
				total = *running
			}
		}
		if raw > 0 && len(items) == 0 {
			if unparsed++; page == 1 || unparsed >= 3 {
				return scraper.PageResult{}, scraper.ParseError(pageURL, errors.New("the page holds cards but none could be parsed"))
			}
		} else {
			unparsed = 0
		}
		scenes := make([]models.Scene, len(items))
		var detailErrs map[string]error
		for i, item := range items {
			scenes[i] = toScene(studioURL, item, now, roster)
			if !opts.Known(siteID, scenes[i].ID) {
				reportBadDate(ctx, out, scenes[i].URL, item)
			}
			if rosterErr != nil {
				if detailErrs == nil {
					detailErrs = map[string]error{}
				}
				detailErrs[scenes[i].ID] = rosterErr
			}
		}
		// Termination comes from the pager the site itself renders. The
		// short-page check, on the raw card count, is only a fallback: a
		// page-size change would make a hardcoded count stop the walk on the
		// very first page.
		return scraper.PageResult{
			Scenes:       scenes,
			DetailErrors: detailErrs,
			Total:        total,
			Done:         (maxPage > 0 && page >= maxPage) || raw < perPage,
			Continue:     raw > 0,
			ExpectScenes: true,
		}, nil
	})
}

func (s *Scraper) runModel(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	s.runModelState(ctx, studioURL, opts, out, &runState{})
}

func (s *Scraper) runModelState(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult, st *runState) {
	m := modelRe.FindStringSubmatch(studioURL)
	if m == nil {
		return
	}
	pageURL := s.origin() + "/" + m[1]
	if strings.HasPrefix(m[1], "model/") {
		pageURL += "/"
	}
	if !paceRequest(ctx, st, opts.Delay) {
		return
	}
	body, err := s.fetchPage(ctx, pageURL)
	if err != nil {
		select {
		case out <- scraper.Error(err):
		case <-ctx.Done():
		}
		return
	}
	items := parseListingPage(body)
	if len(items) == 0 {
		select {
		case out <- scraper.Error(scraper.ParseError(pageURL, errors.New("no videos on the model page"))):
		case <-ctx.Done():
		}
		return
	}

	select {
	case out <- scraper.Progress(len(items)):
	case <-ctx.Done():
		return
	}

	// The model page is a single fetch that is already fully parsed, so
	// stopping at a known scene saves no request and drops the rest of the
	// model's catalogue. Skip and continue.
	now := time.Now().UTC()
	roster, rosterErr := s.rosterFor(ctx, st, opts.Delay)
	skipped := 0
	for _, item := range items {
		scene := toScene(studioURL, item, now, roster)
		if opts.Known(siteID, scene.ID) {
			skipped++
			continue
		}
		reportBadDate(ctx, out, scene.URL, item)
		res := scraper.Scene(scene)
		if rosterErr != nil {
			res = scraper.SceneWithoutDetail(scene, rosterErr)
		}
		select {
		case out <- res:
		case <-ctx.Done():
			return
		}
	}

	if skipped > 0 {
		scraper.Debugf(1, "belamionline: skipped %d already-stored scene(s)", skipped)
		select {
		case out <- scraper.StoppedEarly():
		case <-ctx.Done():
		}
	}
}

// ---- HTTP ----

// paceRequest spaces a request the scraper makes outside Paginate from the
// run's previous one. The run's first request is not delayed, but it still
// claims a pacer slot, so the next one waits.
func paceRequest(ctx context.Context, st *runState, delay time.Duration) bool {
	first := !st.requested
	st.requested = true
	if p := scraper.PacerFrom(ctx); p != nil {
		return p.Wait(ctx)
	}
	if first {
		return ctx.Err() == nil
	}
	return scraper.Pace(ctx, delay)
}

// paceFirstPage paces a listing's page 1, which Paginate already spaced when
// a pacer is on ctx.
func paceFirstPage(ctx context.Context, st *runState, delay time.Duration) bool {
	if scraper.PacerFrom(ctx) != nil {
		st.requested = true
		return true
	}
	return paceRequest(ctx, st, delay)
}

func (s *Scraper) fetchPage(ctx context.Context, url string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.Client, httpx.Request{
		URL:     url,
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}

// ---- parsing ----

type listItem struct {
	videoID     string
	title       string
	description string
	thumbnail   string
	date        time.Time
	tags        []string
	badDate     string
}

var (
	contentStartRe = lazyre.New(`<div class="content">`)
	videoIDRe      = lazyre.New(`href="(?:playvideo\.aspx\?VideoID=|video/)(\d+)`)
	labelRe        = lazyre.New(`(?s)<span class="label">(.*?)</span>`)
	dataSrcRe      = lazyre.New(`data-src="(https://[^"]+)"`)
	altRe          = lazyre.New(`alt="([^"]*)"`)
	dateRe         = lazyre.New(`<div class="date">([\d/]+)</div>`)
	tagRe          = lazyre.New(`(?s)<div class="tags">(.*?)</div>`)
	tagLinkRe      = lazyre.New(`>([^<]+)</a>`)
	maxPageRe      = lazyre.New(`(?s)class="pag_b">(.*?)</div>`)
	pageNumRe      = lazyre.New(`page=(\d+)`)
)

func parseListingPage(body []byte) []listItem {
	page := string(body)
	locs := contentStartRe.FindAllStringIndex(page, -1)
	items := make([]listItem, 0, len(locs))

	for i, loc := range locs {
		start := loc[0]
		end := len(page)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		block := page[start:end]
		if item, ok := parseBlock(block); ok {
			items = append(items, item)
		}
	}
	return items
}

func parseBlock(block string) (listItem, bool) {
	m := videoIDRe.FindStringSubmatch(block)
	if m == nil {
		return listItem{}, false
	}
	item := listItem{videoID: m[1]}

	if mLabel := labelRe.FindStringSubmatch(block); mLabel != nil {
		item.title = strings.TrimSpace(html.UnescapeString(mLabel[1]))
	}

	if mSrc := dataSrcRe.FindStringSubmatch(block); mSrc != nil {
		item.thumbnail = mSrc[1]
	}

	if mAlt := altRe.FindStringSubmatch(block); mAlt != nil {
		desc := strings.TrimSpace(html.UnescapeString(mAlt[1]))
		if len(desc) > 10 {
			item.description = desc
		}
	}

	if mDate := dateRe.FindStringSubmatch(block); mDate != nil {
		if t, err := time.Parse("1/2/2006", mDate[1]); err == nil {
			item.date = t.UTC()
		} else {
			item.badDate = mDate[1]
		}
	}

	if mTags := tagRe.FindStringSubmatch(block); mTags != nil {
		for _, tm := range tagLinkRe.FindAllStringSubmatch(mTags[1], -1) {
			tag := strings.TrimSpace(html.UnescapeString(tm[1]))
			if tag != "" {
				item.tags = append(item.tags, tag)
			}
		}
	}

	return item, true
}

// parseMaxPage reads the highest page the pager links to, or 0 when there is
// no pager to read. Zero means "unknown" — returning 1 instead made a markup
// change stop the walk after the first page. See docs/scrapers.md.
func parseMaxPage(body []byte) int {
	m := maxPageRe.FindSubmatch(body)
	if m == nil {
		return 0
	}
	maxPage := 0
	for _, pm := range pageNumRe.FindAllSubmatch(m[1], -1) {
		n, _ := strconv.Atoi(string(pm[1]))
		if n > maxPage {
			maxPage = n
		}
	}
	return maxPage
}

// titlePartRe splits a scene label on the separators the tour uses between
// credited boys.
var titlePartRe = lazyre.New(`\s*(?:&|,)\s*`)

// parsePerformers reads the cast out of a scene label. The tour has no cast
// markup at all — the label is either a list of first names ("Dano, Julian &
// Mark") or a descriptive title ("Back to Greece Leftovers", "Lovers &
// Rivals"), and nothing in the markup tells the two apart.
//
// roster is the set of first names the site's own model index publishes,
// lowercased. A label counts as a cast list only when **every** part is a
// known model, so a descriptive title contributes nothing rather than filing
// "Lovers" and "Rivals" as performers. With no roster (the index could not be
// read) nothing is credited, which is the safe direction: a missing credit is
// recoverable, an invented one pollutes the shared performer vocabulary.
func parsePerformers(title string, roster map[string]bool) []string {
	title = strings.TrimSpace(title)
	if title == "" || len(roster) == 0 {
		return nil
	}
	// A series marker means the rest of the label is an episode, not a cast.
	if strings.Contains(title, " - ") {
		return nil
	}
	var performers []string
	seen := map[string]bool{}
	for _, part := range titlePartRe.Split(title, -1) {
		name := strings.TrimSpace(part)
		if name == "" {
			continue
		}
		if !roster[strings.ToLower(name)] {
			return nil
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		performers = append(performers, name)
	}
	return performers
}

// modelLabelRe reads a model's name off the index card.
var modelLabelRe = lazyre.New(`<span class="label">([^<]*)</span>`)

// maxRosterPages bounds the model-index walk. Past the last page the tour
// clamps and re-serves it, so the walk also stops when a page adds no name.
const maxRosterPages = 60

// loadRoster returns the model index, walking it only when no earlier run
// stored a complete one.
func (s *Scraper) loadRoster(ctx context.Context, delay time.Duration) map[string]bool {
	roster, _ := s.rosterFor(ctx, &runState{}, delay)
	return roster
}

// rosterFor loads the model index once per run. A failed or interrupted walk is
// reported to this run (its scenes are marked) but never cached: the scraper is
// a process-wide singleton, so caching it would mark every later run too.
func (s *Scraper) rosterFor(ctx context.Context, st *runState, delay time.Duration) (map[string]bool, error) {
	if st.rosterLoaded {
		return st.roster, st.rosterErr
	}
	st.rosterLoaded = true
	s.rosterMu.Lock()
	defer s.rosterMu.Unlock()
	if s.roster != nil {
		st.roster = s.roster
		return st.roster, nil
	}
	names, complete, err := s.walkRoster(ctx, st, delay)
	if complete {
		s.roster = names
	}
	st.roster, st.rosterErr = names, err
	return names, err
}

// walkRoster walks the model index and returns the set of names it publishes,
// lowercased, each under both its full spelling and its first name: the index
// lists "Alan Cartier" while scene labels credit "Alan". complete is false when
// the walk was cut short.
func (s *Scraper) walkRoster(ctx context.Context, st *runState, delay time.Duration) (names map[string]bool, complete bool, rosterErr error) {
	names = map[string]bool{}
	complete = true
	for page := 1; page <= maxRosterPages; page++ {
		if ctx.Err() != nil {
			return names, false, nil
		}
		if !paceRequest(ctx, st, delay) {
			return names, false, nil
		}
		pageURL := s.origin() + "/models.aspx"
		if page > 1 {
			pageURL += "?page=" + strconv.Itoa(page)
		}
		body, err := s.fetchPage(ctx, pageURL)
		if err != nil {
			scraper.Debugf(1, "%s: model index page %d: %v", siteID, page, err)
			// A missing index page means the site has no roster to read,
			// not that a fetch failed; every other failure is reported.
			var se *httpx.StatusError
			absent := errors.As(err, &se) && se.StatusCode == http.StatusNotFound
			if !absent {
				complete = false
				if ctx.Err() == nil {
					rosterErr = fmt.Errorf("model index page %d: %w", page, err)
				}
			}
			break
		}
		added := 0
		for _, m := range modelLabelRe.FindAllStringSubmatch(string(body), -1) {
			full := strings.Join(strings.Fields(html.UnescapeString(m[1])), " ")
			if full == "" {
				continue
			}
			for _, key := range []string{strings.ToLower(full), strings.ToLower(strings.Fields(full)[0])} {
				if !names[key] {
					names[key] = true
					added++
				}
			}
		}
		if added == 0 {
			break
		}
	}
	scraper.Debugf(1, "%s: %d model names in the roster", siteID, len(names))
	return names, complete, rosterErr
}

func toScene(studioURL string, item listItem, now time.Time, roster map[string]bool) models.Scene {
	return models.Scene{
		ID:          item.videoID,
		SiteID:      siteID,
		StudioURL:   studioURL,
		Title:       item.title,
		URL:         tourBase + "/playvideo.aspx?VideoID=" + item.videoID,
		Date:        item.date,
		Description: item.description,
		Thumbnail:   item.thumbnail,
		Performers:  parsePerformers(item.title, roster),
		Tags:        item.tags,
		Studio:      "BelAmi",
		ScrapedAt:   now,
	}
}
