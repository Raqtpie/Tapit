package main

import (
	"context"
	"net"
	"net/netip"
	"runtime"
	"slices"
	"time"

	"github.com/google/uuid"
	"tapit/internal/transport/lan"
	"tapit/internal/transport/relay"
	"tapit/protocol/device"
)

// Both mobile modules supply prefixes for the active Wi-Fi or Ethernet path.
// The JS bridge cannot supply routes. An empty set means relay only.
func localNetworks(native []string) []netip.Prefix {
	if runtime.GOOS != "android" && runtime.GOOS != "ios" {
		return lan.LocalNetworks()
	}
	var out []netip.Prefix
	for _, s := range native {
		if p, err := netip.ParsePrefix(s); err == nil && lan.PrivatePrefix(p) {
			out = append(out, p)
			if len(out) == device.MaxLAN {
				break
			}
		}
	}
	return out
}

type localDial func(context.Context, netip.Addr, netip.AddrPort) (net.Conn, error)

func dialLocal(ctx context.Context, src netip.Addr, dst netip.AddrPort) (net.Conn, error) {
	d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IP(src.AsSlice())}, Timeout: 450 * time.Millisecond}
	return d.DialContext(ctx, "tcp4", dst.String())
}

func (b binding) tryLAN(networks []netip.Prefix, addresses []string, tried map[string]bool, dial localDial) (*link, *device.Snapshot) {
	if len(networks) == 0 || !device.ValidLAN(addresses) {
		return nil, nil
	}
	end := time.Now().Add(1500 * time.Millisecond)
	for _, addr := range addresses {
		if tried[addr] || time.Until(end) <= 0 {
			continue
		}
		dst, _ := netip.ParseAddrPort(addr)
		src := lan.Source(networks, dst.Addr())
		if !src.IsValid() {
			continue
		}
		tried[addr] = true
		l, err := b.openTransport(end, func(ctx context.Context) (net.Conn, error) { return dial(ctx, src, dst) })
		if err != nil {
			continue
		}
		// TLS 1.3 can report success to the client before the server has
		// accepted its certificate. Require a real hello on this same stream.
		l.preferLAN, l.direct = true, true
		timer := time.AfterFunc(time.Until(end), l.close)
		snap, err := l.hello(b.Device)
		if !timer.Stop() || err != nil {
			l.close()
			continue
		}
		return l, snap
	}
	return nil, nil
}

func (b *binding) connectWith(prefer bool, networks []netip.Prefix) (*link, *device.Snapshot, error) {
	return b.connectUsing(prefer, networks, dialLocal)
}

// Choose a transport before publishing a handle. Never replay a command,
// approval or upload on another connection.
func (b *binding) connectUsing(prefer bool, networks []netip.Prefix, dial localDial) (*link, *device.Snapshot, error) {
	if uuid.Validate(b.Device) != nil || !relay.ValidChannel(b.Channel) || !relay.ValidChannel(b.Pin) {
		return nil, nil, errAuth
	}
	ready := func(l *link, s *device.Snapshot) (*link, *device.Snapshot, error) {
		go l.keepalive(time.Duration(keepaliveInterval.Load()))
		return l, s, nil
	}
	tried := map[string]bool{}
	if prefer {
		if direct, s := b.tryLAN(networks, b.LAN, tried, dial); direct != nil {
			return ready(direct, s)
		}
	}
	l, err := b.dial(time.Now().Add(12 * time.Second))
	if err != nil {
		return nil, nil, err
	}
	l.preferLAN = prefer
	s, err := l.hello(b.Device)
	if err != nil {
		return nil, nil, err
	}
	b.LAN = nil
	if prefer {
		b.LAN = slices.Clone(s.LAN)
		if direct, snap := b.tryLAN(networks, b.LAN, tried, dial); direct != nil {
			l.close()
			return ready(direct, snap)
		}
	}
	return ready(l, s)
}
