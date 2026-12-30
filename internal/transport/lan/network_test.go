package lan

import (
	"net/netip"
	"testing"
)

func TestLocalRouteScope(t *testing.T) {
	for _, bad := range []string{"10.1.2.3/7", "127.0.0.1/8", "203.0.113.1/24", "192.168.2.5/32", "10.2.0.0/24", "172.31.3.255/24", "fe80::2/64", "172.17.1.7/8"} {
		if PrivatePrefix(netip.MustParsePrefix(bad)) {
			t.Errorf("accepted %s", bad)
		}
	}
	list := []netip.Prefix{netip.MustParsePrefix("192.168.3.12/24"), netip.MustParsePrefix("10.4.5.6/24")}
	for _, addr := range []string{"192.168.3.12", "192.168.3.0", "192.168.3.255", "192.168.4.20", "10.4.5.6", "8.8.8.8", "::1"} {
		if Source(list, netip.MustParseAddr(addr)).IsValid() {
			t.Errorf("routed %s", addr)
		}
	}
	if Source(list, netip.MustParseAddr("10.4.5.20")) != list[1].Addr() {
		t.Fatal("did not select the matching source")
	}
}
