//go:build integration

package switchyrubbercouple

import (
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
)

func TestLiveScrape(t *testing.T) {
	testutil.RunLiveScrape(t, New(), "https://switchyrubbercouple.com/", 3)
}
