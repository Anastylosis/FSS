package match

import (
	"testing"

	"github.com/Anastylosis/FSS/models"
)

func TestMatchSequenceNumbers(t *testing.T) {
	for _, tc := range []struct {
		file, title string
		want        MatchConfidence
	}{
		{"2020-12-18 - Winter Countdown... Day 1.mp4", "Winter Countdown... Day 2", MatchNone},
		{"2020-12-20 - Winter Countdown Day 3.mp4", "Winter Countdown Day 20", MatchNone},
		{"Winter Countdown Pt2.mp4", "Winter Countdown Part 3", MatchNone},
		{"Winter Countdown Day 01.mp4", "Winter Countdown Day 1", MatchExact},
		{"2020-12-18 - Garden Party 3.mp4", "Garden Party 2", MatchNone},
		{"Garden Party 3.mp4", "Step Garden Party 2", MatchNone},
		{"[Site] - Garden Party - 044.mp4", "Garden Party 2", MatchSubstring},
		{"Garden Party Part 2.mp4", "Garden Party", MatchSubstring},
	} {
		idx := BuildIndex([]models.Scene{sceneWithDuration("1", "site", tc.title, 600)})
		if r := idx.Match(tc.file, 600); r.Confidence != tc.want {
			t.Errorf("%q against %q = %v, want %v", tc.file, tc.title, r.Confidence, tc.want)
		}
	}
}
