package parseutil

import "testing"

func TestOpenGraph_basic(t *testing.T) {
	body := []byte(`<html><head>
<meta property="og:title" content="The Title">
<meta property="og:description" content="A description.">
<meta property="og:image" content="https://example.com/cover.jpg">
<meta property="og:video:duration" content="1234">
</head></html>`)

	og := OpenGraph(body)
	want := map[string]string{
		"og:title":          "The Title",
		"og:description":    "A description.",
		"og:image":          "https://example.com/cover.jpg",
		"og:video:duration": "1234",
	}
	for k, v := range want {
		if got := og[k]; got != v {
			t.Errorf("og[%q] = %q, want %q", k, got, v)
		}
	}
}

func TestOpenGraph_reverseAttributeOrder(t *testing.T) {
	body := []byte(`<meta content="Reverse" property="og:title">`)
	og := OpenGraph(body)
	if og["og:title"] != "Reverse" {
		t.Errorf("og[og:title] = %q, want %q", og["og:title"], "Reverse")
	}
}

func TestOpenGraph_caseInsensitiveTag(t *testing.T) {
	body := []byte(`<META Property="og:title" Content="Mixed">`)
	og := OpenGraph(body)
	if og["og:title"] != "Mixed" {
		t.Errorf("og[og:title] = %q, want %q", og["og:title"], "Mixed")
	}
}

func TestOpenGraph_duplicateLastWins(t *testing.T) {
	body := []byte(`<meta property="og:image" content="first">
<meta property="og:image" content="second">`)
	og := OpenGraph(body)
	if og["og:image"] != "second" {
		t.Errorf("og[og:image] = %q, want %q (last-wins)", og["og:image"], "second")
	}
}

func TestOpenGraph_noTags(t *testing.T) {
	og := OpenGraph([]byte(`<html><head><title>plain</title></head></html>`))
	if og == nil {
		t.Error("OpenGraph must return non-nil map even when empty")
	}
	if len(og) != 0 {
		t.Errorf("expected empty map, got %v", og)
	}
}

func TestOpenGraph_rawEntitiesPreserved(t *testing.T) {
	// The helper does NOT decode HTML entities — callers handle that.
	body := []byte(`<meta property="og:title" content="A &amp; B">`)
	og := OpenGraph(body)
	if og["og:title"] != "A &amp; B" {
		t.Errorf("og[og:title] = %q, want %q (raw)", og["og:title"], "A &amp; B")
	}
}

func TestOpenGraph_ignoresNonOgMeta(t *testing.T) {
	body := []byte(`<meta name="description" content="not og">
<meta property="twitter:card" content="summary">
<meta property="og:title" content="yes og">`)
	og := OpenGraph(body)
	if len(og) != 1 {
		t.Errorf("expected exactly 1 og: tag, got %v", og)
	}
	if og["og:title"] != "yes og" {
		t.Errorf("og[og:title] = %q", og["og:title"])
	}
}

func TestOpenGraph_singleQuotes(t *testing.T) {
	got := OpenGraph([]byte(`<meta property='og:title' content='Single Quoted'>`))
	if got["og:title"] != "Single Quoted" {
		t.Errorf("og:title = %q", got["og:title"])
	}
}

func TestOpenGraph_singleQuotesReverseOrder(t *testing.T) {
	got := OpenGraph([]byte(`<meta content='Reversed' property='og:description'>`))
	if got["og:description"] != "Reversed" {
		t.Errorf("og:description = %q", got["og:description"])
	}
}

func TestOpenGraph_mixedQuoting(t *testing.T) {
	got := OpenGraph([]byte(`<meta property="og:image" content='https://example.com/a.jpg'>`))
	if got["og:image"] != "https://example.com/a.jpg" {
		t.Errorf("og:image = %q", got["og:image"])
	}
}

func TestOpenGraph_interveningAttributes(t *testing.T) {
	got := OpenGraph([]byte(`<meta property="og:title" data-rh="true" content="With Extras">`))
	if got["og:title"] != "With Extras" {
		t.Errorf("og:title = %q", got["og:title"])
	}
}

// The tolerance must not let a match run past the end of one tag into the next.
func TestOpenGraph_doesNotSpanTags(t *testing.T) {
	got := OpenGraph([]byte(`<meta property="og:title"><meta content="not-the-title" property="og:site_name">`))
	if v, ok := got["og:title"]; ok && v == "not-the-title" {
		t.Errorf("matched across a tag boundary: og:title = %q", v)
	}
	if got["og:site_name"] != "not-the-title" {
		t.Errorf("og:site_name = %q", got["og:site_name"])
	}
}

func TestOpenGraph_emptyContent(t *testing.T) {
	got := OpenGraph([]byte(`<meta property="og:title" content="">`))
	if v, ok := got["og:title"]; !ok || v != "" {
		t.Errorf("og:title = %q, ok=%v; want present and empty", v, ok)
	}
}

func TestOpenGraph_gtInsideContent(t *testing.T) {
	body := []byte(`<meta property="og:title" content="Tom > Jerry">` +
		`<meta content='a > b' property='og:description'>` +
		`<meta property="og:image" content="https://x/y.jpg">`)
	got := OpenGraph(body)
	want := map[string]string{
		"og:title":       "Tom > Jerry",
		"og:description": "a > b",
		"og:image":       "https://x/y.jpg",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}

func TestOpenGraph_unbalancedQuoteKeepsLaterTags(t *testing.T) {
	body := []byte(`<meta property=og:title content=it's><meta property="og:image" content="https://x/y.jpg">`)
	if got := OpenGraph(body)["og:image"]; got != "https://x/y.jpg" {
		t.Errorf("og:image = %q", got)
	}
}
