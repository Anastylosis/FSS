package nfo_test

import (
	"fmt"
	"time"

	"github.com/Anastylosis/FSS/match"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/nfo"
)

func ExampleMarshal() {
	merged := match.MergeScenes([]models.Scene{{
		ID: "1", SiteID: "example", Title: "Example Scene & Friends",
		URL: "https://example.com/1", Studio: "Example Studio",
		Performers: []string{"Jane Eyre"},
		Date:       time.Date(2026, 5, 8, 0, 0, 0, 0, time.UTC),
	}}, time.Time{})

	data, err := nfo.Marshal(nfo.FromMergedScene(merged))
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(string(data))
	// Output:
	// <?xml version="1.0" encoding="UTF-8"?>
	// <movie>
	//   <title>Example Scene &amp; Friends</title>
	//   <url>https://example.com/1</url>
	//   <premiered>2026-05-08</premiered>
	//   <studio>Example Studio</studio>
	//   <actor>
	//     <name>Jane Eyre</name>
	//   </actor>
	// </movie>
}
