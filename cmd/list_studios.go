package cmd

import (
	"context"
	"fmt"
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

func init() {
	rootCmd.AddCommand(listStudiosCmd)
	listStudiosCmd.Flags().String("db", "", "path to SQLite database (no value = default location)")
	listStudiosCmd.Flags().Lookup("db").NoOptDefVal = "default"
	addFormatFlag(listStudiosCmd)
}

type studioInfo struct {
	URL           string     `json:"url"`
	SiteID        string     `json:"siteId"`
	Name          string     `json:"name,omitempty"`
	LastScrapedAt *time.Time `json:"lastScrapedAt"`
}

type listStudiosResult struct {
	Count   int          `json:"count"`
	Studios []studioInfo `json:"studios"`
}

func listStudiosOptsFrom(cmd *cobra.Command) *string { return sourceOptsFrom(cmd).db }

func listStudiosCore(_ context.Context, c *config.Config, db *string) (listStudiosResult, error) {
	res := listStudiosResult{Studios: []studioInfo{}}
	studios, err := loadStudioList(c, db)
	for _, s := range studios {
		res.Studios = append(res.Studios, studioInfo{URL: s.URL, SiteID: s.SiteID, Name: s.Name, LastScrapedAt: s.LastScrapedAt})
	}
	res.Count = len(res.Studios)
	return res, err
}

func runListStudios(cmd *cobra.Command, _ []string) error {
	res, err := listStudiosCore(cmdContext(cmd), cfg, listStudiosOptsFrom(cmd))
	if jsonMode(cmd) {
		if err != nil {
			return emitJSON(cmd, nil, err)
		}
		return emitJSON(cmd, res, nil)
	}
	if err != nil {
		return err
	}
	if res.Count == 0 {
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
		fmt.Printf("%-30s  %-12s  last scraped: %s\n  %s\n", name, s.SiteID, last, s.URL)
	}
	return nil
}

func loadStudioList(c *config.Config, dbFlag *string) ([]models.Studio, error) {
	path := dbPathFor(c, dbFlag)
	if path == "" {
		return nil, withCode(codeInvalidArgs, fmt.Errorf("--db is required (pass --db for the default location, or --db /path/to/file.db)"))
	}
	db, err := store.NewSQLite(path)
	if err != nil {
		return nil, fmt.Errorf("opening db: %w", err)
	}
	defer func() { _ = db.Close() }()
	return db.ListStudios()
}
