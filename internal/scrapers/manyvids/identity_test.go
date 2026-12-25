package manyvids

import "testing"

// The creator ID names the store: the slug, the www. host, the scheme and
// zero padding do not.
func TestStudioIdentity(t *testing.T) {
	s := New()
	for _, tc := range []struct{ url, want string }{
		{"https://www.manyvids.com/Profile/590705/Diane-Andrews/Store/Videos", "manyvids/590705"},
		{"https://manyvids.com/Profile/590705/Diane-Andrews/Store/Videos", "manyvids/590705"},
		{"http://www.manyvids.com/Profile/590705/renamed/Store/Videos/", "manyvids/590705"},
		{"https://www.manyvids.com/Profile/0590705/Diane-Andrews/Store/Videos", "manyvids/590705"},
		{"https://www.manyvids.com/Profile/590706/Diane-Andrews/Store/Videos", "manyvids/590706"},
		{"https://www.manyvids.com/Profile/590705/Diane-Andrews/About", ""},
		{"https://example.com/Profile/590705/x/Store/Videos", ""},
	} {
		if got := s.StudioIdentity(tc.url); got != tc.want {
			t.Errorf("StudioIdentity(%q) = %q, want %q", tc.url, got, tc.want)
		}
	}
}
