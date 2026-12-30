package all

import (
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func TestStoreOfProfile(t *testing.T) {
	const mv, iwc = "https://www.manyvids.com/Profile/590705/", "https://iwantclips.com/store/327"
	for _, tc := range []struct{ url, identity, store string }{
		{mv + "Diane-Andrews/Store/Videos", "manyvids/590705", mv + "Diane-Andrews/Store/Videos"},
		{mv + "Diane-Andrews/About", "manyvids/590705", mv + "Diane-Andrews/Store/Videos"},
		{"http://manyvids.com/profile/0590705/Diane-Andrews?x=1", "manyvids/590705", "https://www.manyvids.com/Profile/0590705/Diane-Andrews/Store/Videos"},
		{mv, "manyvids/590705", ""},
		{"https://www.manyvids.com/Video/590705/garden-party", "", ""},
		{iwc, "iwantclips/store/327", ""},
		{iwc + "/", "iwantclips/store/327", ""},
		{"https://www.iwantclips.com/store/327/Diane-Andrews/clips", "iwantclips/store/327", iwc + "/Diane-Andrews"},
		{"https://www.mydirtyhobby.com/profil/12-jane/videos", "mydirtyhobby/12", "https://www.mydirtyhobby.com/profil/12-jane/videos"},
		{"https://www.visit-x.net/en/amateur/jane/videos/", "visitx/jane", "https://www.visit-x.net/en/amateur/jane/videos/"},
		{"https://apclips.com/jane/videos", "apclips/jane", "https://apclips.com/jane/videos"},
		{"https://www.camsoda.com/jane/bio", "camsoda/jane", "https://www.camsoda.com/jane/bio"},
		{"https://www.camsoda.com/exclusive-videos", "", ""},
		{"https://faphouse.com/models/jane/x", "faphouse/models/jane", "https://faphouse.com/models/jane/x"},
		{"https://de.pornhub.com/model/jane/videos", "pornhub/model/jane", "https://de.pornhub.com/model/jane/videos"},
		{"https://teen.pornbox.com/application/model/7", "pornbox/model/7", "https://teen.pornbox.com/application/model/7"},
		{"https://example.com/Profile/590705/x", "", ""},
	} {
		s, identity, store := scraper.StoreOfProfile(tc.url)
		if identity != tc.identity || store != tc.store || (s == nil) != (identity == "") {
			t.Errorf("%s: %q %q", tc.url, identity, store)
		}
		if store != "" {
			if by, err := scraper.ForURL(store); err != nil || by.ID() != s.ID() {
				t.Errorf("%s cannot be scraped: %v", store, err)
			}
		}
	}
}
