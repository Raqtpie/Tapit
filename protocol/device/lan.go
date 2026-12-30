package device

import "net/netip"

// LAN hints are only issued inside the paired control stream. They carry
// numeric, unicast RFC 1918 endpoints, never hostnames, URLs or credentials.
const MaxLAN = 4

func ValidLAN(endpoints []string) bool {
	if len(endpoints) > MaxLAN {
		return false
	}
	for i, s := range endpoints {
		ap, err := netip.ParseAddrPort(s)
		if err != nil || !ap.Addr().Is4() || !ap.Addr().IsPrivate() || ap.Port() < 1024 || ap.String() != s {
			return false
		}
		for _, prev := range endpoints[:i] {
			if s == prev {
				return false
			}
		}
	}
	return true
}
