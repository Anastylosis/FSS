package httpx

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// maxRecordBytes bounds what is buffered per exchange; a larger body is not
// recorded rather than truncated, since a truncated fixture would mislead.
const maxRecordBytes = 32 << 20

type recorder struct {
	dir  string
	mu   sync.Mutex
	seen map[string]int
}

func newRecorder(dir string) *recorder {
	return &recorder{dir: dir, seen: map[string]int{}}
}

func (r *recorder) roundTrip(next http.RoundTripper, req *http.Request) (*http.Response, error) {
	reqBody, req, err := captureRequestBody(req)
	if err != nil {
		return nil, err
	}
	resp, err := next.RoundTrip(req)
	if err != nil {
		return resp, err
	}
	u, rb, sha := NormalizeRequest(req.URL.String(), req.Header.Get("Content-Type"), reqBody)
	ex := &Exchange{
		Method:        req.Method,
		URL:           u,
		RequestHeader: requestHeaders(req.Header),
		RequestSHA:    sha,
		Status:        resp.StatusCode,
		Header:        responseHeaders(resp.Header),
	}
	if len(rb) <= maxInlineBody {
		ex.RequestBody = rb
	}
	if resp.Body == nil || resp.Body == http.NoBody {
		r.write(ex)
		return resp, nil
	}
	resp.Body = &recBody{rc: resp.Body, finish: func(body []byte) {
		ex.Body = body
		r.write(ex)
	}}
	return resp, nil
}

// captureRequestBody reads the body without consuming it. RoundTrippers must
// not modify the request, so a body with no GetBody is swapped on a clone.
func captureRequestBody(req *http.Request) ([]byte, *http.Request, error) {
	if req.Body == nil || req.Body == http.NoBody {
		return nil, req, nil
	}
	if req.GetBody != nil {
		rc, err := req.GetBody()
		if err != nil {
			return nil, req, err
		}
		defer func() { _ = rc.Close() }()
		b, err := io.ReadAll(io.LimitReader(rc, maxRecordBytes))
		return b, req, err
	}
	b, err := io.ReadAll(req.Body)
	_ = req.Body.Close()
	if err != nil {
		return nil, req, err
	}
	out := req.Clone(req.Context())
	out.Body = io.NopCloser(bytes.NewReader(b))
	out.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(b)), nil }
	return b, out, nil
}

// recBody copies the body to a buffer as the caller reads it, and writes the
// exchange once the whole body has been seen. A caller that closes early (a
// JSON decoder leaving a trailing newline) gets the rest drained here, so the
// fixture is complete; only recording runs pay for that.
type recBody struct {
	rc     io.ReadCloser
	buf    bytes.Buffer
	over   bool
	failed bool
	done   bool
	once   sync.Once
	finish func([]byte)
}

func (b *recBody) Read(p []byte) (int, error) {
	n, err := b.rc.Read(p)
	if n > 0 && !b.over {
		b.buf.Write(p[:n])
		if b.buf.Len() > maxRecordBytes {
			b.over = true
			b.buf = bytes.Buffer{}
		}
	}
	switch err {
	case nil:
	case io.EOF:
		b.done = true
		b.flush()
	default:
		b.failed = true
	}
	return n, err
}

func (b *recBody) Close() error {
	if !b.done && !b.failed {
		_, _ = io.Copy(io.Discard, b)
	}
	err := b.rc.Close()
	b.flush()
	return err
}

func (b *recBody) flush() {
	b.once.Do(func() {
		if b.done && !b.over {
			b.finish(b.buf.Bytes())
		}
	})
}

var slugRE = regexp.MustCompile(`[^A-Za-z0-9.]+`)

func slug(s string, limit int) string {
	s = strings.Trim(slugRE.ReplaceAllString(s, "-"), "-")
	if s == "" {
		return "root"
	}
	if len(s) > limit {
		s = strings.TrimRight(s[:limit], "-")
	}
	return s
}

// fileName is `host_METHOD_path-slug_hash8[_N].exchange`: the host and path
// make a directory listing readable, the hash keeps queries and bodies apart.
func fileName(ex *Exchange) string {
	host, path := "", ""
	if u, err := url.Parse(ex.URL); err == nil {
		host, path = u.Host, u.Path
	}
	sum := sha256.Sum256([]byte(ex.Key()))
	name := fmt.Sprintf("%s_%s_%s_%s", slug(host, 40), slug(ex.Method, 16), slug(path, 48), hex.EncodeToString(sum[:4]))
	if ex.Sequence > 1 {
		name += fmt.Sprintf("_%d", ex.Sequence)
	}
	return name + exchangeSuffix
}

func (r *recorder) write(ex *Exchange) {
	r.mu.Lock()
	r.seen[ex.Key()]++
	ex.Sequence = r.seen[ex.Key()]
	r.mu.Unlock()

	if err := os.MkdirAll(r.dir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "fss: recording %s: %v\n", ex.URL, err)
		return
	}
	name := fileName(ex)
	if !filepath.IsLocal(name) {
		fmt.Fprintf(os.Stderr, "fss: recording %s: unsafe file name %q\n", ex.URL, name)
		return
	}
	path := filepath.Join(r.dir, name)
	tmp, err := os.CreateTemp(r.dir, ".tmp-*")
	if err == nil {
		_, err = tmp.Write(ex.Marshal())
		if cerr := tmp.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			err = os.Rename(tmp.Name(), path)
		}
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "fss: recording %s: %v\n", ex.URL, err)
	}
}
