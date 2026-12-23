//go:build integration

package sindrive

import (
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
)

// TestLiveSinDrive scrapes the main "videos/all" listing on sindrive.com.
func TestLiveSinDrive(t *testing.T) {
	testutil.RunLiveScrape(t, New(), "https://www.sindrive.com/videos/all", 4)
}
