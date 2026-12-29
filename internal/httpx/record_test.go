package httpx

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	secretCookie = "sessionid=TOPSECRETCOOKIE"
	secretKey    = "TOPSECRETKEY"
)

// fixtureServer answers the paths the entry-point scenarios use. /flaky fails
// once, so a recording of it holds a retry sequence.
func fixtureServer(tls bool) (*httptest.Server, *atomic.Int32) {
	var flaky atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/page":
			w.Header().Set("Set-Cookie", "sessionid=TOPSECRETSETCOOKIE; Path=/")
			w.Header().Set("Content-Type", "text/html")
			_, _ = fmt.Fprint(w, "<html>hello page "+r.URL.Query().Get("n")+"</html>")
		case "/api":
			b, _ := io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"ok":true,"len":%d}`, len(b))
		case "/flaky":
			if flaky.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = fmt.Fprint(w, "recovered")
		case "/teapot":
			w.WriteHeader(http.StatusTeapot)
			_, _ = fmt.Fprint(w, "short and stout")
		default:
			http.NotFound(w, r)
		}
	}))
	if tls {
		srv.EnableHTTP2 = true
		srv.StartTLS()
	} else {
		srv.Start()
	}
	return srv, &flaky
}

func secretHeaders() map[string]string {
	return map[string]string{
		"Cookie":        secretCookie,
		"Authorization": "Bearer " + secretKey,
		"ApiKey":        secretKey,
		"Accept":        "text/html",
	}
}

func readAll(resp *http.Response, err error) (string, error) {
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	return fmt.Sprintf("%d|%s", resp.StatusCode, b), err
}

func clientGet(c *http.Client, url string) (string, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	for k, v := range secretHeaders() {
		req.Header.Set(k, v)
	}
	return readAll(c.Do(req))
}

type scenario struct {
	name string
	tls  bool
	call func(base string) (string, error)
}

func scenarios() []scenario {
	ctx := context.Background()
	body := []byte(`{"q":"x","apiKey":"` + secretKey + `"}`)
	return []scenario{
		{name: "Do", call: func(b string) (string, error) {
			s1, err := readAll(Do(ctx, NewClient(5*time.Second), Request{URL: b + "/page?n=1&token=" + secretKey, Headers: secretHeaders()}))
			if err != nil {
				return "", err
			}
			s2, err := readAll(Do(ctx, NewClient(5*time.Second), Request{URL: b + "/flaky"}))
			return s1 + "#" + s2, err
		}},
		{name: "DoJSON", call: func(b string) (string, error) {
			var v map[string]any
			err := DoJSON(ctx, NewClient(5*time.Second), Request{
				URL: b + "/api", Body: body, Headers: map[string]string{"Content-Type": "application/json", "ApiKey": secretKey},
			}, &v)
			return fmt.Sprint(v), err
		}},
		{name: "DoWithStatus", call: func(b string) (string, error) {
			return readAll(DoWithStatus(ctx, NewClient(5*time.Second), Request{URL: b + "/teapot"}))
		}},
		{name: "NewClient", call: func(b string) (string, error) {
			return clientGet(NewClient(5*time.Second), b+"/page?n=2")
		}},
		{name: "NewRetryClient", call: func(b string) (string, error) {
			s1, err := clientGet(NewRetryClient(5*time.Second), b+"/page?n=3")
			if err != nil {
				return "", err
			}
			s2, err := clientGet(NewRetryClient(5*time.Second), b+"/flaky")
			return s1 + "#" + s2, err
		}},
		{name: "NewLegacyTLSClient", call: func(b string) (string, error) {
			return clientGet(NewLegacyTLSClient(5*time.Second), b+"/page?n=4")
		}},
		{name: "NewBrowserTLSClient", tls: true, call: func(b string) (string, error) {
			return clientGet(NewBrowserTLSClient(15*time.Second), b+"/page?n=5")
		}},
	}
}

// Record against a live httptest server through every entry point, shut the
// server down, replay, and get the same answer back.
func TestRecordThenReplayEveryEntryPoint(t *testing.T) {
	for _, sc := range scenarios() {
		t.Run(sc.name, func(t *testing.T) {
			dir := t.TempDir()
			srv, _ := fixtureServer(sc.tls)
			if sc.tls {
				pool := x509.NewCertPool()
				pool.AddCert(srv.Certificate())
				prev := browserRootCAs.Load()
				browserRootCAs.Store(pool)
				t.Cleanup(func() { browserRootCAs.Store(prev) })
			}
			base := srv.URL

			var recorded string
			t.Run("record", func(t *testing.T) {
				RecordTo(t, dir)
				var err error
				if recorded, err = sc.call(base); err != nil {
					t.Fatal(err)
				}
			})
			srv.Close()

			files, _ := filepath.Glob(filepath.Join(dir, "*"+exchangeSuffix))
			if len(files) == 0 {
				t.Fatal("nothing was recorded")
			}

			t.Run("replay", func(t *testing.T) {
				rt := ReplayFixtures(t, dir)
				got, err := sc.call(base)
				if err != nil {
					t.Fatal(err)
				}
				if got != recorded {
					t.Errorf("replay = %q, recorded run = %q", got, recorded)
				}
				rt.AssertAllUsed()
			})
		})
	}
}

func TestRecordingRedactsCredentials(t *testing.T) {
	dir := t.TempDir()
	srv, _ := fixtureServer(false)
	defer srv.Close()
	RecordTo(t, dir)

	ctx := context.Background()
	if _, err := readAll(Do(ctx, NewClient(5*time.Second), Request{URL: srv.URL + "/page?n=1&token=" + secretKey + "&X-Amz-Signature=TOPSECRETSIG", Headers: secretHeaders()})); err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := DoJSON(ctx, NewClient(5*time.Second), Request{
		URL: srv.URL + "/api", Body: []byte(`{"q":"x","password":"TOPSECRETPW","nested":{"api_key":"` + secretKey + `"}}`),
		Headers: map[string]string{"Content-Type": "application/json"},
	}, &v); err != nil {
		t.Fatal(err)
	}
	if err := DoJSON(ctx, NewClient(5*time.Second), Request{
		URL: srv.URL + "/api", Body: []byte("user=bob&password=TOPSECRETFORM"),
		Headers: map[string]string{"Content-Type": "application/x-www-form-urlencoded"},
	}, &v); err != nil {
		t.Fatal(err)
	}

	files, _ := filepath.Glob(filepath.Join(dir, "*"+exchangeSuffix))
	if len(files) != 3 {
		t.Fatalf("recorded %d files, want 3", len(files))
	}
	var all strings.Builder
	for _, f := range files {
		b, _ := os.ReadFile(f)
		all.Write(b)
	}
	for _, leak := range []string{"TOPSECRET"} {
		if strings.Contains(all.String(), leak) {
			t.Errorf("recording contains %q:\n%s", leak, all.String())
		}
	}
	for _, want := range []string{"n=1&token=REDACTED&X-Amz-Signature=REDACTED", "request-header: Cookie: REDACTED",
		"request-header: Authorization: REDACTED", "request-header: Apikey: REDACTED", "response-header: Set-Cookie: REDACTED",
		`\"password\":\"REDACTED\"`, "password=REDACTED", "user=bob"} {
		if !strings.Contains(all.String(), want) {
			t.Errorf("recording lacks %q:\n%s", want, all.String())
		}
	}
}

// A request carrying a different signature than the one recorded still finds
// its recording: both sides scrub before they compare.
func TestReplayMatchesAcrossSignatures(t *testing.T) {
	dir := t.TempDir()
	ex := "method: GET\nurl: https://cdn.example/v.mp4?id=7&sig=OLD\nstatus: 200\n\nok"
	if err := os.WriteFile(filepath.Join(dir, "a"+exchangeSuffix), []byte(ex), 0o644); err != nil {
		t.Fatal(err)
	}
	ReplayFixtures(t, dir)
	got, err := clientGet(NewClient(time.Second), "https://cdn.example/v.mp4?id=7&sig=NEW")
	if err != nil || got != "200|ok" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestRecordingIsConcurrencySafeAndResponseIntact(t *testing.T) {
	dir := t.TempDir()
	srv, _ := fixtureServer(false)
	defer srv.Close()
	RecordTo(t, dir)

	const workers, distinct = 16, 8
	var wg sync.WaitGroup
	errs := make(chan error, workers*distinct)
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := NewClient(5 * time.Second)
			for i := range distinct {
				got, err := clientGet(c, fmt.Sprintf("%s/page?n=%d", srv.URL, i))
				if want := fmt.Sprintf("200|<html>hello page %d</html>", i); err != nil || got != want {
					errs <- fmt.Errorf("worker %d: got %q, err %w, want %q", w, got, err, want)
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}

	files, _ := filepath.Glob(filepath.Join(dir, "*"+exchangeSuffix))
	if want := distinct * workers; len(files) != want {
		t.Errorf("recorded %d files, want %d (one per exchange, repeats numbered)", len(files), want)
	}
	if tmp, _ := filepath.Glob(filepath.Join(dir, ".tmp-*")); len(tmp) != 0 {
		t.Errorf("temp files left behind: %v", tmp)
	}
}

type captureTB struct {
	testing.TB
	mu   sync.Mutex
	errs []string
}

func (c *captureTB) Errorf(format string, args ...any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.errs = append(c.errs, fmt.Sprintf(format, args...))
}

func TestReplayUnmatchedRequestFailsLoudlyAndReportsUnused(t *testing.T) {
	dir := t.TempDir()
	for name, url := range map[string]string{"a": "https://x.example/one", "b": "https://x.example/two"} {
		ex := "method: GET\nurl: " + url + "\nstatus: 200\n\nbody"
		if err := os.WriteFile(filepath.Join(dir, name+exchangeSuffix), []byte(ex), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tb := &captureTB{TB: t}
	rt := NewReplayTransport(tb, dir)
	c := &http.Client{Transport: rt}

	if resp, err := c.Get("https://x.example/one"); err != nil {
		t.Fatal(err)
	} else {
		_ = resp.Body.Close()
	}
	_, err := c.Get("https://x.example/three?q=1")
	var um *UnmatchedError
	if !errors.As(err, &um) || um.URL != "https://x.example/three?q=1" {
		t.Fatalf("err = %v, want UnmatchedError naming the URL", err)
	}
	if len(tb.errs) != 1 || !strings.Contains(tb.errs[0], "GET https://x.example/three?q=1") {
		t.Errorf("test was not failed with the request named: %v", tb.errs)
	}
	if got := rt.Unused(); len(got) != 1 || got[0] != "b"+exchangeSuffix {
		t.Errorf("Unused = %v, want [b%s]", got, exchangeSuffix)
	}
	rt.AssertAllUsed()
	if len(tb.errs) != 2 {
		t.Errorf("AssertAllUsed did not fail for the unused recording: %v", tb.errs)
	}
}

func TestExchangeRoundTripsAndBodyFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "page.html"), []byte("<b>shared</b>\n\nwith blank line"), 0o644); err != nil {
		t.Fatal(err)
	}
	ex, err := ParseExchange([]byte("method: GET\nurl: https://a.example/x\nstatus: 200\nbody-file: page.html\n\n"), dir)
	if err != nil || string(ex.Body) != "<b>shared</b>\n\nwith blank line" {
		t.Fatalf("body-file: %q, %v", ex.Body, err)
	}

	orig := &Exchange{Method: "POST", URL: "https://a.example/api", RequestHeader: http.Header{"Content-Type": {"application/json"}},
		RequestBody: []byte(`{"a":1}`), Status: 201, Header: http.Header{"X-Y": {"z"}}, Body: []byte("line1\n\nline3\x00\xff"), Sequence: 2}
	_, _, orig.RequestSHA = NormalizeRequest(orig.URL, "application/json", orig.RequestBody)
	back, err := ParseExchange(orig.Marshal(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if back.Key() != orig.Key() || back.Sequence != 2 || back.Status != 201 || string(back.Body) != string(orig.Body) || back.Header.Get("X-Y") != "z" {
		t.Errorf("round trip lost data: %+v", back)
	}
}

// Without the variable set the funnel must be a pass-through.
func TestFunnelIsInertByDefault(t *testing.T) {
	if os.Getenv(RecordEnv) != "" {
		t.Skip(RecordEnv + " is set")
	}
	if funnelHooks.Load() != nil {
		t.Error("hooks installed with no recording or replay requested")
	}
}

func TestRecordingStaysInItsDirectory(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "rec")
	r := newRecorder(dir)
	urls := []string{
		"https://example.com/../../../etc/passwd",
		"https://example.com/%2e%2e%2f%2e%2e%2fetc/passwd",
		`https://example.com/..\..\windows`,
		"https://../..",
		"https://example.com/",
	}
	for _, u := range urls {
		r.write(&Exchange{Method: "GET", URL: u, Status: 200})
		r.write(&Exchange{Method: "../../GET", URL: u, Status: 200})
	}
	got, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2*len(urls) {
		t.Errorf("%d files recorded, want %d", len(got), 2*len(urls))
	}
	if out, _ := os.ReadDir(parent); len(out) != 1 {
		t.Errorf("files written outside the recording directory: %v", out)
	}
}
