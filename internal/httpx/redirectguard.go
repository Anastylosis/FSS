package httpx

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Anastylosis/FSS/internal/netguard"
)

// redirectGuard keeps a public site from sending fss to an address on the local
// network. A redirect that comes from a public address goes through a transport
// of its own, whose dialer connects only to public addresses. That pool is
// separate, so such a redirect cannot reuse a connection either that the
// operator's own request made to a private host.
//
// What the operator names is never refused: a first request goes anywhere, and
// a private host may redirect to another one.
type redirectGuard struct {
	open   http.RoundTripper
	public http.RoundTripper
	proxy  func(*http.Request) (*url.URL, error) // nil: never a proxy
	// nonPublic is netguard.NonPublic; tests make a loopback server public.
	nonPublic func(address string, ip net.IP) bool
}

func newRedirectGuard() *redirectGuard {
	return &redirectGuard{nonPublic: func(_ string, ip net.IP) bool { return netguard.NonPublic(ip) }}
}

// guardRedirects builds the two pools of a guard with one constructor.
func guardRedirects(build func() *http.Transport) *redirectGuard {
	g := newRedirectGuard()
	open, public := build(), build()
	g.open, g.public, g.proxy = open, public, open.Proxy
	// A proxy would resolve the name itself, out of the dialer's sight.
	public.Proxy = nil
	public.DialContext = g.publicDialer().DialContext
	return g
}

func (g *redirectGuard) publicDialer() *net.Dialer {
	return &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second,
		Control: netguard.DialControl(func(address string, ip net.IP) bool { return g.nonPublic(address, ip) })}
}

type privateRedirectsKey struct{}

// AllowPrivateRedirects lets the requests of ctx follow a redirect from a public
// site to a private address, for a caller whose operator asked for that.
func AllowPrivateRedirects(ctx context.Context) context.Context {
	return context.WithValue(ctx, privateRedirectsKey{}, true)
}

// hop remembers where a response came from. It travels on the context of the
// response's Request, where the request of the next hop finds it.
type hop struct {
	mu   sync.Mutex
	addr net.Addr
}

type hopKey struct{}

func (h *hop) gotConn(info httptrace.GotConnInfo) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.addr = info.Conn.RemoteAddr()
}

func (g *redirectGuard) RoundTrip(req *http.Request) (*http.Response, error) {
	proxied := false
	if g.proxy != nil {
		u, err := g.proxy(req)
		proxied = u != nil || err != nil
	}
	next, guarded := g.open, false
	if req.Response != nil && req.Context().Value(privateRedirectsKey{}) == nil && g.fromPublic(req.Response) {
		guarded = true
		if !proxied {
			next = g.public
		} else if internalName(req.URL.Hostname()) {
			// The dialer sees only the proxy, so the name is all there is to
			// judge. It is not resolved here: the proxy may exist to do that.
			if req.Body != nil {
				_ = req.Body.Close()
			}
			return nil, fmt.Errorf("redirect from a public site: %w: %s is a local address", netguard.ErrBlocked, req.URL.Hostname())
		}
	}
	h := &hop{}
	ctx := context.WithValue(req.Context(), hopKey{}, h)
	if !proxied {
		ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: h.gotConn})
	}
	resp, err := next.RoundTrip(req.WithContext(ctx))
	if guarded && errors.Is(err, netguard.ErrBlocked) {
		err = fmt.Errorf("redirect from a public site: %w", err)
	}
	return resp, err
}

// fromPublic reports whether prev was sent by a public site. When it came
// through a proxy, only the name in its URL can tell.
func (g *redirectGuard) fromPublic(prev *http.Response) bool {
	if prev.Request == nil {
		return true
	}
	if h, ok := prev.Request.Context().Value(hopKey{}).(*hop); ok {
		h.mu.Lock()
		addr := h.addr
		h.mu.Unlock()
		if addr != nil {
			if ap, err := netip.ParseAddrPort(addr.String()); err == nil {
				return !g.nonPublic(addr.String(), ap.Addr().AsSlice())
			}
		}
	}
	return prev.Request.URL == nil || !internalName(prev.Request.URL.Hostname())
}

// internalName reports whether a host is a non-public address or a name that
// exists only on a local network, without resolving it.
func internalName(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if addr, err := netip.ParseAddr(host); err == nil {
		return netguard.NonPublic(addr.AsSlice())
	}
	i := strings.LastIndexByte(host, '.')
	if i < 0 {
		return true
	}
	switch last := host[i+1:]; last {
	case "localhost", "local", "internal", "lan":
		return true
	default:
		// No domain ends in a number, but 127.1 and 0x7f.1 are addresses.
		return last == "" || last[0] >= '0' && last[0] <= '9' || strings.HasSuffix(host, ".home.arpa")
	}
}

// CloseIdleConnections lets http.Client.CloseIdleConnections reach both pools.
func (g *redirectGuard) CloseIdleConnections() {
	for _, rt := range []http.RoundTripper{g.open, g.public} {
		if c, ok := rt.(interface{ CloseIdleConnections() }); ok {
			c.CloseIdleConnections()
		}
	}
}
