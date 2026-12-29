package cmd

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/models"
)

const (
	scenesDefaultLimit = 50
	scenesMaxLimit     = 500
)

var scenesCmd = &cobra.Command{
	Use:   "scenes",
	Short: "Browse and filter the scraped scenes",
	Long: `List scenes from the JSON store or the SQLite database, filtered and sorted,
one page at a time. Deleted scenes (removed from the site by a --refresh) are
hidden unless --include-deleted, --only-deleted or --removed-since is given.

Dates accept YYYY-MM-DD or RFC3339. --until with a plain date includes that
whole day.

It reads what earlier scrapes stored: it contacts no site and changes no scene.
Different filters combine, so a scene must match all of them.

Examples:
  fss scenes --title "bohemia" --from-performer "Irene Adler"
  fss scenes --db --title "bohemia" --from-performer "Irene Adler" --format json`,
	Args: cobra.NoArgs,
	RunE: runScenes,
}

func init() {
	rootCmd.AddCommand(scenesCmd)
	addSceneSourceFlags(scenesCmd)
	addFormatFlag(scenesCmd)
	f := scenesCmd.Flags()
	f.String("title", "", "only scenes whose title contains this text (case-insensitive)")
	f.StringSlice("tag", nil, "only scenes with this tag (repeatable: any match)")
	f.String("site", "", "only scenes from this site ID")
	f.String("since", "", "only scenes released on or after this date")
	f.String("until", "", "only scenes released on or before this date")
	f.String("added-since", "", "only scenes first scraped on or after this date")
	f.Bool("only-deleted", false, "only scenes marked as removed from the site")
	f.String("removed-since", "", "only scenes removed from the site on or after this date (implies --only-deleted)")
	f.String("sort", "date", "sort key: date, added, scraped, removed or title")
	f.Bool("asc", false, "sort ascending (default is descending)")
	f.Int("limit", scenesDefaultLimit, fmt.Sprintf("page size (max %d)", scenesMaxLimit))
	f.Int("offset", 0, "scenes to skip")
	f.Bool("brief", false, "omit description, price history, tags, categories and preview")
}

type scenesOpts struct {
	src          sourceOpts
	title        string
	tags         []string
	site         string
	since        string
	until        string
	addedSince   string
	removedSince string
	onlyDeleted  bool
	sort         string
	asc          bool
	limit        int // 0 means the default
	offset       int
	brief        bool
}

type scenesSource struct {
	Kind string `json:"kind"`
	Path string `json:"path"`
}

type scenesResult struct {
	Source  scenesSource   `json:"source"`
	Total   int            `json:"total"`
	Offset  int            `json:"offset"`
	Limit   int            `json:"limit"`
	Count   int            `json:"count"`
	HasMore bool           `json:"hasMore"`
	Scenes  []models.Scene `json:"scenes"`
}

func scenesOptsFrom(cmd *cobra.Command) scenesOpts {
	o := scenesOpts{src: sourceOptsFrom(cmd)}
	f := cmd.Flags()
	o.title, _ = f.GetString("title")
	o.tags, _ = f.GetStringSlice("tag")
	o.site, _ = f.GetString("site")
	o.since, _ = f.GetString("since")
	o.until, _ = f.GetString("until")
	o.addedSince, _ = f.GetString("added-since")
	o.removedSince, _ = f.GetString("removed-since")
	o.onlyDeleted, _ = f.GetBool("only-deleted")
	o.sort, _ = f.GetString("sort")
	o.asc, _ = f.GetBool("asc")
	o.limit, _ = f.GetInt("limit")
	o.offset, _ = f.GetInt("offset")
	o.brief, _ = f.GetBool("brief")
	return o
}

func runScenes(cmd *cobra.Command, _ []string) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	res, err := scenesCore(ctx, cfg, scenesOptsFrom(cmd))
	if jsonMode(cmd) {
		if err != nil {
			return emitJSON(cmd, nil, err)
		}
		return emitJSON(cmd, res, nil)
	}
	if err != nil {
		return err
	}
	w := cmd.OutOrStdout()
	for _, sc := range res.Scenes {
		date := "-"
		if !sc.Date.IsZero() {
			date = sc.Date.Format("2006-01-02")
		}
		_, _ = fmt.Fprintf(w, "%s  %s  %s  %s\n", date, sc.SiteID, sc.Title, sc.URL)
	}
	_, _ = fmt.Fprintf(w, "%d of %d\n", res.Count, res.Total)
	return nil
}

// parseSceneDate reads YYYY-MM-DD or RFC3339. A plain date is reported so an
// upper bound can cover the whole day.
func parseSceneDate(flag, v string) (t time.Time, plain bool, err error) {
	if v == "" {
		return time.Time{}, false, nil
	}
	if t, err = time.Parse("2006-01-02", v); err == nil {
		return t, true, nil
	}
	if t, err = time.Parse(time.RFC3339, v); err == nil {
		return t, false, nil
	}
	return time.Time{}, false, withCode(codeInvalidArgs, fmt.Errorf("--%s: %q is not a date (use YYYY-MM-DD or RFC3339)", flag, v))
}

var sceneSortKeys = map[string]bool{"date": true, "added": true, "scraped": true, "removed": true, "title": true}

func scenesCore(_ context.Context, c *config.Config, o scenesOpts) (scenesResult, error) {
	if o.limit == 0 {
		o.limit = scenesDefaultLimit
	}
	if o.limit < 0 || o.limit > scenesMaxLimit {
		return scenesResult{}, withCode(codeInvalidArgs, fmt.Errorf("--limit must be 0 (the default, %d) or between 1 and %d, not %d", scenesDefaultLimit, scenesMaxLimit, o.limit))
	}
	if o.offset < 0 {
		return scenesResult{}, withCode(codeInvalidArgs, fmt.Errorf("--offset must not be negative, not %d", o.offset))
	}
	if o.sort == "" {
		o.sort = "date"
	}
	if !sceneSortKeys[o.sort] {
		return scenesResult{}, withCode(codeInvalidArgs, fmt.Errorf("--sort must be date, added, scraped, removed or title, not %q", o.sort))
	}
	since, _, err := parseSceneDate("since", o.since)
	if err != nil {
		return scenesResult{}, err
	}
	until, untilPlain, err := parseSceneDate("until", o.until)
	if err != nil {
		return scenesResult{}, err
	}
	if untilPlain {
		until = until.AddDate(0, 0, 1).Add(-time.Nanosecond)
	}
	addedSince, _, err := parseSceneDate("added-since", o.addedSince)
	if err != nil {
		return scenesResult{}, err
	}
	removedSince, _, err := parseSceneDate("removed-since", o.removedSince)
	if err != nil {
		return scenesResult{}, err
	}

	all, src, names, err := loadRawScenes(c, o.src)
	if err != nil {
		return scenesResult{}, err
	}
	creatorURLs, err := creatorURLsFor(c, o.src.creators, o.src.creatorsDir)
	if err != nil {
		return scenesResult{}, err
	}
	studios := append(append([]string(nil), o.src.studios...), creatorURLs...)

	onlyDeleted := o.onlyDeleted || o.removedSince != ""
	kept := make([]models.Scene, 0, len(all))
	for _, sc := range all {
		switch {
		case onlyDeleted:
			if sc.DeletedAt == nil {
				continue
			}
		case sc.DeletedAt != nil && !o.src.includeDeleted:
			continue
		}
		// A flat file written outside Save has no firstSeenAt; SQLite stamps
		// it on write, so mirror that here to keep the stores in agreement.
		if sc.FirstSeenAt.IsZero() {
			sc.FirstSeenAt = sc.ScrapedAt
		}
		kept = append(kept, sc)
	}
	kept = matchScenes(kept, studios, o.src.performers, names)

	title := strings.ToLower(o.title)
	tags := map[string]bool{}
	for _, t := range o.tags {
		if t = strings.ToLower(strings.TrimSpace(t)); t != "" {
			tags[t] = true
		}
	}
	filtered := kept[:0:0]
	for _, sc := range kept {
		if title != "" && !strings.Contains(strings.ToLower(sc.Title), title) {
			continue
		}
		if o.site != "" && !strings.EqualFold(sc.SiteID, o.site) {
			continue
		}
		if len(tags) > 0 && !hasAnyTag(sc.Tags, tags) {
			continue
		}
		if !since.IsZero() && (sc.Date.IsZero() || sc.Date.Before(since)) {
			continue
		}
		if o.until != "" && (sc.Date.IsZero() || sc.Date.After(until)) {
			continue
		}
		if !addedSince.IsZero() && (sc.FirstSeenAt.IsZero() || sc.FirstSeenAt.Before(addedSince)) {
			continue
		}
		if o.removedSince != "" && sc.DeletedAt.Before(removedSince) {
			continue
		}
		filtered = append(filtered, sc)
	}

	sortScenes(filtered, o.sort, o.asc)

	res := scenesResult{
		Source: scenesSource{Kind: src.kind, Path: src.desc},
		Total:  len(filtered),
		Offset: o.offset,
		Limit:  o.limit,
		Scenes: []models.Scene{},
	}
	if o.offset < len(filtered) {
		end := min(o.offset+o.limit, len(filtered))
		res.Scenes = append(res.Scenes, filtered[o.offset:end]...)
	}
	res.Count = len(res.Scenes)
	res.HasMore = o.offset+res.Count < res.Total
	if o.brief {
		for i := range res.Scenes {
			sc := &res.Scenes[i]
			sc.Description, sc.PriceHistory, sc.Tags, sc.Categories, sc.Preview = "", nil, nil, nil, ""
		}
	}
	return res, nil
}

func hasAnyTag(have []string, want map[string]bool) bool {
	for _, t := range have {
		if want[strings.ToLower(strings.TrimSpace(t))] {
			return true
		}
	}
	return false
}

// sortScenes orders by key; scenes lacking the key's value go last in either
// direction, and ties fall back to (siteId, id, studioUrl) so pages are stable
// whichever store the scenes came from.
func sortScenes(scenes []models.Scene, key string, asc bool) {
	sort.SliceStable(scenes, func(i, j int) bool {
		a, b := scenes[i], scenes[j]
		if key == "title" {
			if x, y := strings.ToLower(a.Title), strings.ToLower(b.Title); x != y {
				return (x < y) == asc
			}
		} else {
			ta, oka := sceneSortTime(a, key)
			tb, okb := sceneSortTime(b, key)
			if oka != okb {
				return oka
			}
			if oka && !ta.Equal(tb) {
				return ta.Before(tb) == asc
			}
		}
		if a.SiteID != b.SiteID {
			return a.SiteID < b.SiteID
		}
		if a.ID != b.ID {
			return a.ID < b.ID
		}
		return a.StudioURL < b.StudioURL
	})
}

func sceneSortTime(sc models.Scene, key string) (time.Time, bool) {
	switch key {
	case "added":
		return sc.FirstSeenAt, !sc.FirstSeenAt.IsZero()
	case "scraped":
		return sc.ScrapedAt, !sc.ScrapedAt.IsZero()
	case "removed":
		if sc.DeletedAt == nil {
			return time.Time{}, false
		}
		return *sc.DeletedAt, true
	}
	return sc.Date, !sc.Date.IsZero()
}
