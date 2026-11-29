package all

import (
	"fmt"
	"runtime"
	"testing"

	"github.com/Anastylosis/FSS/internal/lazyre"
)

// Read while package vars initialise, i.e. right after every scraper's init.
var initAlloc = func() uint64 {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.TotalAlloc
}()

// A bad lazy pattern would otherwise panic mid-scrape instead of at startup.
func TestEveryLazyRegexpCompiles(t *testing.T) {
	for _, r := range lazyre.All() {
		func() {
			defer func() {
				if p := recover(); p != nil {
					t.Errorf("%s: %v", r, p)
				}
			}()
			r.Regexp()
		}()
	}
}

// Every fss command pays this before main. Patterns compiled at package
// level push it up; use lazyre.New instead (see CLAUDE.md).
func TestInitAllocationBudget(t *testing.T) {
	const budget = 16 << 20 // 10.3 MiB when set, 44 MiB before lazyre
	if initAlloc > budget {
		t.Errorf("scraper init allocated %s, budget %s", mib(initAlloc), mib(budget))
	}
	t.Logf("scraper init allocated %s", mib(initAlloc))
}

func mib(n uint64) string { return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20)) }
