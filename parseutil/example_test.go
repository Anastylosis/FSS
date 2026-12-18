package parseutil_test

import (
	"fmt"

	"github.com/Anastylosis/FSS/parseutil"
)

func ExampleParseDurationColon() {
	fmt.Println(parseutil.ParseDurationColon("30:00"), parseutil.ParseDurationColon("01:02:03"))
	// Output: 1800 3723
}

func ExampleParseDurationISO() {
	fmt.Println(parseutil.ParseDurationISO("PT1H2M3S"), parseutil.ParseDurationISO("PT30M"))
	// Output: 3723 1800
}

func ExampleStripOrdinalSuffix() {
	s := parseutil.StripOrdinalSuffix("8th May 2026")
	d, err := parseutil.TryParseDate(s, "2 January 2006")
	fmt.Println(s, d.Format("2006-01-02"), err)
	// Output: 8 May 2026 2026-05-08 <nil>
}

func ExampleOpenGraph() {
	page := []byte(`<head>
<meta property="og:title" content="Example Scene">
<meta content="https://example.com/t.jpg" property="og:image">
</head>`)
	og := parseutil.OpenGraph(page)
	fmt.Println(og["og:title"])
	fmt.Println(og["og:image"])
	// Output:
	// Example Scene
	// https://example.com/t.jpg
}

func ExampleExtractVideoObject() {
	page := []byte(`<script type="application/ld+json">
{"@type":"VideoObject","name":"Example Scene","duration":"PT30M","keywords":["a","b"]}
</script>`)
	vo := parseutil.ExtractVideoObject(page)
	fmt.Println(vo.Name, parseutil.ParseDurationISO(vo.Duration), vo.Keywords)
	// Output: Example Scene 1800 a, b
}

func ExampleDecodeXML() {
	var urlset struct {
		URLs []string `xml:"url>loc"`
	}
	err := parseutil.DecodeXML([]byte(`<urlset><url><loc>https://example.com/a?x=1&y=2</loc></url></urlset>`), &urlset)
	fmt.Println(urlset.URLs, err)
	// Output: [https://example.com/a?x=1&y=2] <nil>
}
