package netguard

import (
	"net"
	"testing"
)

func TestPublicAddressesNotBlocked(t *testing.T) {
	for _, a := range []string{"8.8.8.8", "93.184.216.34", "1.1.1.1", "100.63.255.255", "100.128.0.1", "172.15.0.1", "172.32.0.1", "198.17.0.1", "198.20.0.1", "2606:4700:4700::1111", "2001:4860:4860::8888", "64:ff9b::808:808"} {
		if NonPublic(net.ParseIP(a)) {
			t.Errorf("%s must not be blocked", a)
		}
	}
	for _, a := range []string{"64:ff9b::7f00:1", "64:ff9b::a00:1", "64:ff9b:1::c0a8:1"} {
		if !NonPublic(net.ParseIP(a)) {
			t.Errorf("%s must be blocked", a)
		}
	}
}
