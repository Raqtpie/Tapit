package daemon

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"strconv"
	"testing"
	"time"

	"tapit/internal/security"
	"tapit/internal/storage"
	repo "tapit/internal/storage/repository"
	"tapit/internal/transport/relay"
	"tapit/protocol"
)

// Exercise the actual server handler with a local, reliable connection even
// after revocation. This isolates authorization from relay availability.
func TestPeerAuthorization(t *testing.T) {
	identity := func() tls.Certificate {
		c, err := security.Identity(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	host, phone, other := identity(), identity(), identity()
	cfg := storage.Config{Driver: "sqlite"}
	cfg.SQLite.Path = ":memory:"
	db, err := storage.Open(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	l := repo.Link{DeviceID: "paired", PeerPin: security.Pin(phone.Leaf), Channel: relay.NewChannel(), Relay: "127.0.0.1:7788"}
	if err = db.CreateDevice(t.Context(), repo.Device{ID: l.DeviceID, Name: "unit", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err = db.CreateLink(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	connect := func(t *testing.T, client, pinnedHost tls.Certificate, protocols []string) (*tls.Conn, <-chan error, error) {
		t.Helper()
		// A buffered loopback socket lets TLS rejection alerts finish even when
		// the other endpoint has already returned from its own handshake.
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		local, err := net.DialTimeout("tcp", ln.Addr().String(), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		remote, err := ln.Accept()
		if err != nil {
			local.Close()
			t.Fatal(err)
		}
		t.Cleanup(func() { local.Close(); remote.Close() })
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		t.Cleanup(cancel)
		done := make(chan error, 1)
		go func() {
			defer remote.Close()
			done <- servePeer(ctx, db, host, remote, l, nil)
		}()
		roots := x509.NewCertPool()
		roots.AddCert(pinnedHost.Leaf)
		tc := &tls.Config{ServerName: "tapit.local", RootCAs: roots, MinVersion: tls.VersionTLS13, NextProtos: protocols}
		if client.Leaf != nil {
			tc.Certificates = []tls.Certificate{client}
		}
		c := tls.Client(local, tc)
		local.SetDeadline(time.Now().Add(4 * time.Second))
		return c, done, c.HandshakeContext(ctx)
	}
	hello := func(c *tls.Conn, id string) error {
		resp, err := exchange(c, protocol.Frame{ID: "test-message", Body: protocol.DeviceHello{Offer: protocol.ClientOffer(), DeviceID: id}})
		if err != nil {
			return err
		}
		if _, ok := resp.(*protocol.DeviceSnapshot); !ok {
			return errors.New("bad acknowledgement")
		}
		return nil
	}
	t.Run("only the current control protocol", func(t *testing.T) {
		if security.ControlALPN != "tapit/"+strconv.Itoa(protocol.Version) {
			t.Fatal("ALPN and frame revision differ")
		}
		for _, advertised := range [][]string{nil, {"tapit/0"}, {"tapit/2"}} {
			_, done, _ := connect(t, phone, host, advertised)
			if err := <-done; err == nil {
				t.Fatalf("accepted unsupported protocol %v", advertised)
			}
		}
	})
	t.Run("different peer key", func(t *testing.T) {
		_, done, _ := connect(t, other, host, []string{security.ControlALPN})
		if err := <-done; !errors.Is(err, security.ErrIdentity) {
			t.Fatal("expected certificate mismatch", err)
		}
	})
	t.Run("different host certificate", func(t *testing.T) {
		_, _, err := connect(t, phone, other, []string{security.ControlALPN})
		if err == nil {
			t.Fatal("expected host verification failure")
		}
	})
	t.Run("missing certificate", func(t *testing.T) {
		_, done, _ := connect(t, tls.Certificate{}, host, []string{security.ControlALPN})
		if err := <-done; err == nil {
			t.Fatal("missing client identity accepted")
		}
	})
	t.Run("wrong claimed device", func(t *testing.T) {
		c, done, err := connect(t, phone, host, []string{security.ControlALPN})
		if err != nil {
			t.Fatal(err)
		}
		if hello(c, "someone-else") == nil || <-done == nil {
			t.Fatal("device binding missing")
		}
	})
	t.Run("active peer loses authorization", func(t *testing.T) {
		c, done, err := connect(t, phone, host, []string{security.ControlALPN})
		if err != nil {
			t.Fatal(err)
		}
		if err = hello(c, l.DeviceID); err != nil {
			t.Fatal(err)
		}
		if err = db.RevokeDevice(t.Context(), l.DeviceID, time.Now()); err != nil {
			t.Fatal(err)
		}
		if hello(c, l.DeviceID) == nil {
			t.Fatal("accepted request after revocation")
		}
		if !errors.Is(<-done, repo.ErrNotFound) {
			t.Fatal("expected revocation at authorization boundary")
		}
	})
	t.Run("previously known key after revocation", func(t *testing.T) {
		c, done, err := connect(t, phone, host, []string{security.ControlALPN})
		if err != nil {
			t.Fatal(err)
		}
		if !errors.Is(<-done, repo.ErrNotFound) {
			t.Fatal("expected revoked link refusal")
		}
		if hello(c, l.DeviceID) == nil {
			t.Fatal("revoked reconnect succeeded")
		}
		active, err := db.ActiveLinks(t.Context())
		if err != nil || len(active) != 0 {
			t.Fatal("revoked device still routed")
		}
	})
}
