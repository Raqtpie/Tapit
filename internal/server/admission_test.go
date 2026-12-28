package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"

	"tapit/internal/transport/relay"
)

func protected(t *testing.T) (*Hub, string, relay.Client, relay.Client) {
	t.Helper()
	unstarted := httptest.NewUnstartedServer(nil)
	addr := unstarted.Listener.Addr().String()
	a, b := relay.Client{Home: t.TempDir()}, relay.Client{Home: t.TempDir()}
	var ids []string
	for _, client := range []relay.Client{a, b} {
		key, err := client.RegisterKey(addr)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, key)
	}
	h, err := NewRestricted(ids)
	if err != nil {
		t.Fatal(err)
	}
	unstarted.Config.Handler = h.Handler()
	unstarted.Start()
	t.Cleanup(func() { h.Close(); unstarted.Close() })
	return h, addr, a, b
}

func TestRestrictedAdmission(t *testing.T) {
	h, addr, client, other := protected(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := NewRestricted(nil); err == nil {
		t.Fatal("empty allowlist")
	}
	if _, err := NewRestricted([]string{"malformed"}); err == nil {
		t.Fatal("bad public key")
	}
	unlisted := relay.Client{Home: t.TempDir()}
	if _, err := unlisted.RegisterKey(addr); err != nil {
		t.Fatal(err)
	}
	for _, u := range []relay.Client{{}, unlisted} {
		if err := u.Probe(ctx, addr); !errors.Is(err, relay.ErrAdmission) {
			t.Fatal("expected admission failure", err)
		}
	}
	if _, err := relay.Dial(ctx, addr, relay.NewChannel(), relay.Mobile); err == nil {
		t.Fatal("unmatched phone reserved a room")
	}
	h.mu.Lock()
	n := len(h.rooms)
	h.mu.Unlock()
	if n != 0 {
		t.Fatal("unexpected rooms", n)
	}
	for _, valid := range []relay.Client{client, other, client} {
		if err := valid.Probe(ctx, addr); err != nil {
			t.Fatal(err)
		}
	}
}

func TestProofRequiredBeforeReservation(t *testing.T) {
	h, addr, client, _ := protected(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	id, err := client.RegisterKey(addr)
	if err != nil {
		t.Fatal(err)
	}
	channel := relay.NewChannel()
	headers := http.Header{}
	headers.Set(relay.ChannelHeader, channel)
	headers.Set(relay.RoleHeader, relay.Daemon)
	headers.Set(relay.HostHeader, id)
	c, _, err := websocket.Dial(ctx, "ws://"+addr+relay.Path, &websocket.DialOptions{HTTPHeader: headers, Subprotocols: []string{relay.Subprotocol}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	kind, nonce, err := c.Read(ctx)
	if err != nil || kind != websocket.MessageBinary || len(nonce) != relay.ChallengeSize {
		t.Fatal("expected admission prompt", err)
	}
	if h.waiting(channel) {
		t.Fatal("accepted before admission")
	}
	if err = c.Write(ctx, websocket.MessageBinary, []byte("invalid")); err != nil {
		t.Fatal(err)
	}
	if _, _, err = c.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatal("expected prompt rejection", err)
	}
	if h.waiting(channel) {
		t.Fatal("reserved a room")
	}
}

func TestHostQuotaIsolation(t *testing.T) {
	_, addr, a, b := protected(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for range maxHostRooms {
		c, err := a.Dial(ctx, addr, relay.NewChannel(), relay.Daemon)
		if err != nil {
			t.Fatal(err)
		}
		defer c.CloseNow()
	}
	if err := a.Probe(ctx, addr); err == nil {
		t.Fatal("exceeded quota")
	}
	if err := b.Probe(ctx, addr); err != nil {
		t.Fatal("second host affected", err)
	}
}
