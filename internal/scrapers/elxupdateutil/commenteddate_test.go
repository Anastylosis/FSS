package elxupdateutil

import "testing"

// The Melanie Hicks tours hide the date in an HTML comment, file tags under
// tour_update_tags, and keep a commented-out slider of other scenes'
// trailers above the scene's own.
func TestParseListingCommentedDate(t *testing.T) {
	items := parseListing(readFixture(t, "listing_commented_date.html"), false)
	if len(items) != 2 {
		t.Fatalf("got %d cards, want 2", len(items))
	}
	first := items[0]
	if first.id != "Watch_My_Belly_Inflate" {
		t.Errorf("id = %q", first.id)
	}
	if first.date != "10/03/2025" {
		t.Errorf("date = %q", first.date)
	}
	if len(first.performers) != 1 || first.performers[0] != "Melanie Hicks" {
		t.Errorf("performers = %v", first.performers)
	}
}

func TestEnrichFromDetailCommentedDate(t *testing.T) {
	item := listItem{url: "https://www.melaniehicksfetish.com/updates/Fondled-And-Left-Floating.html"}
	enrichFromDetail(readFixture(t, "detail_commented_date.html"), &item)
	if item.preview != "/trailers/Fondled_and_Left_Floating.mp4" {
		t.Errorf("preview = %q, want the scene's own trailer, not the slider's", item.preview)
	}
	if item.date != "06/18/2024" {
		t.Errorf("date = %q", item.date)
	}
	if item.duration != 300 {
		t.Errorf("duration = %d", item.duration)
	}
	if len(item.tags) != 4 || item.tags[0] != "BREATH PLAY" {
		t.Errorf("tags = %v", item.tags)
	}
	if item.description == "" {
		t.Error("description empty")
	}
}
