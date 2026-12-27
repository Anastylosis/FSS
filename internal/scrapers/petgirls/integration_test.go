//go:build integration

package petgirls

import (
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
)

func TestLivePetgirls(t *testing.T) {
	testutil.RunLiveScrape(t, New(), "https://petgirls.com/main.php", 3)
}
