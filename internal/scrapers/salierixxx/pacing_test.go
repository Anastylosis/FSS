package salierixxx

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/scraper"
)

// slotLog records when each request reached the test server.
type slotLog struct {
	mu    sync.Mutex
	times []time.Time
	paths []string
}

// check wants the first request immediate and every later one at least a slot
// after the previous.
func (l *slotLog) check(t *testing.T, start time.Time, delay time.Duration, want int) {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.times) < want {
		t.Fatalf("only %d requests, want at least %d: %v", len(l.times), want, l.paths)
	}
	if first := l.times[0].Sub(start); first > delay/2 {
		t.Errorf("first request delayed %v", first)
	}
	for i := 1; i < len(l.times); i++ {
		if gap := l.times[i].Sub(l.times[i-1]); gap < delay*9/10 {
			t.Errorf("request %d (%s) followed request %d by %v, want at least one slot (%v)", i, l.paths[i], i-1, gap, delay)
		}
	}
}

// The English-session request and the listing page are one pacer slot apart;
// so are the age-gate Enter request and the retry after it. Redirect hops
// (they carry a Referer) are part of one request and are not counted.
func TestPreWalkRequestsTakeAPacerSlot(t *testing.T) {
	const delay = 60 * time.Millisecond
	body := fixture(t)
	for _, gated := range []bool{false, true} {
		name := "open"
		if gated {
			name = "age gate"
		}
		t.Run(name, func(t *testing.T) {
			var log slotLog
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Referer") == "" {
					log.mu.Lock()
					log.times = append(log.times, time.Now())
					log.paths = append(log.paths, r.URL.RequestURI())
					log.mu.Unlock()
				}
				ok := false
				if c, err := r.Cookie("ok"); err == nil && c.Value == "1" {
					ok = true
				}
				switch {
				case r.URL.Path == "/en/disclaimer.php":
					if r.URL.Query().Get("accept") == "tok" {
						http.SetCookie(w, &http.Cookie{Name: "ok", Value: "1", Path: "/"})
						http.Redirect(w, r, "/en/", http.StatusFound)
						return
					}
					_, _ = w.Write([]byte(`<a href="?accept=tok" id="enter">ENTER</a>`))
				case gated && !ok:
					http.Redirect(w, r, "/en/disclaimer.php", http.StatusFound)
				case r.URL.Path == "/en/pages/section/video/":
					_, _ = w.Write([]byte(body))
				default:
					_, _ = w.Write([]byte("home"))
				}
			}))
			defer srv.Close()
			old := siteBase
			siteBase = srv.URL
			defer func() { siteBase = old }()

			ctx := scraper.WithPacer(context.Background(), scraper.NewPacer(delay))
			start := time.Now()
			ch, err := New().ListScenes(ctx, "https://salierixxx.com/en/", scraper.ListOpts{Delay: delay})
			if err != nil {
				t.Fatal(err)
			}
			for r := range ch {
				if r.Kind == scraper.KindError {
					t.Fatal(r.Err)
				}
			}
			want := 2
			if gated {
				want = 4
			}
			log.check(t, start, delay, want)
		})
	}
}
