package torrent

import "testing"

func TestCoverOnTheTrackersSiteIsDropped(t *testing.T) {
	const cover = "https://img.tracker.test/a.jpg"
	tests := []struct {
		name, key string
		value     any
		cover     string
		dropped   bool
	}{
		{"announce", "announce", "https://tracker.test:443/key/announce", cover, true},
		{"udp announce", "announce", "udp://ANNOUNCE.Tracker.Test:6969", cover, true},
		{"announce list", "announce-list", list{list{"https://a.other.test/x"}, list{"https://b.tracker.test/x"}}, cover, true},
		{"page link", "comment", "https://tracker.test/details/1", cover, true},
		{"link inside a comment", "comment", "from https://www.tracker.test/details/1 today", cover, true},
		{"country domain", "announce", "https://t.tracker.co.uk/x", "https://img.tracker.co.uk/a.jpg", true},
		{"other site of a country", "announce", "https://t.tracker.co.uk/x", "https://img.other.co.uk/a.jpg", false},
		{"address", "announce", "http://192.0.2.1:80/x", "http://192.0.2.1/a.jpg", true},
		{"other site", "announce", "https://elsewhere.test/x", "https://img.example/a.jpg", false},
		{"similar name", "announce", "https://tracker.test/x", "https://nottracker.test/a.jpg", false},
		{"no link", "comment", "tracker.test is nice", cover, false},
		{"wrong type", "announce", 5, cover, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, err := Parse([]byte(encode(dict{
				"info":     dict{"name": "a.mp4", "length": 5},
				tt.key:     tt.value,
				"metadata": dict{"title": "A Title", "cover url": tt.cover},
			})))
			if err != nil {
				t.Fatal(err)
			}
			if got := m.Meta.CoverURL == ""; got != tt.dropped {
				t.Errorf("dropped = %v, want %v", got, tt.dropped)
			}
		})
	}
}
