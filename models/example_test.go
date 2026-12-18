package models_test

import (
	"fmt"
	"time"

	"github.com/Anastylosis/FSS/models"
)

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
