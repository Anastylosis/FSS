package all

import (
	"testing"

	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/scraper"
)

// Data from torrents is stored under a studio URL that must never be fetched.
func TestNoScraperClaimsTheTorrentKey(t *testing.T) {
	u := store.TorrentKey.String()
	for _, s := range scraper.All() {
		if s.MatchesURL(u) {
			t.Errorf("%s claims %s", s.ID(), u)
		}
	}
	if d, err := scraper.DirectoryForURL(u); err == nil {
		t.Errorf("%v lists creators at %s", d, u)
	}
}
