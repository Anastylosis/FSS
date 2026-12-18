package identify_test

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/Anastylosis/FSS/identify"
	"github.com/Anastylosis/FSS/match"
	"github.com/Anastylosis/FSS/models"
)

// A dry run (Options.Apply false) matches and reports; it writes nothing.
func ExampleRun() {
	dir, err := os.MkdirTemp("", "fss-example-")
	if err != nil {
		fmt.Println(err)
		return
	}
	defer func() { _ = os.RemoveAll(dir) }()

	for _, name := range []string{"Fostering the Bully.mp4", "Holiday Clip.mp4"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			fmt.Println(err)
			return
		}
	}

	idx := match.BuildIndex([]models.Scene{{
		ID: "1", SiteID: "example", Title: "Fostering the Bully",
		URL: "https://example.com/1", Performers: []string{"Jane Eyre"},
	}})

	videos, err := identify.FindVideos(dir)
	if err != nil {
		fmt.Println(err)
		return
	}
	results := identify.Run(videos, idx, identify.Options{})
	stats := identify.Summarize(results)
	fmt.Printf("%d matched, %d unmatched\n", stats.Matched, stats.Unmatched)

	_, err = os.Stat(filepath.Join(dir, "Fostering the Bully.nfo"))
	fmt.Println("nfo written:", err == nil)
	// Output:
	// 1 matched, 1 unmatched
	// nfo written: false
}
