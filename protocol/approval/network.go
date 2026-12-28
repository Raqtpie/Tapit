package approval

import (
	"net/netip"
	"strings"
)

func (d Details) networkValid() bool {
	if d.TargetKind != "host" || len(d.Target) > 253 || d.Changes != nil ||
		(d.Negative != "decline" && d.Negative != "cancel") || !visibleText(d.Content) {
		return false
	}
	switch d.NetworkProtocol {
	case "http", "https", "socks5Tcp", "socks5Udp":
	default:
		return false
	}
	if ip, err := netip.ParseAddr(d.Target); err == nil {
		return ip.Zone() == ""
	}
	for _, label := range strings.Split(d.Target, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}
