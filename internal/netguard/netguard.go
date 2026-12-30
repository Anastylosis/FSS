// Package netguard tells public addresses from others and keeps a dialer to the
// public ones.
package netguard

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"syscall"
)

// ErrBlocked marks a request refused by the SSRF policy. It is never retried.
var ErrBlocked = errors.New("blocked by SSRF policy")

// DialControl is a net.Dialer.Control that refuses each address blocked names.
// It sees the address that is about to be connected to, so a name that
// resolves differently after an earlier check cannot get past it.
func DialControl(blocked func(address string, ip net.IP) bool) func(network, address string, c syscall.RawConn) error {
	return func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip := net.ParseIP(host)
		if ip == nil {
			return fmt.Errorf("%w: dial address %q is not an IP", ErrBlocked, address)
		}
		if blocked(address, ip) {
			return fmt.Errorf("%w: refusing to connect to non-public address %s", ErrBlocked, ip)
		}
		return nil
	}
}

var blockedPrefixes = parsePrefixes(
	"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16",
	"172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24",
	"192.168.0.0/16", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24",
	"224.0.0.0/4", "240.0.0.0/4", "255.255.255.255/32",
	"::/96", "::ffff:0:0:0/96", "100::/64", "2001::/32", "2001:2::/48",
	"2001:10::/28", "2001:20::/28", "2001:db8::/32", "2002::/16", "3fff::/20",
	"5f00::/16", "fc00::/7", "fe80::/10", "fec0::/10", "ff00::/8",
)

// translationPrefixes embed an IPv4 address in their last 32 bits; DNS64
// networks use them, so the embedded address is judged instead.
var translationPrefixes = parsePrefixes("64:ff9b::/96", "64:ff9b:1::/48")

func parsePrefixes(ss ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(ss))
	for i, s := range ss {
		out[i] = netip.MustParsePrefix(s)
	}
	return out
}

// NonPublic reports whether ip is private, loopback, link-local, reserved or
// otherwise not an address of the public internet.
func NonPublic(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	return blockedAddr(addr.Unmap().WithZone(""))
}

func blockedAddr(addr netip.Addr) bool {
	for _, p := range translationPrefixes {
		if p.Contains(addr) {
			b := addr.As16()
			return blockedAddr(netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}))
		}
	}
	for _, p := range blockedPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}
