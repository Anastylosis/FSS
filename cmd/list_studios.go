package cmd

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
)

var listStudiosCmd = &cobra.Command{
	Use:   "list-studios",
	Short: "List all studios tracked in the SQLite database",
	RunE:  runListStudios,
}

const (
	studiosDefaultLimit = 50
	studiosMaxLimit     = 500
)

func init() {
	rootCmd.AddCommand(listStudiosCmd)
	f := listStudiosCmd.Flags()
	f.String("db", "", "path to SQLite database (no value = default location)")
	f.Lookup("db").NoOptDefVal = "default"
	addFormatFlag(listStudiosCmd)
	f.String("filter", "", "only studios whose name or URL contains this text (case-insensitive)")
	f.String("sort", "added", "sort key: added, name or scraped")
	f.Bool("asc", false, "sort ascending (default is descending)")
	f.Int("limit", studiosDefaultLimit, fmt.Sprintf("page size (max %d)", studiosMaxLimit))
	f.Int("offset", 0, "studios to skip")
}

type studioInfo struct {
	URL           string     `json:"url"`
	SiteID        string     `json:"siteId"`
	Name          string     `json:"name,omitempty"`
	LastScrapedAt *time.Time `json:"lastScrapedAt"`
	// Interrupted: the studio's last scrape was cut off, so it may hold only
	// its newest scenes; the next scrape walks its whole listing. Absent
	// otherwise.
	Interrupted bool `json:"interrupted,omitempty"`
}

// The paging fields are pointers so a plain call keeps its original shape.
type listStudiosResult struct {
	Count   int          `json:"count"`
	Total   *int         `json:"total,omitempty"`
	Offset  *int         `json:"offset,omitempty"`
	Limit   *int         `json:"limit,omitempty"`
	HasMore *bool        `json:"hasMore,omitempty"`
	Studios []studioInfo `json:"studios"`
}

type listStudiosOpts struct {
	db     *string
	paged  bool // any paging, filter or sort flag was given
	filter string
	sort   string
	asc    bool
	limit  int // 0 means the default
	offset int
}

func listStudiosOptsFrom(cmd *cobra.Command) listStudiosOpts {
	f := cmd.Flags()
	o := listStudiosOpts{db: sourceOptsFrom(cmd).db}
	for _, name := range []string{"filter", "sort", "asc", "limit", "offset"} {
		if f.Changed(name) {
			o.paged = true
		}
	}
	o.filter, _ = f.GetString("filter")
	o.sort, _ = f.GetString("sort")
	o.asc, _ = f.GetBool("asc")
	o.limit, _ = f.GetInt("limit")
	o.offset, _ = f.GetInt("offset")
	return o
}

func listStudiosCore(_ context.Context, c *config.Config, o listStudiosOpts) (listStudiosResult, error) {
	res := listStudiosResult{Studios: []studioInfo{}}
	var studios []models.Studio
	var marked map[string]bool
	var err error
	if o.paged {
		var total int
		studios, total, marked, err = loadStudioPage(c, o, &res)
		if err != nil {
			return res, err
		}
		res.Total = &total
	} else {
		studios, marked, err = loadStudioList(c, o.db)
	}
	for _, s := range studios {
		res.Studios = append(res.Studios, studioInfo{URL: s.URL, SiteID: s.SiteID, Name: s.Name, LastScrapedAt: s.LastScrapedAt,
			Interrupted: marked[s.URL]})
	}
	res.Count = len(res.Studios)
	if res.Total != nil {
		more := *res.Offset+res.Count < *res.Total
		res.HasMore = &more
	}
	return res, err
}

func loadStudioPage(c *config.Config, o listStudiosOpts, res *listStudiosResult) ([]models.Studio, int, map[string]bool, error) {
	if o.limit == 0 {
		o.limit = studiosDefaultLimit
	}
	if o.limit < 0 || o.limit > studiosMaxLimit {
		return nil, 0, nil, withCode(codeInvalidArgs, fmt.Errorf("--limit must be 0 (the default, %d) or between 1 and %d, not %d", studiosDefaultLimit, studiosMaxLimit, o.limit))
	}
	if o.offset < 0 {
		return nil, 0, nil, withCode(codeInvalidArgs, fmt.Errorf("--offset must not be negative, not %d", o.offset))
	}
	if o.sort == "" {
		o.sort = "added"
	}
	if o.sort != "added" && o.sort != "name" && o.sort != "scraped" {
		return nil, 0, nil, withCode(codeInvalidArgs, fmt.Errorf("--sort must be added, name or scraped, not %q", o.sort))
	}
	res.Offset, res.Limit = &o.offset, &o.limit
	db, err := openStudioDB(c, o.db)
	if err != nil || db == nil {
		return nil, 0, nil, err
	}
	defer func() { _ = db.Close() }()
	studios, total, err := db.ListStudiosPage(store.StudioQuery{Filter: o.filter, Sort: o.sort, Asc: o.asc, Limit: o.limit, Offset: o.offset})
	if err != nil {
		return nil, 0, nil, err
	}
	marked, err := inFlightSet(db)
	return studios, total, marked, err
}

// inFlightSet is the studios carrying an in-flight mark, by URL.
func inFlightSet(st store.Store) (map[string]bool, error) {
	marks, err := st.InFlightStudios()
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(marks))
	for _, m := range marks {
		out[m.StudioURL] = true
	}
	return out, nil
}

func runListStudios(cmd *cobra.Command, _ []string) error {
	o := listStudiosOptsFrom(cmd)
	res, err := listStudiosCore(cmdContext(cmd), cfg, o)
	if jsonMode(cmd) {
		if err != nil {
			return emitJSON(cmd, nil, err)
		}
		return emitJSON(cmd, res, nil)
	}
	if err != nil {
		return err
	}
	if res.Count == 0 && !o.paged {
		fmt.Println("No studios tracked yet. Scrape a studio with --db to add it.")
		return nil
	}
	for _, s := range res.Studios {
		name := s.Name
		if name == "" {
			name = "(no name)"
		}
		last := "never"
		if s.LastScrapedAt != nil {
			last = s.LastScrapedAt.Format("2006-01-02")
		}
		if s.Interrupted {
			last += "  (interrupted)"
		}
		fmt.Printf("%-30s  %-12s  last scraped: %s\n  %s\n", name, s.SiteID, last, s.URL)
	}
	if res.Total != nil {
		fmt.Printf("%d of %d\n", res.Count, *res.Total)
	}
	return nil
}

// openStudioDB returns nil, nil when the database does not exist yet: a
// reader reports it as empty rather than create it.
func openStudioDB(c *config.Config, dbFlag *string) (*store.SQLite, error) {
	path := dbPathFor(c, dbFlag)
	if path == "" {
		return nil, withCode(codeInvalidArgs, fmt.Errorf("--db is required (pass --db for the default location, or --db /path/to/file.db)"))
	}
	if dbMissing(path) {
		return nil, nil
	}
	db, err := openDBForRead(path)
	if err != nil {
		return nil, fmt.Errorf("opening db: %w", err)
	}
	return db, nil
}

func loadStudioList(c *config.Config, dbFlag *string) ([]models.Studio, map[string]bool, error) {
	db, err := openStudioDB(c, dbFlag)
	if err != nil || db == nil {
		return nil, nil, err
	}
	defer func() { _ = db.Close() }()
	studios, err := db.ListStudios()
	if err != nil {
		return nil, nil, err
	}
	marked, err := inFlightSet(db)
	return studios, marked, err
}

func dbMissing(path string) bool {
	_, err := os.Stat(path)
	return errors.Is(err, fs.ErrNotExist)
}
