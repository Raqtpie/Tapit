package pairing

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tapit/internal/security"
	"tapit/internal/server"
	"tapit/internal/storage"
	repo "tapit/internal/storage/repository"
	"tapit/internal/transport/relay"
)

// Recorder sees exactly the outbound octets delivered to the WebSocket layer.
// All test values and keys are generated for this process.
type recorder struct {
	net.Conn
	sent bytes.Buffer
}

func (c *recorder) Write(p []byte) (int, error) { c.sent.Write(p); return c.Conn.Write(p) }

func TestInvitation(t *testing.T) {
	host, err := security.Identity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	phone, err := security.Identity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dbConfig := storage.Config{Driver: "sqlite"}
	dbConfig.SQLite.Path = ":memory:"
	db, err := storage.Open(t.Context(), dbConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	hub := server.New()
	srv := httptest.NewServer(hub.Handler())
	defer srv.Close()
	defer hub.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	if _, err := New(host, addr, 20*time.Minute); err == nil {
		t.Fatal("long invitation")
	}
	for _, variant := range []string{"incorrect", "expired", "success", "duplicate"} {
		t.Run(variant, func(t *testing.T) {
			offer, err := New(host, addr, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			done := make(chan error, 1)
			if variant == "expired" {
				offer.expiry = time.Now().Add(-time.Second)
				if _, err := offer.Run(ctx, host, db); err == nil {
					t.Fatal("expired invitation accepted")
				}
				return
			}
			go func() { _, err := offer.Run(ctx, host, db); done <- err }()
			raw, err := relay.Stream(ctx, addr, offer.route, relay.Mobile)
			if err != nil {
				t.Fatal(err)
			}
			defer raw.Close()
			wire := &recorder{Conn: raw}
			roots := x509.NewCertPool()
			roots.AddCert(host.Leaf)
			c := tls.Client(wire, &tls.Config{RootCAs: roots, ServerName: "tapit.local", MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{phone}})
			if err := c.HandshakeContext(ctx); err != nil {
				t.Fatal(err)
			}
			if c.ConnectionState().Version != tls.VersionTLS13 {
				t.Fatal("wrong TLS version")
			}
			token := offer.token
			if variant == "incorrect" {
				token = "not-the-code"
			}
			data, _ := json.Marshal(request{1, "device.pair", token, "sentinel-mobile-name"})
			if err := security.Write(c, data); err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(wire.sent.Bytes(), []byte(token)) || bytes.Contains(wire.sent.Bytes(), []byte("sentinel-mobile-name")) || bytes.Contains(wire.sent.Bytes(), []byte("device.pair")) {
				t.Fatal("enrollment data visible to transport")
			}
			msg, readErr := security.Read(c)
			err = <-done
			switch variant {
			case "success":
				if err != nil || readErr != nil {
					t.Fatal(err, readErr)
				}
				var res result
				if json.Unmarshal(msg, &res) != nil || res.Type != "device.paired" || res.Channel == offer.route || !relay.ValidChannel(res.Channel) {
					t.Fatal("invalid enrollment result")
				}
				link := repo.Link{DeviceID: res.DeviceID, PeerPin: security.Pin(phone.Leaf), Channel: res.Channel, Relay: addr}
				if err := db.CheckLink(ctx, link); err != nil {
					t.Fatal(err)
				}
				if _, err = offer.Run(ctx, host, db); !errors.Is(err, ErrInvite) {
					t.Fatal("consumed invitation reopened")
				}
			case "incorrect":
				if !errors.Is(err, ErrInvite) || readErr == nil {
					t.Fatal("invalid code accepted")
				}
			case "duplicate":
				if !errors.Is(err, repo.ErrConflict) || readErr == nil {
					t.Fatal("duplicate key accepted")
				}
			}
		})
	}
	ds, err := db.ListDevices(t.Context())
	if err != nil || len(ds) != 1 {
		t.Fatal("unexpected registrations", err)
	}
}
