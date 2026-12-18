package match_test

import (
	"fmt"
	"time"

	"github.com/Anastylosis/FSS/match"
	"github.com/Anastylosis/FSS/models"
)

func exampleScenes() []models.Scene {
	return []models.Scene{
		{
			ID: "1", SiteID: "site-a", Title: "Fostering the Bully",
			URL: "https://a.example/1", Performers: []string{"Jane Eyre"},
			Tags: []string{"drama"},
		},
		{
			ID: "9", SiteID: "site-b", Title: "Fostering the Bully",
			URL: "https://b.example/9", Performers: []string{"jane eyre ", "Rochester"},
			Description: "Second site's description.",
		},
	}
}

func ExampleSceneIndex_Match() {
	idx := match.BuildIndex(exampleScenes())

	r := idx.Match("Fostering the Bully.mp4", 0)
	fmt.Println(r.Confidence == match.MatchExact, len(r.Scenes))

	r = idx.Match("Something Else Entirely.mp4", 0)
	fmt.Println(r.Confidence == match.MatchNone)
	// Output:
	// true 2
	// true
}

func ExampleMergeScenes() {
	m := match.MergeScenes(exampleScenes(), time.Time{})
	fmt.Println(m.Title)
	fmt.Println(m.URLs)
	fmt.Println(m.Performers)
	fmt.Println(m.Description)
	// Output:
	// Fostering the Bully
	// [https://a.example/1 https://b.example/9]
	// [Jane Eyre Rochester]
	// Second site's description.
}

func ExampleNormalize() {
	fmt.Printf("%q\n", match.Normalize("Fostering_the-Bully, Café!"))
	// Output: "fostering the bully cafe"
}
