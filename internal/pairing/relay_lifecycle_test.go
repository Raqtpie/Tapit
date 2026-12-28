package pairing_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"tapit/internal/daemon"
	"tapit/internal/pairing"
	"tapit/internal/security"
	"tapit/internal/server"
	"tapit/internal/storage"
	"tapit/internal/transport/relay"
	"tapit/protocol"
)

// Swap only the relay and discard all of its in-memory state while the
// registered computer, phone, and the original local device record survive.
func TestProtectedRelayLifecycle(t *testing.T) {
	var current atomic.Pointer[server.Hub]
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { current.Load().Handler().ServeHTTP(w, r) }))
	addr := srv.Listener.Addr().String()
	computer := relay.Client{Home: t.TempDir()}
	id, err := computer.RegisterKey(addr)
	if err != nil {
		t.Fatal(err)
	}
	restart := func() {
		next, err := server.NewRestricted([]string{id})
		if err != nil {
			t.Fatal(err)
		}
		if old := current.Swap(next); old != nil {
			old.Close()
		}
	}
	restart()
	srv.Start()
	defer srv.Close()
	defer func() { current.Load().Close() }()
	exerciseRelay(t, computer, addr, restart)
}

func exerciseRelay(t *testing.T, computer relay.Client, addr string, restart func()) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	identity := func() tls.Certificate {
		c, err := security.Identity(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	host, phone := identity(), identity()
	cfg := storage.Config{Driver: "sqlite"}
	cfg.SQLite.Path = ":memory:"
	db, err := storage.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	offer, err := pairing.New(host, addr, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	link, err := url.Parse(offer.URI())
	if err != nil {
		t.Fatal("invalid invitation")
	}
	fields := link.Query()
	if len(fields) != 6 || fields.Get("pin") != security.Pin(host.Leaf) || fields.Get("relay") != addr {
		t.Fatal("unexpected invitation contents")
	}
	visible := make(chan struct{})
	paired := make(chan error, 1)
	go func() {
		_, err := offer.RunWithRelay(ctx, host, db, computer, func() error { close(visible); return nil })
		paired <- err
	}()
	select {
	case <-visible:
	case err := <-paired:
		t.Fatal("registration ended early", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	roots := x509.NewCertPool()
	roots.AddCert(host.Leaf)
	// Enrollment has its own handshake. Only established device links
	// negotiate the control protocol.
	dial := func(channel string, protocols ...string) *tls.Conn {
		deadline := time.Now().Add(8 * time.Second)
		for {
			raw, err := relay.Stream(ctx, addr, channel, relay.Mobile)
			if err == nil {
				t.Cleanup(func() { raw.Close() })
				c := tls.Client(raw, &tls.Config{RootCAs: roots, ServerName: "tapit.local", Certificates: []tls.Certificate{phone}, MinVersion: tls.VersionTLS13, NextProtos: protocols})
				if err = c.HandshakeContext(ctx); err != nil {
					t.Fatal(err)
				}
				if err = c.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
					t.Fatal(err)
				}
				return c
			}
			if ctx.Err() != nil || time.Now().After(deadline) {
				t.Fatal("failed to attach phone", err)
			}
			// On reconnect the phone may arrive before the host owns a new room.
			time.Sleep(150 * time.Millisecond)
		}
	}
	c := dial(fields.Get("route"))
	if c.ConnectionState().NegotiatedProtocol != "" {
		t.Fatal("registration negotiated a control protocol")
	}
	body, err := json.Marshal(map[string]any{"v": 1, "type": "device.pair", "name": "synthetic phone", "token": fields.Get("token")})
	if err != nil {
		t.Fatal(err)
	}
	if err = security.Write(c, body); err != nil {
		t.Fatal(err)
	}
	reply, err := security.Read(c)
	if err != nil {
		t.Fatal(err)
	}
	var registration struct {
		Channel string `json:"channel"`
		ID      string `json:"device_id"`
	}
	if json.Unmarshal(reply, &registration) != nil || registration.ID == "" || !relay.ValidChannel(registration.Channel) {
		t.Fatal("bad enrollment reply")
	}
	if err = <-paired; err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
	t.Log("pairing over admitted channel succeeded")
	run, stop := context.WithCancel(ctx)
	ended := make(chan struct{})
	go func() { defer close(ended); daemon.Manage(run, db, host, computer, nil) }()
	defer func() { stop(); <-ended }()
	connect := func() *tls.Conn {
		c := dial(registration.Channel, security.ControlALPN)
		if c.ConnectionState().NegotiatedProtocol != security.ControlALPN {
			t.Fatal("control ALPN not negotiated")
		}
		request := protocol.Frame{ID: "online", Body: protocol.DeviceHello{Offer: protocol.ClientOffer(), DeviceID: registration.ID}}
		buf, err := request.Encode()
		if err != nil {
			t.Fatal(err)
		}
		if err = security.Write(c, buf); err != nil {
			t.Fatal(err)
		}
		buf, err = security.Read(c)
		if err != nil {
			t.Fatal(err)
		}
		f, err := protocol.Decode(buf)
		if err != nil || f.ReplyTo != request.ID || f.Agent != "" {
			t.Fatal("missing receipt", err)
		}
		if _, ok := f.Body.(*protocol.DeviceSnapshot); !ok {
			t.Fatal("wrong response")
		}
		return c
	}
	closed := func(c net.Conn) {
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		var buf [1]byte
		if _, err := c.Read(buf[:]); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatal("waiting for disconnection", err)
		}
		_ = c.Close()
	}
	c = connect()
	t.Log("authenticated phone received a device snapshot")
	restart()
	closed(c)
	c = connect()
	t.Log("same registration and channel reconnected after relay restart")
	if err = db.RevokeDevice(ctx, registration.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	closed(c)
	if ws, err := relay.Dial(ctx, addr, registration.Channel, relay.Mobile); err == nil {
		ws.CloseNow()
		t.Fatal("old channel remained open")
	}
	t.Log("revocation disconnected the phone and closed the room")
}
