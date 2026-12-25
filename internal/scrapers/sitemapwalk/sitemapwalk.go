// Package sitemapwalk reads XML sitemaps as a stream: a sitemap index, the
// child files it lists, and the <url> entries in each. No file is held in
// memory whole, so a 50 MB sitemap costs a token buffer, not 50 MB.
//
// Every request goes through httpx. Walk paces its requests; Fetch does not.
package sitemapwalk

import (
	"bufio"
	"compress/gzip"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/parseutil"
	"github.com/Anastylosis/FSS/scraper"
)

// MaxFileBytes caps one sitemap file after decompression. The sitemap protocol
// allows 50 MB uncompressed; Clips4Sale's clip sitemaps are about 44 MB.
const MaxFileBytes int64 = 100 << 20

// maxDepth bounds index nesting: an index, an index it lists, then url sets.
const maxDepth = 3

// Entry is one <url> of a url set, or one <sitemap> of an index.
type Entry struct {
	Loc string `xml:"loc"`
	// LastMod is the raw <lastmod>, empty when absent. It is a modification
	// time, not a publish date.
	LastMod string `xml:"lastmod"`
	// Videos holds the entry's Google video-sitemap extension elements.
	Videos []Video `xml:"http://www.google.com/schemas/sitemap-video/1.1 video"`
}

// Video is the part of a <video:video> element callers read; values are raw.
type Video struct {
	PublicationDate string   `xml:"publication_date"`
	Uploader        Uploader `xml:"uploader"`
}

// Uploader is <video:uploader>; Info is its info attribute, a URL of the
// uploader's page.
type Uploader struct {
	Info string `xml:"info,attr"`
}

// Kind says which element an Entry came from.
type Kind int

const (
	// URL is a <url> entry of a url set.
	URL Kind = iota
	// Child is a <sitemap> entry of a sitemap index.
	Child
)

// ErrTooLarge is returned for a file that exceeds MaxFileBytes.
var ErrTooLarge = fmt.Errorf("sitemap exceeds %d bytes", MaxFileBytes)

// fileLimit is MaxFileBytes; tests lower it.
var fileLimit = MaxFileBytes

// Decode streams the entries of one sitemap document from r. A gzip stream
// (a .xml.gz file served without Content-Encoding) is recognised by its magic
// bytes and decompressed. The document's root must be <urlset> or
// <sitemapindex>; anything else, including an empty body, is an error, so an
// HTML page served with status 200 never reads as an empty sitemap. Entries
// with an empty <loc> are skipped. An error from fn stops the decode and is
// returned as is.
func Decode(r io.Reader, fn func(Entry, Kind) error) error {
	br := bufio.NewReader(r)
	var src io.Reader = br
	if magic, _ := br.Peek(2); len(magic) == 2 && magic[0] == 0x1f && magic[1] == 0x8b {
		zr, err := gzip.NewReader(br)
		if err != nil {
			return fmt.Errorf("gzip: %w", err)
		}
		defer func() { _ = zr.Close() }()
		src = zr
	}
	return decodeXML(&capReader{r: src, left: fileLimit}, fn)
}

func decodeXML(r io.Reader, fn func(Entry, Kind) error) error {
	d := parseutil.NewXMLDecoder(r)
	var want string
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if want == "" {
			switch se.Name.Local {
			case "urlset":
				want = "url"
			case "sitemapindex":
				want = "sitemap"
			default:
				return fmt.Errorf("not a sitemap: root element <%s>", se.Name.Local)
			}
			continue
		}
		if se.Name.Local != want {
			if err := d.Skip(); err != nil {
				return err
			}
			continue
		}
		var e Entry
		if err := d.DecodeElement(&e, &se); err != nil {
			return err
		}
		e.Loc = strings.TrimSpace(e.Loc)
		e.LastMod = strings.TrimSpace(e.LastMod)
		if e.Loc == "" {
			continue
		}
		kind := URL
		if want == "sitemap" {
			kind = Child
		}
		if err := fn(e, kind); err != nil {
			return &visitError{err}
		}
	}
	if want == "" {
		return errors.New("not a sitemap: no root element")
	}
	return nil
}

// visitError keeps a callback's error apart from a decode error, so Fetch
// returns it unwrapped rather than as a parse failure.
type visitError struct{ err error }

func (e *visitError) Error() string { return e.err.Error() }
func (e *visitError) Unwrap() error { return e.err }

// capReader fails once more than left bytes have been read, and remembers a
// read error so a dropped connection is not reported as a parse failure.
type capReader struct {
	r       io.Reader
	left    int64
	readErr error
}

func (c *capReader) Read(p []byte) (int, error) {
	if c.left <= 0 {
		return 0, ErrTooLarge
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	if err != nil && !errors.Is(err, io.EOF) {
		c.readErr = err
	}
	return n, err
}

// Fetch makes one unpaced GET of sitemapURL and streams its entries to fn.
// Errors carry the URL: a failed request keeps httpx's classification, an
// unreadable document is a scraper.ParseError, a cancelled ctx is ctx.Err(),
// and fn's own error is returned unwrapped.
func Fetch(ctx context.Context, client *http.Client, sitemapURL string, headers map[string]string, fn func(Entry, Kind) error) error {
	resp, err := httpx.Do(ctx, client, httpx.Request{URL: sitemapURL, Headers: headers})
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("fetching sitemap %s: %w", sitemapURL, err)
	}
	defer func() { _ = resp.Body.Close() }()

	cr := &capReader{r: resp.Body, left: fileLimit}
	err = Decode(cr, fn)
	var ve *visitError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &ve):
		return ve.err
	case ctx.Err() != nil:
		return ctx.Err()
	case cr.readErr != nil:
		return fmt.Errorf("reading sitemap %s: %w", sitemapURL, cr.readErr)
	default:
		return scraper.ParseError(sitemapURL, err)
	}
}

// PaceRequest takes one pacer slot for the n-th request (from 0) of a
// sequence: with a Pacer on ctx it waits for the next slot, which is free for
// a run's first request; without one, request 0 goes at once and each later
// one sleeps delay. It reports false if ctx ended first.
func PaceRequest(ctx context.Context, n int, delay time.Duration) bool {
	if p := scraper.PacerFrom(ctx); p != nil {
		return p.Wait(ctx)
	}
	if n == 0 {
		return ctx.Err() == nil
	}
	return scraper.Pace(ctx, delay)
}

// paceRequest is swapped by tests to count slots.
var paceRequest = PaceRequest

// Walker walks a sitemap index and its child files, depth first, in the order
// the index lists them. A Walker is not safe for concurrent use; its request
// count spans calls, so a second Walk on one Walker starts paced.
//
// fn runs while the response is open, and the client's timeout covers
// reading the body: fn must return promptly, or a large file is cut short.
type Walker struct {
	// Client makes the requests.
	Client *http.Client
	// Headers are sent with every request. Leave Accept-Encoding unset: the
	// transport then asks for gzip and decodes it.
	Headers map[string]string
	// Delay spaces requests when ctx carries no Pacer.
	Delay time.Duration
	// Follow decides whether a child file listed in an index is fetched; nil
	// fetches every one. It sees each child's <loc> as listed.
	Follow func(loc string) bool
	// ChildDone, when set, runs after each followed child file was read
	// without error; an error it returns counts as that file's failure. A
	// caller uses it to refuse a well-formed file that held nothing it wants.
	ChildDone func(loc string) error

	requests int
}

// Walk fetches rootURL, a url set or an index, and calls fn for every <url>
// entry it reaches. Each request takes one pacer slot (see PaceRequest).
//
// A failure of rootURL itself, a cancelled ctx, or an error from fn ends the
// walk and is returned at once. A child file that cannot be fetched or read is
// skipped: the walk goes on, and every such failure is returned at the end,
// joined, so the caller knows the list is incomplete. Entries a child yielded
// before it failed have been passed to fn. Each child URL is fetched at most
// once per Walk, and nesting deeper than an index of indexes is an error.
func (w *Walker) Walk(ctx context.Context, rootURL string, fn func(Entry) error) error {
	st := &walkState{visited: map[string]bool{rootURL: true}}
	st.fn = func(e Entry) error {
		if err := fn(e); err != nil {
			st.fnErr = err
			return err
		}
		return nil
	}
	if err := w.walk(ctx, rootURL, 1, st); err != nil {
		return err
	}
	return errors.Join(st.childErrs...)
}

type walkState struct {
	visited   map[string]bool
	childErrs []error
	fn        func(Entry) error
	fnErr     error
}

func (w *Walker) walk(ctx context.Context, u string, depth int, st *walkState) error {
	if !paceRequest(ctx, w.requests, w.Delay) {
		return ctx.Err()
	}
	w.requests++
	scraper.Debugf(2, "sitemapwalk: fetching %s", u)
	var children []string
	err := Fetch(ctx, w.Client, u, w.Headers, func(e Entry, k Kind) error {
		if k == Child {
			children = append(children, e.Loc)
			return nil
		}
		return st.fn(e)
	})
	if err != nil {
		return err
	}
	if len(children) > 0 && depth >= maxDepth {
		st.childErrs = append(st.childErrs, scraper.ParseError(u, fmt.Errorf("sitemap index nested deeper than %d levels", maxDepth)))
		return nil
	}
	for _, c := range children {
		if st.visited[c] || (w.Follow != nil && !w.Follow(c)) {
			continue
		}
		st.visited[c] = true
		err := w.walk(ctx, c, depth+1, st)
		if err == nil && w.ChildDone != nil {
			if err = w.ChildDone(c); err != nil {
				st.childErrs = append(st.childErrs, err)
				continue
			}
		}
		switch {
		case err == nil:
		case st.fnErr != nil:
			return st.fnErr
		case ctx.Err() != nil:
			return ctx.Err()
		default:
			st.childErrs = append(st.childErrs, err)
		}
	}
	return nil
}
