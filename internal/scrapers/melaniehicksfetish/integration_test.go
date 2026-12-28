//go:build integration

package melaniehicksfetish

import (
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/elxupdateutil"
	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
)

func TestLiveScrape(t *testing.T) {
	testutil.RunLiveScrape(t, elxupdateutil.New(site), "https://www.melaniehicksfetish.com/", 3)
}

func TestLiveScrapeModel(t *testing.T) {
	testutil.RunLiveScrape(t, elxupdateutil.New(site), "https://www.melaniehicksfetish.com/models/melanie-hicks.html", 3)
}
