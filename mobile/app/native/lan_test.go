package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"errors"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"tapit/internal/daemon"
	"tapit/internal/pairing"
	"tapit/internal/security"
	"tapit/internal/transport/lan"
	"tapit/internal/transport/relay"
	"tapit/protocol"
)

func TestLANRejectsUnrelatedNetworks(t *testing.T) {
	nets := []netip.Prefix{netip.MustParsePrefix("192.168.0.55/24")}
	var b binding
	tried := map[string]bool{}
	n := 0
	dial := func(_ context.Context, src netip.Addr, dst netip.AddrPort) (net.Conn, error) {
		n++
		return nil, errors.New("unreachable")
	}
	for _, hint := range []string{"192.168.0.55:3389", "192.168.4.2:5000", "192.168.0.255:5000", "not-a-host", "127.0.0.1:2049"} {
		b.tryLAN(nets, []string{hint}, tried, dial)
	}
	if n != 0 || len(tried) != 0 {
		t.Fatal("invalid destinations dialed")
	}
}

// Opt-in to real interface listening. The desktop and phone both run on
// the test machine. Only the phone's source address selection is simulated.
func TestLANPairedRoundTrip(t *testing.T) {
	if os.Getenv("TAPIT_TEST_LAN") != "1" {
		t.Skip("set TAPIT_TEST_LAN=1 for private-interface integration")
	}
	networks := lan.LocalNetworks()
	if len(networks) == 0 {
		t.Fatal("no private LAN interface")
	}
	addr, db := local(t)
	host, err := security.Identity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	invite, err := pairing.New(host, addr, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, e := invite.Run(ctx, host, db); done <- e }()
	b, err := pair(invite.URI(), "LAN test")
	if err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	go func() { daemon.Manage(ctx, db, host, relay.Client{}, labAgents()); done <- nil }()
	defer func() { cancel(); <-done }()
	var phone []netip.Prefix
	for _, p := range networks {
		ip := p.Masked().Addr().Next()
		if ip == p.Addr() {
			ip = ip.Next()
		}
		phone = append(phone, netip.PrefixFrom(ip, p.Bits()))
	}
	dial := func(ctx context.Context, src netip.Addr, dst netip.AddrPort) (net.Conn, error) {
		for _, p := range networks {
			if dst.Addr() == p.Addr() {
				return dialLocal(ctx, p.Addr(), dst)
			}
		}
		t.Fatal("non-local target")
		return nil, errLink
	}
	l, s, err := b.connectUsing(true, phone, dial)
	if err != nil || !l.direct || len(s.Agents) != 3 || len(b.LAN) == 0 {
		t.Fatalf("no direct session: %v", err)
	}
	defer l.close()
	t.Log("authenticated relay hello upgraded to a pinned direct connection")
	q := protocol.Frame{ID: uuid.NewString(), Body: &protocol.DeviceHello{DeviceID: b.Device}}
	if _, e := l.exchange(q); e != nil {
		t.Fatal(e)
	}
	l.close()
	offline := b
	offline.Relay = "127.0.0.1:1"
	dl, _, err := offline.connectUsing(true, phone, dial)
	if err != nil || !dl.direct {
		t.Fatal("cached direct path required relay", err)
	}
	dl.close()
	for _, wrong := range []string{"host", "phone"} {
		bad := b
		if wrong == "host" {
			bad.Pin = relay.NewChannel()
		} else {
			k, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			if e != nil {
				t.Fatal(e)
			}
			bad.Key, e = x509.MarshalECPrivateKey(k)
			if e != nil {
				t.Fatal(e)
			}
		}
		if leak, _ := bad.tryLAN(phone, b.LAN, map[string]bool{}, dial); leak != nil {
			leak.close()
			t.Fatal("trusted wrong identity", wrong)
		}
	}
	t.Log("cached direct reconnect works without relay, wrong host and phone rejected")
	failCount := 0
	fallback, _, err := b.connectUsing(true, phone, func(context.Context, netip.Addr, netip.AddrPort) (net.Conn, error) { failCount++; return nil, errLink })
	if err != nil || fallback.direct || failCount != len(b.LAN) {
		t.Fatal("failed to fall back once", err, failCount)
	}
	defer fallback.close()
	if _, e := fallback.exchange(q); e != nil {
		t.Fatal(e)
	}
	fallback.close()
	t.Log("blocked direct connection fell back to relay")
	live, _, err := b.connectUsing(true, phone, dial)
	if err != nil || !live.direct {
		t.Fatal("unable to restore direct connection", err)
	}
	defer live.close()
	if err = db.RevokeDevice(ctx, b.Device, time.Now()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-time.After(550 * time.Millisecond):
	case <-ctx.Done():
		t.Fatal("timed out")
	}
	if _, err = live.exchange(q); err == nil {
		t.Fatal("revoked direct connection survived")
	}
	if untrusted, _ := b.tryLAN(phone, b.LAN, map[string]bool{}, dial); untrusted != nil {
		untrusted.close()
		t.Fatal("stale invitation after revocation")
	}
	t.Log("revocation closed both direct transport and listener")
}
