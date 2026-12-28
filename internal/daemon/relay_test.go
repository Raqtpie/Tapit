package daemon

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http/httptest"
	"testing"
	"time"

	"tapit/internal/security"
	"tapit/internal/server"
	"tapit/internal/storage"
	repo "tapit/internal/storage/repository"
	"tapit/internal/transport/relay"
	"tapit/protocol"
)

// Every device is bound to its invitation target, including a loopback hub.
func TestDeviceRelaysRemainIndependent(t *testing.T) {
	newHub := func() string {
		h := server.New()
		srv := httptest.NewServer(h.Handler())
		t.Cleanup(func() { h.Close(); srv.Close() })
		return srv.Listener.Addr().String()
	}
	first, second := newHub(), newHub()
	identity := func() tls.Certificate {
		v, err := security.Identity(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	host := identity()
	cfg := storage.Config{Driver: "sqlite"}
	cfg.SQLite.Path = ":memory:"
	db, err := storage.Open(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	stopped := make(chan struct{})
	go func() { defer close(stopped); Manage(ctx, db, host, relay.Client{}, nil) }()
	defer func() { cancel(); <-stopped }()
	roots := x509.NewCertPool()
	roots.AddCert(host.Leaf)
	for _, p := range []struct{ name, target string }{{"first", first}, {"second", second}} {
		mobile := identity()
		l := repo.Link{DeviceID: p.name, Channel: relay.NewChannel(), PeerPin: security.Pin(mobile.Leaf), Relay: p.target}
		if err = db.CreateDevice(ctx, repo.Device{ID: p.name, Name: p.name, CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		if err = db.CreateLink(ctx, l); err != nil {
			t.Fatal(err)
		}
		stream, err := relay.Stream(ctx, p.target, l.Channel, relay.Mobile)
		if err != nil {
			t.Fatal(p.name, err)
		}
		defer stream.Close()
		c := tls.Client(stream, &tls.Config{RootCAs: roots, Certificates: []tls.Certificate{mobile}, ServerName: "tapit.local", MinVersion: tls.VersionTLS13, NextProtos: []string{security.ControlALPN}})
		if err = c.HandshakeContext(ctx); err != nil {
			t.Fatal(err)
		}
		request := protocol.Frame{ID: "id-" + p.name, Body: protocol.DeviceHello{Offer: protocol.ClientOffer(), DeviceID: l.DeviceID}}
		reply, err := exchange(c, request)
		if err != nil {
			t.Fatal(p.name, err)
		}
		if _, ok := reply.(*protocol.DeviceSnapshot); !ok {
			t.Fatal("missing device snapshot")
		}
	}
}
