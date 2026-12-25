package iwantclips

import "testing"

// The member ID names the store: the username, the www. host, the scheme and
// zero padding do not.
func TestStudioIdentity(t *testing.T) {
	s := New()
	for _, tc := range []struct{ url, want string }{
		{"https://iwantclips.com/store/327/Diane-Andrews", "iwantclips/store/327"},
		{"https://www.iwantclips.com/store/327/Diane-Andrews", "iwantclips/store/327"},
		{"http://iwantclips.com/store/327/diane-andrews/", "iwantclips/store/327"},
		{"https://iwantclips.com/store/327/Renamed-Since", "iwantclips/store/327"},
		{"https://iwantclips.com/store/0327/Diane-Andrews", "iwantclips/store/327"},
		{"https://iwantclips.com/store/328/Diane-Andrews", "iwantclips/store/328"},
		{"https://iwantclips.com/store/0/x", "iwantclips/store/0"},
		{"https://example.com/store/327/Diane-Andrews", ""},
		{"https://iwantclips.com/", ""},
	} {
		if got := s.StudioIdentity(tc.url); got != tc.want {
			t.Errorf("StudioIdentity(%q) = %q, want %q", tc.url, got, tc.want)
		}
	}
}
