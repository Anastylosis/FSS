package sitemapwalk

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/scraper"
)

func urlset(locs ...string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">`)
	for _, l := range locs {
		fmt.Fprintf(&b, "<url><loc>%s</loc><lastmod>2026-12-07T04:00:25+00:00</lastmod></url>\n", l)
	}
	b.WriteString("</urlset>\n")
	return b.String()
}

func index(locs ...string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">`)
	for _, l := range locs {
		fmt.Fprintf(&b, "<sitemap><loc>%s</loc></sitemap>\n", l)
	}
	b.WriteString("</sitemapindex>\n")
	return b.String()
}

// site serves bodies by path; a body containing "{base}" gets the server URL.
// A path missing from the map is a 404. hits records every request in order.
type site struct {
	srv  *httptest.Server
	mu   sync.Mutex
	hits []string
}

func newSite(t *testing.T, bodies map[string]string) *site {
	t.Helper()
	s := &site{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.hits = append(s.hits, r.URL.Path)
		s.mu.Unlock()
		body, ok := bodies[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(strings.ReplaceAll(body, "{base}", s.srv.URL)))
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *site) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.hits)
}

func walkAll(t *testing.T, w *Walker, root string) ([]Entry, error) {
	t.Helper()
	var got []Entry
	err := w.Walk(context.Background(), root, func(e Entry) error {
		got = append(got, e)
		return nil
	})
	return got, err
}

func locs(es []Entry) []string {
	out := make([]string, len(es))
	for i, e := range es {
		out[i] = e.Loc
	}
	return out
}

func TestWalkNestedIndex(t *testing.T) {
	s := newSite(t, map[string]string{
		"/sitemap.xml": index("{base}/inner.xml", "{base}/c.xml", "{base}/c.xml", "{base}/sitemap.xml"),
		"/inner.xml":   index("{base}/a.xml", "{base}/b.xml"),
		"/a.xml":       urlset("https://x.test/a1", "https://x.test/a2"),
		"/b.xml":       urlset("https://x.test/b1"),
		"/c.xml":       urlset("https://x.test/c1"),
	})
	got, err := walkAll(t, &Walker{Client: s.srv.Client()}, s.srv.URL+"/sitemap.xml")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"https://x.test/a1", "https://x.test/a2", "https://x.test/b1", "https://x.test/c1"}
	if !slices.Equal(locs(got), want) {
		t.Errorf("entries = %v, want %v", locs(got), want)
	}
	if got[0].LastMod != "2026-12-07T04:00:25+00:00" {
		t.Errorf("lastmod = %q", got[0].LastMod)
	}
	// A repeated child and the index listing itself are fetched once.
	if reqs := s.requests(); !slices.Equal(reqs, []string{"/sitemap.xml", "/inner.xml", "/a.xml", "/b.xml", "/c.xml"}) {
		t.Errorf("requests = %v", reqs)
	}
}

func TestWalkFollowFilter(t *testing.T) {
	s := newSite(t, map[string]string{
		"/sitemap.xml": index("{base}/keep.xml", "{base}/videos.xml"),
		"/keep.xml":    urlset("https://x.test/k"),
	})
	w := &Walker{Client: s.srv.Client(), Follow: func(loc string) bool { return strings.HasSuffix(loc, "/keep.xml") }}
	got, err := walkAll(t, w, s.srv.URL+"/sitemap.xml")
	if err != nil || len(got) != 1 {
		t.Fatalf("got %v, %v", locs(got), err)
	}
	if slices.Contains(s.requests(), "/videos.xml") {
		t.Error("a child the filter rejected was fetched")
	}
}

func TestWalkChildFailuresAreJoinedAndSkipped(t *testing.T) {
	s := newSite(t, map[string]string{
		"/sitemap.xml": index("{base}/a.xml", "{base}/missing.xml", "{base}/broken.xml", "{base}/c.xml"),
		"/a.xml":       urlset("https://x.test/a"),
		"/broken.xml":  `<urlset><url><loc>https://x.test/before-break</loc></url><url><loc>https://x.test/cut`,
		"/c.xml":       urlset("https://x.test/c"),
	})
	got, err := walkAll(t, &Walker{Client: s.srv.Client()}, s.srv.URL+"/sitemap.xml")
	want := []string{"https://x.test/a", "https://x.test/before-break", "https://x.test/c"}
	if !slices.Equal(locs(got), want) {
		t.Errorf("entries = %v, want %v", locs(got), want)
	}
	if err == nil {
		t.Fatal("want the child failures reported")
	}
	var st *httpx.StatusError
	if !errors.As(err, &st) || st.StatusCode != http.StatusNotFound {
		t.Errorf("err = %v, want the 404 in it", err)
	}
	if !strings.Contains(err.Error(), "broken.xml") {
		t.Errorf("err = %v, want the malformed file named", err)
	}
	if k := scraper.Classify(err); !k.MissingData() {
		t.Errorf("Classify = %v, want a kind that counts as missing data", k)
	}
}

func TestWalkRootFailure(t *testing.T) {
	s := newSite(t, map[string]string{})
	got, err := walkAll(t, &Walker{Client: s.srv.Client()}, s.srv.URL+"/sitemap.xml")
	if err == nil || len(got) != 0 {
		t.Fatalf("got %v, %v; want an error and nothing else", got, err)
	}
}

func TestDecodeRejectsWhatIsNotASitemap(t *testing.T) {
	for name, body := range map[string]string{
		"empty":     "",
		"not xml":   "not xml",
		"html":      "<!DOCTYPE html>\n<html><head><title>Home</title></head><body><a href=\"/x\">x</a></body></html>",
		"cut entry": `<urlset><url><loc>https://x.test/a</loc></url><url><loc>https://x.test/b`,
		"cut index": `<sitemapindex><sitemap>`,
	} {
		t.Run(name, func(t *testing.T) {
			if err := Decode(strings.NewReader(body), func(Entry, Kind) error { return nil }); err == nil {
				t.Error("want an error")
			}
		})
	}
}

func TestDecodeKindsAndLenience(t *testing.T) {
	var kinds []Kind
	var got []string
	body := `<urlset><url><loc> https://x.test/a?x=1&y=2 </loc></url><url><loc></loc></url></urlset>`
	err := Decode(strings.NewReader(body), func(e Entry, k Kind) error {
		got, kinds = append(got, e.Loc), append(kinds, k)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// A bare & is tolerated, the loc trimmed, the empty one dropped.
	if !slices.Equal(got, []string{"https://x.test/a?x=1&y=2"}) || kinds[0] != URL {
		t.Errorf("got %v %v", got, kinds)
	}
	var child []Kind
	if err := Decode(strings.NewReader(index("https://x.test/s.xml")), func(_ Entry, k Kind) error {
		child = append(child, k)
		return nil
	}); err != nil || !slices.Equal(child, []Kind{Child}) {
		t.Errorf("index kinds = %v, %v", child, err)
	}
}

func gz(t *testing.T, s string) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	if _, err := zw.Write([]byte(s)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestGzip(t *testing.T) {
	body := urlset("https://x.test/z")
	packed := gz(t, body)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sitemap.xml.gz": // a .gz file, no Content-Encoding
			w.Header().Set("Content-Type", "application/x-gzip")
			_, _ = w.Write(packed)
		case "/encoded.xml": // transfer compression the transport undoes
			if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
				_, _ = w.Write([]byte(body))
				return
			}
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write(packed)
		}
	}))
	defer srv.Close()
	for _, p := range []string{"/sitemap.xml.gz", "/encoded.xml"} {
		got, err := walkAll(t, &Walker{Client: httpx.NewClient(5 * time.Second)}, srv.URL+p)
		if err != nil || !slices.Equal(locs(got), []string{"https://x.test/z"}) {
			t.Errorf("%s: got %v, %v", p, locs(got), err)
		}
	}
	if err := Decode(bytes.NewReader(packed[:len(packed)/2]), func(Entry, Kind) error { return nil }); err == nil {
		t.Error("a truncated gzip stream decoded without error")
	}
}

func TestFileLimit(t *testing.T) {
	old := fileLimit
	fileLimit = 256
	t.Cleanup(func() { fileLimit = old })
	big := urlset(strings.Split(strings.Repeat("https://x.test/long-entry,", 20), ",")[:20]...)
	err := Decode(strings.NewReader(big), func(Entry, Kind) error { return nil })
	if !errors.Is(err, ErrTooLarge) {
		t.Errorf("err = %v, want ErrTooLarge", err)
	}
	// The cap counts decompressed bytes, so a small gzip bomb is caught too.
	err = Decode(bytes.NewReader(gz(t, big)), func(Entry, Kind) error { return nil })
	if !errors.Is(err, ErrTooLarge) {
		t.Errorf("gzip: err = %v, want ErrTooLarge", err)
	}
}

// The first entry reaches the callback while the server is still holding the
// rest of the file back, so nothing waits for (or buffers) the whole body.
func TestWalkStreams(t *testing.T) {
	release := make(chan struct{})
	var timedOut atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `<urlset><url><loc>https://x.test/first</loc></url>`)
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-time.After(5 * time.Second):
			timedOut.Store(true)
		}
		for i := range 50000 {
			_, _ = fmt.Fprintf(w, "<url><loc>https://x.test/%d</loc></url>\n", i)
		}
		_, _ = fmt.Fprint(w, `</urlset>`)
	}))
	defer srv.Close()

	var n int
	err := (&Walker{Client: srv.Client()}).Walk(context.Background(), srv.URL, func(e Entry) error {
		if n == 0 {
			close(release)
		}
		n++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n != 50001 {
		t.Errorf("entries = %d, want 50001", n)
	}
	if timedOut.Load() {
		t.Error("the first entry was not delivered until the server gave up waiting: the body was buffered")
	}
}

func TestWalkCancelMidWalk(t *testing.T) {
	s := newSite(t, map[string]string{
		"/sitemap.xml": index("{base}/a.xml", "{base}/b.xml"),
		"/a.xml":       urlset("https://x.test/a1", "https://x.test/a2"),
		"/b.xml":       urlset("https://x.test/b1"),
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var got []string
	err := (&Walker{Client: s.srv.Client()}).Walk(ctx, s.srv.URL+"/sitemap.xml", func(e Entry) error {
		got = append(got, e.Loc)
		cancel()
		return ctx.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	if len(got) != 1 {
		t.Errorf("entries after cancel = %v", got)
	}
	if slices.Contains(s.requests(), "/b.xml") {
		t.Error("the walk fetched another file after it was cancelled")
	}
}

func TestWalkCallbackErrorEndsWalk(t *testing.T) {
	s := newSite(t, map[string]string{
		"/sitemap.xml": index("{base}/a.xml", "{base}/b.xml"),
		"/a.xml":       urlset("https://x.test/a1"),
		"/b.xml":       urlset("https://x.test/b1"),
	})
	stop := errors.New("stop")
	err := (&Walker{Client: s.srv.Client()}).Walk(context.Background(), s.srv.URL+"/sitemap.xml", func(Entry) error { return stop })
	if !errors.Is(err, stop) {
		t.Errorf("err = %v, want the callback's error", err)
	}
	if slices.Contains(s.requests(), "/b.xml") {
		t.Error("the walk went on after the callback failed")
	}
}

func TestWalkDepthBound(t *testing.T) {
	s := newSite(t, map[string]string{
		"/sitemap.xml": index("{base}/l2.xml"),
		"/l2.xml":      index("{base}/l3.xml"),
		"/l3.xml":      index("{base}/l4.xml"),
		"/l4.xml":      urlset("https://x.test/deep"),
	})
	got, err := walkAll(t, &Walker{Client: s.srv.Client()}, s.srv.URL+"/sitemap.xml")
	if err == nil || len(got) != 0 {
		t.Errorf("got %v, %v; want a depth error", got, err)
	}
	if slices.Contains(s.requests(), "/l4.xml") {
		t.Error("fetched past the depth bound")
	}
}

// Every request takes exactly one slot, numbered from 0 across Walk calls.
func TestWalkTakesOneSlotPerRequest(t *testing.T) {
	var slots []int
	old := paceRequest
	paceRequest = func(ctx context.Context, n int, _ time.Duration) bool {
		slots = append(slots, n)
		return ctx.Err() == nil
	}
	t.Cleanup(func() { paceRequest = old })

	s := newSite(t, map[string]string{
		"/sitemap.xml": index("{base}/a.xml", "{base}/missing.xml", "{base}/b.xml"),
		"/a.xml":       urlset("https://x.test/a"),
		"/b.xml":       urlset("https://x.test/b"),
	})
	w := &Walker{Client: s.srv.Client()}
	_, _ = walkAll(t, w, s.srv.URL+"/sitemap.xml")
	_, _ = walkAll(t, w, s.srv.URL+"/a.xml")
	if !slices.Equal(slots, []int{0, 1, 2, 3, 4}) || len(s.requests()) != len(slots) {
		t.Errorf("slots %v for %d requests", slots, len(s.requests()))
	}
}

func TestPaceRequest(t *testing.T) {
	short := func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.Background(), 100*time.Millisecond)
	}
	t.Run("no pacer: first is free, later ones sleep delay", func(t *testing.T) {
		ctx, cancel := short()
		defer cancel()
		if !PaceRequest(ctx, 0, time.Hour) {
			t.Error("request 0 waited")
		}
		if PaceRequest(ctx, 1, time.Hour) {
			t.Error("request 1 did not wait for the delay")
		}
	})
	t.Run("pacer decides", func(t *testing.T) {
		ctx, cancel := short()
		defer cancel()
		ctx = scraper.WithPacer(ctx, scraper.NewPacer(time.Hour))
		if !PaceRequest(ctx, 5, 0) {
			t.Error("a fresh pacer's first slot waited")
		}
		if PaceRequest(ctx, 0, 0) {
			t.Error("the second slot did not wait, even for request 0 of this sequence")
		}
	})
	t.Run("walk with a pacer", func(t *testing.T) {
		s := newSite(t, map[string]string{
			"/sitemap.xml": index("{base}/a.xml"),
			"/a.xml":       urlset("https://x.test/a"),
		})
		const d = 40 * time.Millisecond
		ctx := scraper.WithPacer(context.Background(), scraper.NewPacer(d))
		start := time.Now()
		if err := (&Walker{Client: s.srv.Client()}).Walk(ctx, s.srv.URL+"/sitemap.xml", func(Entry) error { return nil }); err != nil {
			t.Fatal(err)
		}
		if el := time.Since(start); el < d {
			t.Errorf("two requests took %v, want at least one delay (%v)", el, d)
		}
	})
}

// ChildDone runs once per child read cleanly, and its error is that child's
// failure; a child that failed on its own is not passed to it.
func TestWalkChildDone(t *testing.T) {
	s := newSite(t, map[string]string{
		"/sitemap.xml": index("{base}/a.xml", "{base}/empty.xml", "{base}/missing.xml"),
		"/a.xml":       urlset("https://x.test/a"),
		"/empty.xml":   `<urlset/>`,
	})
	n := 0
	var done []string
	w := &Walker{Client: s.srv.Client(), ChildDone: func(loc string) error {
		done = append(done, strings.TrimPrefix(loc, s.srv.URL))
		if n == 0 {
			return fmt.Errorf("%s lists nothing", loc)
		}
		n = 0
		return nil
	}}
	err := w.Walk(context.Background(), s.srv.URL+"/sitemap.xml", func(Entry) error { n++; return nil })
	if !slices.Equal(done, []string{"/a.xml", "/empty.xml"}) {
		t.Errorf("ChildDone saw %v", done)
	}
	if err == nil || !strings.Contains(err.Error(), "empty.xml lists nothing") || !strings.Contains(err.Error(), "404") {
		t.Errorf("err = %v, want the empty file and the missing one", err)
	}
}

// The video extension is read only in its own namespace.
func TestDecodeVideoExtension(t *testing.T) {
	body := `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9" xmlns:video="http://www.google.com/schemas/sitemap-video/1.1">
<url><loc>https://x.test/v/1</loc><video:video><video:title>t</video:title>
<video:publication_date>2026-12-01T10:00:00+00:00</video:publication_date>
<video:uploader info="https://x.test/creators/a">A</video:uploader></video:video></url>
<url><loc>https://x.test/v/2</loc><lastmod>2026-12-01</lastmod></url>
<url xmlns:o="urn:other"><loc>https://x.test/v/3</loc><o:video><o:publication_date>x</o:publication_date></o:video></url>
</urlset>`
	var got []Entry
	if err := Decode(strings.NewReader(body), func(e Entry, _ Kind) error { got = append(got, e); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || len(got[0].Videos) != 1 || len(got[1].Videos) != 0 || len(got[2].Videos) != 0 {
		t.Fatalf("got %+v", got)
	}
	if v := got[0].Videos[0]; v.PublicationDate != "2026-12-01T10:00:00+00:00" || v.Uploader.Info != "https://x.test/creators/a" {
		t.Errorf("video = %+v", v)
	}
}
