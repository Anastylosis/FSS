package all_test

import (
	"fmt"

	"github.com/Anastylosis/FSS/scraper"
	_ "github.com/Anastylosis/FSS/scrapers/all"
)

// The blank import registers every scraper; ForURL then picks the one that
// claims a studio URL. Nothing is fetched.
func Example() {
	s, err := scraper.ForURL("https://www.manyvids.com/Profile/1000001/jane-eyre/Store/Videos")
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(s.ID())

	byID, _ := scraper.ForID("manyvids")
	fmt.Println(byID.ID() == s.ID(), len(scraper.All()) > 1)
	// Output:
	// manyvids
	// true true
}
