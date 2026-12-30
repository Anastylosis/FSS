package httpx

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/netguard"
)

// guardNet is two loopback servers, one of which the guard takes for a public
// address. The public one redirects to wherever target says.
type guardNet struct {
	public, private *httptest.Server
	target          atomic.Value // string
	hits            atomic.Int32 // requests that reached the private server
}

func newGuardNet(t *testing.T, start func(*httptest.Server)) *guardNet {
	t.Helper()
	n := &guardNet{}
	n.public = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/plain" {
			_, _ = io.WriteString(w, "public")
			return
		}
		http.Redirect(w, r, n.target.Load().(string), http.StatusFound)
	}))
	n.private = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.hits.Add(1)
		if to := r.URL.Query().Get("to"); to != "" {
			http.Redirect(w, r, to, http.StatusFound)
			return
		}
		_, _ = io.WriteString(w, "private "+r.Proto)
	}))
	for _, s := range []*httptest.Server{n.public, n.private} {
		start(s)
		t.Cleanup(s.Close)
	}
	n.target.Store(n.private.URL)
	return n
}

func (n *guardNet) nonPublic(address string, ip net.IP) bool {
	return address != n.public.Listener.Addr().String() && netguard.NonPublic(ip)
}

func (n *guardNet) client(t *testing.T, build func() *http.Transport) *http.Client {
	t.Helper()
	g := guardRedirects(build)
	g.nonPublic = n.nonPublic
	t.Cleanup(g.CloseIdleConnections)
	return &http.Client{Transport: g, Timeout: 30 * time.Second}
}

func fetch(ctx context.Context, c *http.Client, u string) (string, error) {
	resp, err := Do(ctx, c, Request{URL: u, BackoffSleep: func(context.Context, time.Duration) error {
		return errors.New("retried")
	}})
	if err != nil {
		return "", err
	}
	b, err := ReadBody(resp.Body)
	_ = resp.Body.Close()
	return string(b), err
}

func refused(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, netguard.ErrBlocked) || !strings.Contains(err.Error(), "redirect from a public site") {
		t.Errorf("error = %v, want a refused redirect", err)
	} else if strings.Contains(err.Error(), "retried") {
		t.Errorf("a refused redirect was retried: %v", err)
	}
}

func TestRedirectFromPublicToPrivateIsRefused(t *testing.T) {
	plain := func() *http.Transport { return &http.Transport{ForceAttemptHTTP2: true} }
	pool := x509.NewCertPool()
	for _, c := range []struct {
		name  string
		start func(*httptest.Server)
		build func() *http.Transport
		proto string
	}{
		{"http", (*httptest.Server).Start, plain, "HTTP/1.1"},
		{"http2", func(s *httptest.Server) {
			s.EnableHTTP2 = true
			s.StartTLS()
			pool.AddCert(s.Certificate())
		}, func() *http.Transport {
			tr := plain()
			tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
			return tr
		}, "HTTP/2.0"},
	} {
		t.Run(c.name, func(t *testing.T) {
			n := newGuardNet(t, c.start)
			cl := n.client(t, c.build)
			ctx := context.Background()

			_, err := fetch(ctx, cl, n.public.URL)
			refused(t, err)
			if n.hits.Load() != 0 {
				t.Fatal("the request reached the private server")
			}

			// What the operator names works, and a kept connection to it does not
			// open the way for the public site.
			if b, err := fetch(ctx, cl, n.private.URL); err != nil || b != "private "+c.proto {
				t.Fatalf("a named private host: %q, %v", b, err)
			}
			hits := n.hits.Load()
			_, err = fetch(ctx, cl, n.public.URL)
			refused(t, err)
			if n.hits.Load() != hits {
				t.Error("the redirect reused the connection to the private server")
			}

			// Private to private, as on a loopback test server.
			if b, err := fetch(ctx, cl, n.private.URL+"/?to="+url.QueryEscape(n.private.URL)); err != nil || b != "private "+c.proto {
				t.Errorf("private to private: %q, %v", b, err)
			}
			// Private to public to private is the public site's doing again.
			hits = n.hits.Load()
			_, err = fetch(ctx, cl, n.private.URL+"/?to="+url.QueryEscape(n.public.URL))
			refused(t, err)
			if n.hits.Load() != hits+1 {
				t.Error("the last hop reached the private server")
			}

			n.target.Store(n.public.URL + "/plain")
			if b, err := fetch(ctx, cl, n.public.URL); err != nil || b != "public" {
				t.Errorf("public to public: %q, %v", b, err)
			}
			n.target.Store(n.private.URL)
			if b, err := fetch(AllowPrivateRedirects(ctx), cl, n.public.URL); err != nil || b != "private "+c.proto {
				t.Errorf("allowed: %q, %v", b, err)
			}
		})
	}
}

// The name is public at every check a caller could make; only the dialer sees
// where the connection goes.
func TestRedirectIsJudgedByTheAddressDialled(t *testing.T) {
	n := newGuardNet(t, (*httptest.Server).Start)
	g := guardRedirects(func() *http.Transport { return &http.Transport{} })
	g.nonPublic = n.nonPublic
	dial := g.publicDialer()
	var asked atomic.Value
	g.public.(*http.Transport).DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		asked.Store(addr)
		return dial.DialContext(ctx, network, n.private.Listener.Addr().String())
	}
	n.target.Store("http://rebound.example/")
	_, err := fetch(context.Background(), &http.Client{Transport: g}, n.public.URL)
	refused(t, err)
	if asked.Load() != "rebound.example:80" || n.hits.Load() != 0 {
		t.Errorf("dialled %v, %d requests arrived", asked.Load(), n.hits.Load())
	}
}

// A caller that follows redirects itself passes the response on.
func TestRedirectedFromIsGuarded(t *testing.T) {
	n := newGuardNet(t, (*httptest.Server).Start)
	cl := n.client(t, func() *http.Transport { return &http.Transport{} })
	cl.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := Do(context.Background(), cl, Request{URL: n.public.URL})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	_, err = Do(context.Background(), cl, Request{URL: resp.Header.Get("Location"), RedirectedFrom: resp}) //nolint:bodyclose // an error is wanted
	refused(t, err)
	if n.hits.Load() != 0 {
		t.Error("the request reached the private server")
	}
}

// Behind a proxy every connection goes to the proxy, which may well be private.
func TestRedirectGuardBehindAProxy(t *testing.T) {
	var asked []string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.String())
		if to := r.URL.Query().Get("to"); to != "" {
			http.Redirect(w, r, to, http.StatusFound)
			return
		}
		_, _ = io.WriteString(w, "ok")
	}))
	defer proxy.Close()
	pu, _ := url.Parse(proxy.URL)
	g := guardRedirects(func() *http.Transport { return &http.Transport{Proxy: http.ProxyURL(pu)} })
	defer g.CloseIdleConnections()
	cl := &http.Client{Transport: g}
	for to, ok := range map[string]bool{
		"http://cdn.example/x": true, "http://1.1.1.1/x": true,
		"http://192.168.1.1/x": false, "http://[::1]/x": false, "http://localhost/x": false, "http://nas/x": false,
		"http://127.1/x": false, "http://2130706433/x": false, "http://0x7f.1/x": false, "http://printer.local./x": false,
	} {
		asked = nil
		_, err := fetch(context.Background(), cl, "http://site.example/?to="+url.QueryEscape(to))
		if ok {
			if err != nil || len(asked) != 2 {
				t.Errorf("%s: %v, asked %v", to, err, asked)
			}
			continue
		}
		refused(t, err)
		if len(asked) != 1 {
			t.Errorf("%s: the proxy was asked for %v", to, asked)
		}
	}
	if _, err := fetch(context.Background(), cl, "http://192.168.1.1/?to="+url.QueryEscape("http://192.168.1.2/")); err != nil {
		t.Errorf("a named private host behind a proxy: %v", err)
	}
}

func TestEveryTransportGuardsRedirects(t *testing.T) {
	for name, c := range map[string]*http.Client{
		"shared": NewClient(0), "legacy": NewLegacyTLSClient(0), "browser": NewBrowserTLSClient(0),
	} {
		g, ok := c.Transport.(*funnel).next.(*redirectGuard)
		if !ok || g.open == g.public {
			t.Errorf("%s: no redirect guard", name)
			continue
		}
		if tr, ok := g.public.(*http.Transport); ok && tr.Proxy != nil {
			t.Errorf("%s: a proxy would hide the address from the guarded dialer", name)
		}
	}
}

func TestBrowserTLSRefusesARedirectToAPrivateAddress(t *testing.T) {
	n := newGuardNet(t, func(s *httptest.Server) {
		s.EnableHTTP2 = true
		s.StartTLS()
	})
	trustServer(t, n.public) // httptest servers share one certificate
	base := browserTransport().(*funnel).next.(*redirectGuard)
	g := &redirectGuard{open: base.open, public: base.public, nonPublic: n.nonPublic}
	defer g.CloseIdleConnections()
	_, err := fetch(context.Background(), &http.Client{Transport: g}, n.public.URL)
	refused(t, err)
	if n.hits.Load() != 0 {
		t.Error("the request reached the private server")
	}
	if b, err := fetch(context.Background(), &http.Client{Transport: g}, n.private.URL); err != nil || b != "private HTTP/2.0" {
		t.Errorf("a named private host: %q, %v", b, err)
	}
}
