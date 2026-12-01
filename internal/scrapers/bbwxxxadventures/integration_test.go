//go:build integration

package bbwxxxadventures

import (
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
)

func TestLiveScrape(t *testing.T) {
	testutil.RunLiveScrape(t, New(), "https://bbwxxxadventures.com/", 3)
}
