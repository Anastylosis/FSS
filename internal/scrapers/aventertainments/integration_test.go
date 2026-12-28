//go:build integration

package aventertainments

import (
	"context"
	"errors"
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
)

func TestLiveAVEntertainments(t *testing.T) {
	for name, u := range map[string]string{
		"catwalk":  "https://www.aventertainments.com/dvd/studio?lang=1&cat=29&studio=768",
		"redhot":   "https://www.aventertainments.com/dvd/studio?lang=1&culture=en-US&cat=29&studio=493",
		"kamikaze": "https://www.aventertainments.com/29/565/1/studio_products",
	} {
		t.Run(name, func(t *testing.T) { testutil.RunLiveScrape(t, New(), u, 3) })
	}
}

// A refused detail page leaves scenes without date, cast and runtime, which
// RunLiveScrape accepts.
func TestLiveDetailPage(t *testing.T) {
	_, err := New().get(context.Background(), siteBase+"/dvd/detail?pro=162891&lang=1&cat=29")
	if errors.Is(err, errBotCheck) {
		t.Skipf("scenes come without date, cast and runtime: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
}
