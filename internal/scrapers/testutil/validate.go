// Package testutil provides helpers for scraper integration tests.
//
// These helpers are only useful from tests built with `-tags integration`,
// but the file itself has no build tag so static analysis (vet, lint) can
// reach it.
package testutil

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

// ValidateScene runs cheap shape checks on a scraped scene. It catches the
// common signs that a scraper is broken without making assumptions about the
// site's specific data. Anything that is *site-specific* (e.g. expected
// performer name, expected duration range) belongs in that scraper's own
// integration test, not here.
func ValidateScene(t *testing.T, s models.Scene) {
	t.Helper()

	for _, problem := range sceneProblems(s) {
		t.Error(problem)
	}
	for _, note := range sceneNotes(s) {
		t.Log(note)
	}
}

// sceneProblems returns one message per shape check the scene fails, or nil if
// it passes. Split out from ValidateScene so the rules are unit-testable
// without a failing *testing.T.
func sceneProblems(s models.Scene) []string {
	var out []string
	if s.ID == "" {
		out = append(out, "scene has empty ID")
	}
	if s.SiteID == "" {
		out = append(out, fmt.Sprintf("scene %q has empty SiteID", s.ID))
	}
	if s.Title == "" {
		out = append(out, fmt.Sprintf("scene %q has empty Title", s.ID))
	}
	if s.URL == "" {
		out = append(out, fmt.Sprintf("scene %q has empty URL", s.ID))
	} else if u, err := url.Parse(s.URL); err != nil || u.Scheme == "" || u.Host == "" {
		out = append(out, fmt.Sprintf("scene %q has malformed URL %q", s.ID, s.URL))
	}
	// Duration is sometimes unavailable from list endpoints; warn but don't fail.
	// Cap is 7 days — generous but catches overflow/unit bugs. JAV compilations can exceed 40h.
	if s.Duration < 0 || s.Duration > 7*24*60*60 {
		out = append(out, fmt.Sprintf("scene %q has implausible Duration %d (expected 0..604800)", s.ID, s.Duration))
	}
	if len(s.Performers) == 0 && s.Studio == "" {
		out = append(out, fmt.Sprintf("scene %q has neither Performers nor Studio", s.ID))
	}
	if s.ScrapedAt.IsZero() {
		out = append(out, fmt.Sprintf("scene %q has zero ScrapedAt", s.ID))
	}
	return out
}

// sceneNotes returns advisory messages that must not fail a test.
func sceneNotes(s models.Scene) []string {
	var out []string
	// Date is unavailable on some sites (e.g. AlternaDudes); warn but don't fail.
	if s.Date.IsZero() {
		out = append(out, fmt.Sprintf("scene %q has zero Date", s.ID))
	}
	// Two scrapers (grandparentsx, seemomsuck) independently hand-rolled their
	// own validation specifically to assert this, which is a good sign the
	// shared harness should. Advisory for now: some sites genuinely publish no
	// thumbnail, and the blast radius across ~1600 sites has not been measured.
	// Promote to a hard failure once a full `make smoke` shows what it catches.
	if s.Thumbnail == "" {
		out = append(out, fmt.Sprintf("scene %q has empty Thumbnail", s.ID))
	}
	// Surrounding whitespace on a name is always a site artefact, never meaning.
	// Aylo serves "Nikki Nuttz " with a trailing space, and 20 other packages
	// append these strings without trimming — but whether their APIs actually
	// carry whitespace is unmeasured, and probing 21 live APIs to find out is a
	// worse use of a smoke run than simply reporting it when it appears.
	//
	// Advisory, not a failure, for two reasons: the user-visible harm is already
	// fixed downstream (match.MergeScenes trims before anything is written to
	// Stash or an NFO, and both write paths go through it), and a hard failure
	// here would break scrapers over a cosmetic detail in stored JSON. Promote it
	// once a full `make smoke` shows the real list.
	for _, p := range s.Performers {
		if p != strings.TrimSpace(p) {
			out = append(out, fmt.Sprintf("scene %q has performer %q with surrounding whitespace", s.ID, p))
		}
	}
	for _, t := range s.Tags {
		if t != strings.TrimSpace(t) {
			out = append(out, fmt.Sprintf("scene %q has tag %q with surrounding whitespace", s.ID, t))
		}
	}
	return out
}

// RunLiveScrape exercises a scraper against a live URL and validates the
// first `limit` scenes. It cancels the context after `limit` is reached so
// the scraper goroutine exits cleanly, then drains the channel.
//
// The first scene is logged in full (via t.Logf) so a developer running
// `go test -v` can eyeball the field mapping after a scraper change.
//
// On transient network failures (0 scenes returned), retries once after a
// short pause before failing the test.
//
// Fails the test if no scenes are returned or any scene fails ValidateScene.
func RunLiveScrape(t *testing.T, s scraper.StudioScraper, studioURL string, limit int) {
	t.Helper()

	if !s.MatchesURL(studioURL) {
		t.Fatalf("scraper %s does not match URL %s", s.ID(), studioURL)
	}

	const maxAttempts = 2
	var lastErrs []error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		count, errs := runOnce(t, s, studioURL, limit, attempt < maxAttempts)
		if count > 0 {
			return
		}
		lastErrs = errs
		if attempt < maxAttempts {
			t.Logf("%s: 0 scenes on attempt %d, retrying after 3s", s.ID(), attempt)
			time.Sleep(3 * time.Second)
		}
	}

	// A scrape that returned nothing is either a scraper regression or a site
	// that has stopped serving. Only the second is out of our hands, so say
	// which it is instead of reporting both as a broken scraper.
	if reason, down := siteIsDown(studioURL, lastErrs); down {
		t.Skipf("%s: %s — %s. The scraper is untested, not known-broken; "+
			"re-run when the site is back.", s.ID(), reason, studioURL)
	}
	t.Fatalf("%s: no scenes returned from %s after %d attempts", s.ID(), studioURL, maxAttempts)
}

// siteIsDown reports whether a scrape returned nothing because the site is not
// serving rather than because the scraper broke.
//
// It is consulted only after a scrape has already failed, never as a gate
// before one. That ordering is deliberate: some CMSes serve real content under
// a 5xx (SexMex does), and pre-checking the status would skip scrapers that
// work perfectly well.
func siteIsDown(studioURL string, errs []error) (string, bool) {
	// The scrape's own errors are the better evidence when there are any: they
	// name the URL the scraper actually could not fetch, which is often not the
	// studio URL at all (a WordPress REST endpoint under it, say).
	// A run that only timed out proves nothing by itself — the deadline may be
	// ours — so let the site answer rather than deciding from the errors.
	if allTimeouts(errs) {
		if reason, ok := probeSite(studioURL); ok {
			return reason, true
		}
		return "", false
	}
	if len(errs) > 0 {
		first := ""
		for _, err := range errs {
			reason, ok := siteSideError(err)
			if !ok {
				// Not obviously the site's fault — a parse failure or a 4xx.
				// Report it as a failure, unless the site answers with a bot
				// check (see botChallenge) or the 4xx is the site's own
				// maintenance notice (see underMaintenance).
				if reason, ok := botChallenge(studioURL, err); ok {
					return reason, true
				}
				if is4xx(err) {
					if reason, ok := underMaintenance(studioURL); ok {
						return reason, true
					}
					return homePageGone(studioURL)
				}
				// A parse failure is ours unless the site has stopped serving
				// pages at all (see placeholderHome) or sends them elsewhere.
				if reason, ok := placeholderHome(studioURL); ok {
					return reason, true
				}
				return redirectsAway(studioURL)
			}
			if first == "" {
				first = reason
			}
		}
		return first, true
	}
	// No errors at all: the scraper walked a page and found nothing in it.
	// That is usually a parser regression, so ask the site directly.
	return probeSite(studioURL)
}

// siteSideError reports whether err means the site failed, as opposed to the
// scraper asking it for the wrong thing.
func siteSideError(err error) (string, bool) {
	var se *httpx.StatusError
	if errors.As(err, &se) {
		if se.StatusCode >= 500 {
			return fmt.Sprintf("the site answers HTTP %d", se.StatusCode), true
		}
		// 4xx is far more often a URL the scraper built wrongly than a site
		// that has gone away, so it stays a failure.
		return "", false
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return fmt.Sprintf("the domain does not resolve (%s)", dnsErr.Err), true
	}
	var certErr *tls.CertificateVerificationError
	if errors.As(err, &certErr) {
		return fmt.Sprintf("the site's TLS certificate is not valid (%s)", certErr.Err), true
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return fmt.Sprintf("the site refused the connection (%s)", opErr.Err), true
	}
	// A timeout is deliberately not site-side *on its own*: it is as likely to
	// be a client deadline set below the origin's own ceiling, which is our bug
	// to fix. classifyZeroScene falls through to the probe when every error was
	// a timeout, so the site gets to answer for itself.
	return "", false
}

// allTimeouts reports whether every error was a deadline rather than a refusal
// or a status. A run that only timed out proves nothing by itself, so the
// caller probes the site instead of failing outright.
func allTimeouts(errs []error) bool {
	if len(errs) == 0 {
		return false
	}
	for _, err := range errs {
		if !errors.Is(err, context.DeadlineExceeded) && !os.IsTimeout(err) {
			return false
		}
	}
	return true
}

// redirectsAway reports a studio URL that now leads to another domain. A
// request that fails says nothing: the scrape itself did get pages.
func redirectsAway(studioURL string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	resp, err := httpx.DoWithStatus(ctx, httpx.NewClient(20*time.Second), httpx.Request{
		URL:     studioURL,
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
	})
	if err != nil {
		return "", false
	}
	defer func() { _ = resp.Body.Close() }()
	return offDomain(studioURL, resp)
}

// offDomain reads a redirect to somebody else's domain as a site that was
// parked, sold or folded into another brand: the catalogue the scraper was
// written against is not there.
func offDomain(studioURL string, resp *http.Response) (string, bool) {
	if final := resp.Request.URL; final != nil && !sameSite(studioURL, final) {
		return fmt.Sprintf("the site redirects to %s, a different domain", final.Host), true
	}
	return "", false
}

// probeSite asks the studio URL whether it is still serving this site.
//
// It must ask the way a scraper does. A bare client sending only a User-Agent
// is not the request the site answered a moment ago, and the difference is not
// academic: Score Group's CDN resets the HTTP/2 stream for a header set that
// thin, so 36 of its 93 sites reported "the site could not be reached" — and
// therefore skipped — while every one of them returned 200 to the same probe
// with browser headers. The probe decides whether a 0-scene run is the site's
// fault or ours, so a probe that fails for its own reasons excuses the scraper
// from a verdict it should have faced. `DoWithStatus` is used rather than `Do`
// because the status is what is being inspected.
func probeSite(studioURL string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	resp, err := httpx.DoWithStatus(ctx, httpx.NewClient(20*time.Second), httpx.Request{
		URL:     studioURL,
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
	})
	if err != nil {
		if reason, ok := siteSideError(err); ok {
			return reason, true
		}
		return fmt.Sprintf("the site could not be reached (%v)", err), true
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	if resp.StatusCode >= 500 {
		return fmt.Sprintf("the site answers HTTP %d", resp.StatusCode), true
	}
	if reason, ok := cmsOutage(body); ok {
		return reason, true
	}
	return offDomain(studioURL, resp)
}

// cmsOutageRe matches the page Elevated X serves in place of a tour when the
// operator's licence lapses. It arrives under HTTP 200, so nothing else in the
// probe can tell it from a catalogue that has gone empty. The page's first
// sentence carries the vendor's own typo; this matches the second, which is
// present in every instance seen and needs no misspell exemption.
var cmsOutageRe = lazyre.New(`(?i)Your license key expired|log into your CMS admin panel`)

// cmsOutage reports whether a body is a CMS serving an outage page rather than
// the site. It is the same judgement as a 5xx — the site is not serving its
// catalogue — but the status code does not say so.
func cmsOutage(body []byte) (string, bool) {
	if cmsOutageRe.Match(body) {
		return "the site's CMS licence has expired (it serves a product-key error instead of the tour)", true
	}
	return "", false
}

func is4xx(err error) bool {
	var se *httpx.StatusError
	return errors.As(err, &se) && se.StatusCode >= 400 && se.StatusCode < 500
}

// maintenanceTitleRe matches a page whose <title> announces maintenance —
// Heyzo's Cloudflare front answers every path with
// 「メンテナンスのお知らせ」 under HTTP 403.
var maintenanceTitleRe = lazyre.New(`(?is)<title>[^<]*(?:メンテナンス|under maintenance|maintenance mode|scheduled maintenance)[^<]*</title>`)

// botChallenge reports a run stopped by a bot check: the scraper says so, or
// the studio page carries the header Cloudflare's challenge names itself in.
func botChallenge(studioURL string, err error) (string, bool) {
	const reason = "the site answers with a bot check, which fss does not solve"
	if errors.Is(err, httpx.ErrBotCheck) {
		return reason, true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	resp, err := httpx.DoWithStatus(ctx, httpx.NewClient(20*time.Second), httpx.Request{
		URL:     studioURL,
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
	})
	if err != nil {
		return "", false
	}
	_ = resp.Body.Close()
	if resp.Header.Get("Cf-Mitigated") == "challenge" {
		return reason, true
	}
	return "", false
}

// underMaintenance is the one way a 4xx run may skip: the studio page itself
// is a maintenance notice. Any other 4xx stays a failure, since it is usually
// a URL the scraper built wrongly.
func underMaintenance(studioURL string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	resp, err := httpx.DoWithStatus(ctx, httpx.NewClient(20*time.Second), httpx.Request{
		URL:     studioURL,
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
	})
	if err != nil {
		return "", false
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return maintenanceNotice(body)
}

// homePageGone reports a site whose own home page answers 404 or 410. A
// scraper that builds a wrong URL cannot cause that, so it is the site that
// went away (PEA-TV's host serves a stock LiteSpeed 404 on every path).
func homePageGone(studioURL string) (string, bool) {
	u, err := url.Parse(studioURL)
	if err != nil || u.Host == "" {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	resp, err := httpx.DoWithStatus(ctx, httpx.NewClient(20*time.Second), httpx.Request{
		URL:     u.Scheme + "://" + u.Host + "/",
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
	})
	if err != nil {
		return "", false
	}
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		return fmt.Sprintf("the site's home page itself answers HTTP %d", resp.StatusCode), true
	}
	return "", false
}

// placeholderHome reports a site whose home page is no longer a page: a few
// bytes of plain text and no markup at all (VR Allure answers every path with
// just "vrallure.com"). A parser regression cannot cause that.
func placeholderHome(studioURL string) (string, bool) {
	u, err := url.Parse(studioURL)
	if err != nil || u.Host == "" {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	resp, err := httpx.DoWithStatus(ctx, httpx.NewClient(20*time.Second), httpx.Request{
		URL:     u.Scheme + "://" + u.Host + "/",
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
	})
	if err != nil {
		return "", false
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return placeholderPage(body)
}

// parkedRe matches the tracking pixel of a service that parks lapsed domains
// (cumfortune.com, 2026-12).
var parkedRe = lazyre.New(`cdn-fileserver\.com/bping\.php`)

func placeholderPage(body []byte) (string, bool) {
	if parkedRe.Match(body) {
		return "the domain has lapsed and serves a parking page", true
	}
	b := strings.TrimSpace(string(body))
	if len(b) < 256 && !strings.Contains(b, "<") {
		return fmt.Sprintf("the site's home page is a placeholder (%q)", b), true
	}
	return "", false
}

func maintenanceNotice(body []byte) (string, bool) {
	if maintenanceTitleRe.Match(body) {
		return "the site is serving a maintenance notice", true
	}
	return "", false
}

// sameSite compares hosts, counting a move to or from a subdomain ("tour.")
// as the same site: the scraper has to follow it.
func sameSite(requested string, final *url.URL) bool {
	u, err := url.Parse(requested)
	if err != nil {
		return true
	}
	from, to := strings.TrimPrefix(u.Hostname(), "www."), strings.TrimPrefix(final.Hostname(), "www.")
	return from == to || strings.HasSuffix(to, "."+from) || strings.HasSuffix(from, "."+to)
}

func runOnce(t *testing.T, s scraper.StudioScraper, studioURL string, limit int, tolerateErrors bool) (int, []error) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	// Workers is deliberately left unset: every scraper now honours the flag
	// (scraper.WorkerCount), so pinning a number here throttles the live tests
	// below each scraper's own default and pushes the slow ones past the
	// deadline. Zero means "use the scraper's default", which is what a plain
	// `fss scrape` does.
	ch, err := s.ListScenes(ctx, studioURL, scraper.ListOpts{})
	if err != nil {
		if tolerateErrors {
			t.Logf("ListScenes(%s): %v (will retry)", studioURL, err)
			return 0, []error{err}
		}
		t.Fatalf("ListScenes(%s): %v", studioURL, err)
	}

	count := 0
	errCount := 0
	var errs []error
	var seen []models.Scene
	for result := range ch {
		switch result.Kind {
		case scraper.KindError:
			errCount++
			errs = append(errs, result.Err)
			t.Logf("scene error: %v", result.Err)
			continue
		case scraper.KindTotal, scraper.KindStoppedEarly:
			continue
		case scraper.KindScene:
			if result.Err != nil {
				errCount++
				errs = append(errs, result.Err)
				t.Logf("scene %s without detail: %v", result.Scene.ID, result.Err)
			}
		}

		count++
		if count == 1 {
			t.Logf("first scene from %s: %+v", s.ID(), result.Scene)
		}

		seen = append(seen, result.Scene)
		ValidateScene(t, result.Scene)

		if count >= limit {
			cancel()
			break
		}
	}

	for range ch {
	}

	// Not gated on tolerateErrors: a repeated ID is a scraper bug, not a
	// transient network failure, so retrying cannot change it.
	for _, id := range duplicateIDs(seen) {
		t.Errorf("%s: scene ID %q emitted more than once", s.ID(), id)
	}

	// Errors used to be logged and nothing more, so a scraper erroring on most
	// of its fetches still passed as long as `limit` scenes survived — the
	// suite detected "dead" but not "degraded". Failing on *any* error would be
	// too strict (a single bad detail page among thousands is normal), so the
	// signal is: errors occurred AND the scrape could not even reach `limit`.
	// A site with genuinely fewer than `limit` scenes produces no errors, so it
	// is unaffected.
	// Gated on count > 0: a run that collected nothing at all is classified by
	// RunLiveScrape, which can tell a site outage from a scraper regression.
	// Failing it here would mark the test before that decision is made.
	if !tolerateErrors && errCount > 0 && count > 0 && count < limit {
		t.Errorf("%s: %d scene error(s) and only %d/%d scenes — the scrape is degraded, not just slow",
			s.ID(), errCount, count, limit)
	}

	t.Logf("%s: validated %d scenes (limit %d, %d error(s))", s.ID(), count, limit, errCount)
	return count, errs
}

// CollectScenes drains a SceneResult channel, returning all scenes.
// Progress and StoppedEarly signals are silently skipped.
// Errors fail the test via t.Errorf so the remaining scenes are still collected.
func CollectScenes(t *testing.T, ch <-chan scraper.SceneResult) []models.Scene {
	t.Helper()
	scenes, _ := collectAll(t, ch)
	return scenes
}

// CollectScenesWithStop drains a SceneResult channel, returning all scenes
// and whether a StoppedEarly signal was received.
func CollectScenesWithStop(t *testing.T, ch <-chan scraper.SceneResult) ([]models.Scene, bool) {
	t.Helper()
	return collectAll(t, ch)
}

func collectAll(t *testing.T, ch <-chan scraper.SceneResult) ([]models.Scene, bool) {
	t.Helper()
	scenes, stoppedEarly, errs := drain(ch)
	for _, err := range errs {
		t.Errorf("unexpected error: %v", err)
	}
	for _, id := range duplicateIDs(scenes) {
		t.Errorf("scene ID %q emitted more than once", id)
	}
	return scenes, stoppedEarly
}

// duplicateIDs returns every scene ID that appears more than once, in order of
// first repeat.
//
// The store is keyed on (id, site_id), so two scenes sharing an ID silently
// collapse into one at Save: the scrape reports N scenes and the file holds
// fewer, with no error anywhere. That makes a non-unique ID — a slug collision,
// a fallback to a constant, a listing that repeats across pages — a data-loss
// bug that no other check catches.
func duplicateIDs(scenes []models.Scene) []string {
	seen := make(map[string]bool, len(scenes))
	reported := make(map[string]bool)
	var dupes []string
	for _, sc := range scenes {
		if seen[sc.ID] && !reported[sc.ID] {
			reported[sc.ID] = true
			dupes = append(dupes, sc.ID)
		}
		seen[sc.ID] = true
	}
	return dupes
}

// drain reads a SceneResult channel to completion, separating scenes, the
// StoppedEarly signal, and errors. Split out from collectAll so the channel
// bookkeeping is unit-testable without a failing *testing.T.
func drain(ch <-chan scraper.SceneResult) (scenes []models.Scene, stoppedEarly bool, errs []error) {
	for r := range ch {
		switch r.Kind {
		case scraper.KindTotal:
			continue
		case scraper.KindStoppedEarly:
			stoppedEarly = true
			continue
		case scraper.KindError:
			errs = append(errs, r.Err)
			continue
		case scraper.KindScene:
			if r.Err != nil {
				errs = append(errs, r.Err)
			}
			scenes = append(scenes, r.Scene)
		}
	}
	return scenes, stoppedEarly, errs
}

// cancelDrainTimeout is how long AssertCancellable waits for a cancelled
// scraper to close its channel. Generous because it is spent only by a scraper
// that is genuinely broken; a working one returns as soon as it closes. The
// tests that exercise the failure paths shorten it.
var cancelDrainTimeout = 10 * time.Second

// cancelQuietPeriod is how long AssertCancellable waits after cancel before it
// first looks at the channel, so cancellation has propagated everywhere.
var cancelQuietPeriod = 250 * time.Millisecond

// cancelPollInterval is the spacing of the non-blocking looks at the channel.
const cancelPollInterval = 5 * time.Millisecond

// AssertCancellable checks that a scraper stops when its context is cancelled.
//
// Every scraper must select on ctx.Done() in the sends to its output channel,
// and helper loops must check ctx.Err() each iteration — otherwise a cancelled
// scrape leaks a goroutine that keeps fetching pages nobody reads. Deleting
// that select breaks nothing any other test asserts, which is why this exists.
//
// The scraper must already be pointed at a test server; studioURL is passed
// through untouched. The channel under test must be unbuffered (cap 0): a
// buffer lets a bare send complete with no reader, so a leak would pass. The
// rule:
//
//  1. Receive one result (a channel closed before that skips the test), then
//     cancel.
//  2. Wait cancelQuietPeriod, then look at the channel with non-blocking
//     receives every cancelPollInterval until it closes or cancelDrainTimeout
//     passes. Closed is success. Timing out fails, as does receiving any value.
//
// Why a received value proves a leak, and a guarded scraper cannot fail: on an
// unbuffered channel a non-blocking receive succeeds only if a sender is
// already parked in the channel's queue. After cancel returns, a sender
// selecting on ctx.Done() has either been dequeued by the cancellation or, if
// it arrives later, finds Done ready and no receiver, so it takes Done and
// never parks. Only a send with no ctx case stays parked, however late it
// arrives and however slow the scraper's other work is. The test never blocks
// on a receive, so it cannot rescue a bare send.
//
// Not seen: a worker blocked on an internal channel or HTTP call that ignores
// ctx while a guarded forwarder closes the output; the output closes, so the
// check passes and the worker leaks. Not usable on scrapers that fetch
// everything in one request and then stream from memory: those have nothing
// left to cancel, so add it where a scrape does real work between sends.
func AssertCancellable(t testing.TB, s scraper.StudioScraper, studioURL string, opts scraper.ListOpts) {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ch, err := s.ListScenes(ctx, studioURL, opts)
	if err != nil {
		t.Fatalf("ListScenes(%s): %v", studioURL, err)
	}
	if cap(ch) != 0 {
		t.Fatalf("%s: output channel has a buffer of %d; AssertCancellable needs an "+
			"unbuffered channel, since a buffered one lets a send that ignores ctx.Done() "+
			"complete with nobody reading", s.ID(), cap(ch))
	}

	// Wait for the scrape to actually start before cancelling, so this tests
	// mid-flight cancellation rather than a cancel that lands before the first
	// fetch. A closed channel here just means the scrape finished first.
	if _, ok := <-ch; !ok {
		t.Skip("scraper finished before it could be cancelled — nothing to assert")
	}
	cancel()
	time.Sleep(cancelQuietPeriod)

	deadline := time.Now().Add(cancelDrainTimeout)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
			t.Fatalf("%s: a result was still being sent after cancellation with nobody "+
				"reading — a send is not selecting on ctx.Done(), and it would block "+
				"forever and leak the goroutine", s.ID())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: channel still open %s after cancellation — the scraper is "+
				"not selecting on ctx.Done() and leaks a goroutine per cancelled scrape",
				s.ID(), cancelQuietPeriod+cancelDrainTimeout)
		}
		time.Sleep(cancelPollInterval)
	}
}

// SkipIfPlaceholder skips the test if the URL still looks like a placeholder
// (contains "REPLACE-ME"). Use this for scrapers where the maintainer hasn't
// yet picked a verified live URL.
func SkipIfPlaceholder(t *testing.T, studioURL string) {
	t.Helper()
	if isPlaceholder(studioURL) {
		t.Skipf("placeholder URL — edit liveStudioURL in this file with a verified studio URL")
	}
}

func isPlaceholder(studioURL string) bool {
	return strings.Contains(studioURL, "REPLACE-ME")
}

// Gate bounds how many parallel subtests hit a site at once.
//
// A table-driven live test that calls t.Parallel() for every row fans out to
// whatever -parallel allows, which for a network whose sites share one CDN is a
// burst against a single origin: Score Group's CDN answers ~40 of its 93 sites
// with an HTTP/2 stream reset under that load, while every one of them returns
// 200 when fetched on its own. The reset classifies as site-side and skips, so
// the result is silently fewer scrapers tested rather than a failure.
//
// Use it as the first two lines of the subtest:
//
//	t.Parallel()
//	gate.Enter(t)
type Gate chan struct{}

// NewGate returns a Gate admitting at most n subtests at a time.
func NewGate(n int) Gate {
	if n < 1 {
		n = 1
	}
	return make(Gate, n)
}

// Enter blocks until a slot is free and releases it when the test ends.
func (g Gate) Enter(t *testing.T) {
	t.Helper()
	g <- struct{}{}
	t.Cleanup(func() { <-g })
}
