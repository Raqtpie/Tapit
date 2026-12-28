package relay

import (
	"errors"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"tapit/internal/transport"
)

var (
	errAddress = errors.New("relay must be a numeric loopback host:port or wss://host[:port][/prefix/v1/relay], without credentials, query or fragment")
	segment    = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	label      = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
)

// Endpoint is shared by config, invitations, doctor and the actual dialer.
// Only the local transport accepts cleartext; the daemon's health bind stays
// loopback-only even when its outbound relay is on another network.
func Endpoint(addr string) (string, error) {
	if transport.CheckLoopback(addr) == nil {
		ap, _ := netip.ParseAddrPort(addr)
		if ap.Port() == 0 || ap.Addr().Zone() != "" {
			return "", errAddress
		}
		return "ws://" + addr + Path, nil
	}
	if len(addr) > 512 || !strings.HasPrefix(addr, "wss://") || strings.ContainsAny(addr, "?#%@\\") {
		return "", errAddress
	}
	u, err := url.Parse(addr)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawPath != "" || u.Opaque != "" || strings.HasSuffix(u.Host, ":") {
		return "", errAddress
	}
	host := u.Hostname()
	if ip, e := netip.ParseAddr(host); e == nil {
		if ip.Is6() != strings.HasPrefix(u.Host, "[") {
			return "", errAddress
		}
	} else {
		if len(host) > 253 || strings.ContainsAny(u.Host, "[]") {
			return "", errAddress
		}
		for part := range strings.SplitSeq(host, ".") {
			if !label.MatchString(part) {
				return "", errAddress
			}
		}
	}
	if port := u.Port(); port != "" {
		n, e := strconv.ParseUint(port, 10, 16)
		if e != nil || n == 0 || net.JoinHostPort(host, port) != u.Host {
			return "", errAddress
		}
	}
	switch u.Path {
	case "", "/":
		u.Path = Path
	default:
		if !strings.HasSuffix(u.Path, Path) {
			return "", errAddress
		}
		for part := range strings.SplitSeq(strings.TrimPrefix(u.Path, "/"), "/") {
			if !segment.MatchString(part) {
				return "", errAddress
			}
		}
	}
	return u.String(), nil
}
