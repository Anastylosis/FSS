//go:build integration

package melaniehicksxxx

import (
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/elxupdateutil"
	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
)

func TestLiveScrape(t *testing.T) {
	testutil.RunLiveScrape(t, elxupdateutil.New(site), "https://melaniehicksxxx.com/", 3)
}

func TestLiveScrapeModel(t *testing.T) {
	testutil.RunLiveScrape(t, elxupdateutil.New(site), "https://melaniehicksxxx.com/models/melanie-hicks.html", 3)
}
