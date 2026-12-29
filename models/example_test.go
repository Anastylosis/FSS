package models_test

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/Anastylosis/FSS/models"
)

func ExampleStudioFile() {
	const studio = "https://example.com/studio"
	firstSeen := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	scraped := time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)

	f := models.StudioFile{
		SchemaVersion: models.StoreSchemaVersion,
		StudioURL:     studio,
		ScrapedAt:     scraped,
		SceneCount:    1,
		Scenes: []models.Scene{{
			ID:          "1001",
			SiteID:      "example",
			StudioURL:   studio,
			ExternalIDs: map[string]string{models.ExternalStashDB: "0ec8a4bd-0000-4000-8000-000000000000"},
			Title:       "A Scandal in Bohemia",
			URL:         "https://example.com/scenes/1001",
			Date:        time.Date(2025, 3, 10, 0, 0, 0, 0, time.UTC),
			Performers:  []string{"Irene Adler"},
			Duration:    1800,
			FirstSeenAt: firstSeen,
			ScrapedAt:   scraped,
		}},
	}

	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		panic(err)
	}
	fmt.Println(string(b))
	// Output:
	// {
	//   "schemaVersion": 1,
	//   "studioUrl": "https://example.com/studio",
	//   "scrapedAt": "2026-02-01T12:00:00Z",
	//   "sceneCount": 1,
	//   "scenes": [
	//     {
	//       "id": "1001",
	//       "siteId": "example",
	//       "studioUrl": "https://example.com/studio",
	//       "externalIds": {
	//         "stashdb": "0ec8a4bd-0000-4000-8000-000000000000"
	//       },
	//       "title": "A Scandal in Bohemia",
	//       "url": "https://example.com/scenes/1001",
	//       "date": "2025-03-10T00:00:00Z",
	//       "performers": [
	//         "Irene Adler"
	//       ],
	//       "duration": 1800,
	//       "firstSeenAt": "2026-01-01T12:00:00Z",
	//       "scrapedAt": "2026-02-01T12:00:00Z"
	//     }
	//   ]
	// }
}

func ExampleScene_AddPrice() {
	sc := models.Scene{
		ID:        "1001",
		SiteID:    "example",
		StudioURL: "https://example.com/studio",
		Title:     "Example Scene",
		URL:       "https://example.com/scene/1001",
	}
	day := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	sc.AddPrice(models.PriceSnapshot{Date: day, Regular: 19.99, Currency: "USD"})
	sc.AddPrice(models.PriceSnapshot{
		Date: day.AddDate(0, 0, 7), Regular: 19.99, Discounted: 9.99,
		IsOnSale: true, DiscountPercent: 50, Currency: "USD",
	})

	fmt.Println(len(sc.PriceHistory), sc.LowestPrice, sc.LowestPriceDate.Format("2006-01-02"))
	// Output: 2 9.99 2026-01-08
}

// A snapshot whose terms repeat the previous one is not recorded again.
func ExampleScene_AddPrice_repeat() {
	var sc models.Scene
	day := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	sc.AddPrice(models.PriceSnapshot{Date: day, Regular: 12})
	sc.AddPrice(models.PriceSnapshot{Date: day.AddDate(0, 0, 1), Regular: 12})

	fmt.Println(len(sc.PriceHistory), sc.LowestPrice)
	// Output: 1 12
}
