package main

import (
	"context"
	"github.com/google/uuid"
	"net/http/httptest"
	"net/url"
	"strings"
	"tapit/internal/pairing"
	"tapit/internal/security"
	"tapit/internal/server"
	"tapit/internal/storage"
	"tapit/internal/transport/relay"
	"tapit/protocol"
	"testing"
	"time"
)

func local(t *testing.T) (string, storage.Store) {
	t.Helper()
	hub := server.New()
	srv := httptest.NewServer(hub.Handler())
	t.Cleanup(func() { hub.Close(); srv.Close() })
	cfg := storage.Config{Driver: "sqlite"}
	cfg.SQLite.Path = ":memory:"
	db, err := storage.Open(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return srv.Listener.Addr().String(), db
}

func TestPairAndReattach(t *testing.T) {
	addr, db := local(t)
	host, err := security.Identity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	offer, err := pairing.New(host, addr, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := offer.Run(ctx, host, db); done <- err }()
	bound, err := pair(offer.URI(), "Tapit test")
	if err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	saved, err := db.ActiveLinks(ctx)
	if err != nil || len(saved) != 1 || saved[0].DeviceID != bound.Device || saved[0].Channel != bound.Channel {
		t.Fatal("binding differs")
	}
	for range 2 {
		go func() {
			stream, err := relay.Stream(ctx, addr, saved[0].Channel, relay.Daemon)
			if err != nil {
				done <- err
				return
			}
			defer stream.Close()
			conn, err := security.AcceptControl(ctx, stream, host, saved[0].PeerPin)
			if err != nil {
				done <- err
				return
			}
			data, err := security.Read(conn)
			if err != nil {
				done <- err
				return
			}
			frame, err := protocol.Decode(data)
			if err != nil {
				done <- err
				return
			}
			if frame.Body.(*protocol.DeviceHello).DeviceID != saved[0].DeviceID {
				done <- errAuth
				return
			}
			data, err = (protocol.Frame{ID: uuid.NewString(), ReplyTo: frame.ID, Body: protocol.DeviceSnapshot{Agents: []protocol.Agent{}}}).Encode()
			if err == nil {
				err = security.Write(conn, data)
			}
			done <- err
		}()
		conn, snapshot, err := bound.connect()
		if err != nil || snapshot == nil {
			t.Fatal(err)
		}
		conn.close()
		if e := <-done; e != nil {
			t.Fatal(e)
		}
	}
}
func TestInvitationSyntax(t *testing.T) {
	cert, err := security.Identity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	offer, err := pairing.New(cert, "wss://relay.example.com", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	uri := offer.URI()
	if _, err := parseInvitation(uri); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"tapit://pair?code=123456", uri + "&v=1", uri + "#fragment", strings.Replace(uri, "pair?", "pair/path?", 1)} {
		if _, e := parseInvitation(v); e == nil {
			t.Fatal("accepted invalid invitation")
		}
	}
	for k, v := range map[string]string{"relay": "ws://example.org", "pin": "abc", "exp": "0", "token": "short", "route": "x", "extra": "value"} {
		u, _ := url.Parse(uri)
		q := u.Query()
		q.Set(k, v)
		u.RawQuery = q.Encode()
		if _, e := parseInvitation(u.String()); e == nil {
			t.Fatal(k)
		}
	}
}
