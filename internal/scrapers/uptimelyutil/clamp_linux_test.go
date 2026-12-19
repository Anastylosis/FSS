package uptimelyutil

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

// A one-page listing answers page 2 with page 1 again; that is the CMS
// clamping, not a site ignoring the page number, so nothing is warned.
func TestClampedListingEndsWithoutAWarning(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/works/detail/") {
			_, _ = fmt.Fprint(w, detailPageHTML("A1", "T", "", nil, "", nil, "", 60, "2011-01-01"))
			return
		}
		_, _ = fmt.Fprint(w, listingPageHTML([]listingItem{{code: "A1"}, {code: "A2"}}, 2))
	}))
	defer srv.Close()

	f, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	saved, err := syscall.Dup(2)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Dup3(int(f.Fd()), 2, 0); err != nil {
		t.Fatal(err)
	}
	s := &Scraper{cfg: testCfg, Client: srv.Client()}
	ch, _ := s.ListScenes(context.Background(), srv.URL+"/works/list/release", scraper.ListOpts{})
	n := 0
	for r := range ch {
		if r.Kind == scraper.KindScene {
			n++
		}
	}
	_ = syscall.Dup3(saved, 2, 0)
	_ = syscall.Close(saved)

	out, _ := os.ReadFile(f.Name())
	if n != 2 || strings.Contains(string(out), "repeats") {
		t.Errorf("scenes=%d, stderr=%q", n, out)
	}
}
