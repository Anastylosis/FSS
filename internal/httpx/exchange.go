package httpx

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Exchange is one recorded request/response pair.
//
// On disk it is a line-oriented text file so a recording reads and diffs like
// the page it captured, and can be trimmed by hand:
//
//	# fss exchange v1
//	method: GET
//	url: https://example.com/a?token=REDACTED&page=2
//	request-header: Accept: text/html
//	status: 200
//	response-header: Content-Type: text/html
//
//	<response body, raw bytes, to end of file>
//
// A POST adds `request-body: "<quoted>"` (redacted; omitted above 4 KiB) and
// `request-body-sha256: <hex>`. A second exchange for the same request (a
// retried 503, a paginated cursor) carries `sequence: 2`. A hand-written
// fixture may use `body-file: ../detail.html` instead of an inline body.
type Exchange struct {
	Method        string
	URL           string // credential-bearing query parameters redacted
	RequestHeader http.Header
	RequestBody   []byte // redacted; nil when absent or too large to inline
	RequestSHA    string // sha256 of the redacted request body; empty for none
	Status        int
	Header        http.Header
	Body          []byte
	Sequence      int
}

const (
	redacted       = "REDACTED"
	maxInlineBody  = 4096
	exchangeSuffix = ".exchange"
)

// Key is what replay matches on: method, redacted URL and request-body hash.
func (e *Exchange) Key() string { return requestKey(e.Method, e.URL, e.RequestSHA) }

func requestKey(method, u, sha string) string { return method + " " + u + " " + sha }

// NormalizeRequest returns the redacted URL, redacted body and body hash that
// recording stores and replay matches on, so a request carrying a live
// signature finds the recording that was stored with the signature scrubbed.
func NormalizeRequest(rawURL, contentType string, body []byte) (u string, redactedBody []byte, sha string) {
	u = redactURLParams(rawURL)
	if len(body) == 0 {
		return u, nil, ""
	}
	redactedBody = redactBody(contentType, body)
	sum := sha256.Sum256(redactedBody)
	return u, redactedBody, hex.EncodeToString(sum[:])
}

func sensitiveName(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	switch n {
	case "key", "auth", "sig", "sid", "exp", "pass", "hdnea", "policy", "jwt", "bearer":
		return true
	}
	for _, s := range []string{"token", "secret", "signature", "password", "passwd", "apikey", "api_key", "api-key",
		"cookie", "authorization", "session", "csrf", "xsrf", "expires", "credential", "x-amz-", "x-goog-"} {
		if strings.Contains(n, s) {
			return true
		}
	}
	return strings.HasSuffix(n, "key") || strings.HasSuffix(n, "_auth")
}

// redactPairs scrubs the values of sensitive names in an `a=b&c=d` string,
// leaving order and escaping of everything else untouched.
func redactPairs(raw string) string {
	if raw == "" {
		return raw
	}
	parts := strings.Split(raw, "&")
	for i, p := range parts {
		name, _, ok := strings.Cut(p, "=")
		if !ok {
			continue
		}
		if dec, err := url.QueryUnescape(name); err == nil {
			name = dec
		}
		if sensitiveName(name) {
			parts[i] = p[:strings.Index(p, "=")+1] + redacted
		}
	}
	return strings.Join(parts, "&")
}

func redactURLParams(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	u.Fragment, u.RawFragment = "", ""
	u.User = nil
	u.RawQuery = redactPairs(u.RawQuery)
	return u.String()
}

func redactBody(contentType string, body []byte) []byte {
	ct := strings.ToLower(contentType)
	switch {
	case strings.Contains(ct, "x-www-form-urlencoded"):
		return []byte(redactPairs(string(body)))
	case strings.Contains(ct, "json") || (ct == "" && (body[0] == '{' || body[0] == '[')):
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err != nil || dec.More() {
			return body
		}
		var out bytes.Buffer
		enc := json.NewEncoder(&out)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(redactJSON(v)); err != nil {
			return body
		}
		return bytes.TrimRight(out.Bytes(), "\n")
	}
	return body
}

func redactJSON(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			switch val.(type) {
			case map[string]any, []any:
				t[k] = redactJSON(val)
			default:
				if sensitiveName(k) {
					t[k] = redacted
				}
			}
		}
	case []any:
		for i := range t {
			t[i] = redactJSON(t[i])
		}
	}
	return v
}

// recordedRequestHeaders are the request headers kept for review; a header
// that is sensitive by name is kept as REDACTED to show it was sent, and the
// rest are dropped.
var recordedRequestHeaders = map[string]bool{
	"Accept": true, "Accept-Language": true, "Content-Type": true, "Origin": true,
	"Referer": true, "X-Requested-With": true, "Range": true,
}

var droppedResponseHeaders = map[string]bool{
	"Date": true, "Content-Length": true, "Transfer-Encoding": true, "Connection": true, "Keep-Alive": true,
}

func scrubHeader(name, value string) string {
	switch name {
	case "Location", "Referer", "Origin", "Content-Location":
		return redactURLRef(value)
	}
	if sensitiveName(name) {
		return redacted
	}
	return value
}

func redactURLRef(v string) string {
	u, err := url.Parse(v)
	if err != nil {
		return v
	}
	u.User = nil
	u.RawQuery = redactPairs(u.RawQuery)
	return u.String()
}

func requestHeaders(h http.Header) http.Header {
	out := http.Header{}
	for k, vs := range h {
		ck := http.CanonicalHeaderKey(k)
		if !recordedRequestHeaders[ck] && !sensitiveName(ck) {
			continue
		}
		for _, v := range vs {
			out.Add(ck, scrubHeader(ck, v))
		}
	}
	return out
}

func responseHeaders(h http.Header) http.Header {
	out := http.Header{}
	for k, vs := range h {
		ck := http.CanonicalHeaderKey(k)
		if droppedResponseHeaders[ck] {
			continue
		}
		for _, v := range vs {
			out.Add(ck, scrubHeader(ck, v))
		}
	}
	return out
}

func writeHeaders(b *bytes.Buffer, label string, h http.Header) {
	keys := make([]string, 0, len(h))
	for k := range h {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	nl := strings.NewReplacer("\r", " ", "\n", " ")
	for _, k := range keys {
		for _, v := range h[k] {
			fmt.Fprintf(b, "%s: %s: %s\n", label, k, nl.Replace(v))
		}
	}
}

// Marshal renders the exchange in the on-disk format.
func (e *Exchange) Marshal() []byte {
	var b bytes.Buffer
	b.WriteString("# fss exchange v1\n")
	fmt.Fprintf(&b, "method: %s\nurl: %s\n", e.Method, e.URL)
	if e.Sequence > 1 {
		fmt.Fprintf(&b, "sequence: %d\n", e.Sequence)
	}
	writeHeaders(&b, "request-header", e.RequestHeader)
	if e.RequestSHA != "" {
		if e.RequestBody != nil {
			fmt.Fprintf(&b, "request-body: %s\n", strconv.Quote(string(e.RequestBody)))
		}
		fmt.Fprintf(&b, "request-body-sha256: %s\n", e.RequestSHA)
	}
	fmt.Fprintf(&b, "status: %d\n", e.Status)
	writeHeaders(&b, "response-header", e.Header)
	b.WriteByte('\n')
	b.Write(e.Body)
	return b.Bytes()
}

// ParseExchange reads the on-disk format. dir resolves a relative `body-file:`.
func ParseExchange(data []byte, dir string) (*Exchange, error) {
	e := &Exchange{RequestHeader: http.Header{}, Header: http.Header{}, Sequence: 1}
	head, body, _ := bytes.Cut(data, []byte("\n\n"))
	var bodyFile string
	for _, line := range strings.Split(string(head), "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, ": ")
		if !ok {
			return nil, fmt.Errorf("malformed line %q", line)
		}
		switch k {
		case "method":
			e.Method = v
		case "url":
			e.URL = v
		case "sequence":
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return nil, fmt.Errorf("bad sequence %q", v)
			}
			e.Sequence = n
		case "request-header", "response-header":
			name, val, _ := strings.Cut(v, ": ")
			if k == "response-header" {
				e.Header.Add(name, val)
			} else {
				e.RequestHeader.Add(name, val)
			}
		case "request-body":
			s, err := strconv.Unquote(v)
			if err != nil {
				return nil, fmt.Errorf("bad request-body: %w", err)
			}
			e.RequestBody = []byte(s)
		case "request-body-sha256":
			e.RequestSHA = v
		case "status":
			n, err := strconv.Atoi(v)
			if err != nil {
				return nil, fmt.Errorf("bad status %q", v)
			}
			e.Status = n
		case "body-file":
			bodyFile = v
		default:
			return nil, fmt.Errorf("unknown field %q", k)
		}
	}
	if e.Method == "" || e.URL == "" || e.Status == 0 {
		return nil, errors.New("method, url and status are required")
	}
	e.Body = body
	if bodyFile != "" {
		b, err := os.ReadFile(filepath.Join(dir, bodyFile))
		if err != nil {
			return nil, err
		}
		e.Body = b
	}
	// Normalise again so a hand-written fixture holding a live signed URL
	// still matches the scrubbed form that recording produces.
	u, rb, sha := NormalizeRequest(e.URL, e.RequestHeader.Get("Content-Type"), e.RequestBody)
	e.URL = u
	if sha != "" {
		e.RequestBody, e.RequestSHA = rb, sha
	}
	return e, nil
}
