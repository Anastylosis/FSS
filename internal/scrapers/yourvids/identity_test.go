package yourvids

import "testing"

// The slug names the creator, in either URL form the scraper accepts; its
// case is kept, since nothing shows the site folds it.
func TestStudioIdentity(t *testing.T) {
	s := New()
	for _, tc := range []struct{ url, want string }{
		{"https://yourvids.com/creators/rheasweet", "yourvids/rheasweet"},
		{"https://www.yourvids.com/creators/rheasweet/", "yourvids/rheasweet"},
		{"http://yourvids.com/rheasweet", "yourvids/rheasweet"},
		{"https://www.yourvids.com/rheasweet/", "yourvids/rheasweet"},
		{"https://yourvids.com/creators/RheaSweet", "yourvids/RheaSweet"},
		{"https://yourvids.com/creators/zuri-love", "yourvids/zuri-love"},
		{"https://yourvids.com/vids", ""},
		{"https://example.com/creators/rheasweet", ""},
	} {
		if got := s.StudioIdentity(tc.url); got != tc.want {
			t.Errorf("StudioIdentity(%q) = %q, want %q", tc.url, got, tc.want)
		}
	}
}
