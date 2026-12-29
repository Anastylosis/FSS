package videoext

import "testing"

func TestIs(t *testing.T) {
	for _, ext := range []string{".mp4", ".MKV", ".Ts", ".webm"} {
		if !Is(ext) {
			t.Errorf("Is(%q) = false", ext)
		}
	}
	for _, ext := range []string{"", ".", "mp4", ".nfo", ".mp4 ", ".torrent"} {
		if Is(ext) {
			t.Errorf("Is(%q) = true", ext)
		}
	}
}
