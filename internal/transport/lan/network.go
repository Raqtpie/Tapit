package lan

import (
	"net"
	"net/netip"
	"slices"
	"strings"

	"tapit/protocol/device"
)

// Keep the interface address (rather than only its masked network) so
// both sides can bind the exact local source. Never bind all interfaces.
func PrivatePrefix(p netip.Prefix) bool {
	return p.IsValid() && p.Addr().Is4() && p.Addr().IsPrivate() && p.Bits() >= 8 && p.Bits() <= 30 &&
		p.Masked().Addr().IsPrivate() && usable(p, p.Addr())
}

func usable(p netip.Prefix, ip netip.Addr) bool {
	if !ip.Is4() || !ip.IsPrivate() || !p.Contains(ip) || p.Masked().Addr() == ip {
		return false
	}
	return p.Contains(ip.Next()) // exclude the subnet broadcast
}

func LocalNetworks() []netip.Prefix {
	var networks []netip.Prefix
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	for _, i := range interfaces {
		if i.Flags&net.FlagUp == 0 || i.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 || i.Flags&net.FlagBroadcast == 0 {
			continue
		}
		name := strings.ToLower(i.Name)
		if !strings.HasPrefix(name, "en") && !strings.HasPrefix(name, "eth") && !strings.HasPrefix(name, "wl") && !strings.HasPrefix(name, "wi-fi") {
			continue
		}
		addrs, err := i.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			p, err := netip.ParsePrefix(a.String())
			if err == nil && PrivatePrefix(p) && !slices.Contains(networks, p) {
				networks = append(networks, p)
				if len(networks) == device.MaxLAN {
					return networks
				}
			}
		}
	}
	return networks
}

// An authenticated hint is still only a hint. Select only peers on a
// directly attached subnet, and reject self, network and broadcast targets.
func Source(networks []netip.Prefix, target netip.Addr) netip.Addr {
	var source netip.Addr
	for _, p := range networks {
		if target == p.Addr() {
			return netip.Addr{}
		}
		if !source.IsValid() && PrivatePrefix(p) && usable(p, target) {
			source = p.Addr()
		}
	}
	return source
}
