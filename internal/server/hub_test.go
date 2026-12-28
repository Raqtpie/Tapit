package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"tapit/internal/transport"
	"tapit/internal/transport/relay"
)

func start(t *testing.T) (*Hub, string) {
	t.Helper()
	h := New()
	srv := httptest.NewServer(h.Handler())
	t.Cleanup(func() { h.Close(); srv.Close() })
	return h, srv.Listener.Addr().String()
}

func TestLocalRelay(t *testing.T) {
	h, addr := start(t)
	for range 6 {
		t.Run("probe", func(t *testing.T) {
			t.Parallel()
			if err := relay.Probe(t.Context(), addr); err != nil {
				t.Error(err)
			}
		})
	}
	t.Cleanup(func() {
		until := time.Now().Add(2 * time.Second)
		for time.Now().Before(until) {
			h.mu.Lock()
			n := len(h.rooms)
			h.mu.Unlock()
			if n == 0 {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Error("rooms were not released")
	})
}

func TestIsolationAndClose(t *testing.T) {
	_, addr := start(t)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	dial := func(id, role string) *websocket.Conn {
		c, err := relay.Dial(ctx, addr, id, role)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.CloseNow() })
		return c
	}
	id1, id2 := relay.NewChannel(), relay.NewChannel()
	a, b := dial(id1, relay.Daemon), dial(id2, relay.Daemon)
	x, y := dial(id1, relay.Mobile), dial(id2, relay.Mobile)
	recv := func(c *websocket.Conn, typ websocket.MessageType, body string) {
		k, v, err := c.Read(ctx)
		if err != nil || typ != k || string(v) != body {
			t.Fatalf("expected %s, got %s (%v)", body, v, err)
		}
	}
	for _, c := range []*websocket.Conn{a, b, x, y} {
		recv(c, websocket.MessageText, relay.Ready)
	}
	extra := dial(id1, relay.Mobile)
	if _, _, err := extra.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatal("duplicate peer")
	}
	if err := a.Write(ctx, websocket.MessageBinary, []byte("one")); err != nil {
		t.Fatal(err)
	}
	if err := b.Write(ctx, websocket.MessageBinary, []byte("two")); err != nil {
		t.Fatal(err)
	}
	recv(y, websocket.MessageBinary, "two")
	recv(x, websocket.MessageBinary, "one")
	x.CloseNow()
	if _, _, err := a.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatal("partner not disconnected")
	}
	if err := y.Write(ctx, websocket.MessageBinary, []byte("still up")); err != nil {
		t.Fatal(err)
	}
	recv(b, websocket.MessageBinary, "still up")
}

func TestBoundaries(t *testing.T) {
	_, addr := start(t)
	for _, x := range []string{"0.0.0.0:8080", "[::]:8888", "example.com:90", ":99"} {
		if transport.CheckLoopback(x) == nil {
			t.Fatal("public endpoint", x)
		}
	}
	for _, path := range []string{relay.Path, "/healthz"} {
		r, err := http.Get("http://" + addr + path)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r.Body)
		r.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if path == relay.Path && r.StatusCode != 400 {
			t.Fatal(r.StatusCode)
		}
		if path == "/healthz" && (r.StatusCode != 200 || !strings.Contains(string(data), "tapit-server")) {
			t.Fatal(r.StatusCode)
		}
	}
}

func TestRejectAmbiguousHandshake(t *testing.T) {
	h := New()
	defer h.Close()
	handler := h.Handler()
	for _, mutate := range []func(*http.Request){
		func(r *http.Request) { r.Header.Add(relay.RoleHeader, relay.Daemon) },
		func(r *http.Request) { r.Header.Add(relay.ChannelHeader, relay.NewChannel()) },
		func(r *http.Request) { r.Header.Add("Sec-WebSocket-Protocol", relay.Subprotocol) },
		func(r *http.Request) { r.Header.Set("Origin", "https://example.org") },
		func(r *http.Request) { r.URL.RawQuery = "unused=1" },
		func(r *http.Request) { r.URL.ForceQuery = true },
	} {
		req := httptest.NewRequest(http.MethodGet, relay.Path, nil)
		req.Header.Set(relay.ChannelHeader, relay.NewChannel())
		req.Header.Set(relay.RoleHeader, relay.Daemon)
		req.Header.Set("Sec-WebSocket-Protocol", relay.Subprotocol)
		mutate(req)
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), "invalid relay handshake") {
			t.Fatalf("unexpected reply: %d, %q", resp.Code, resp.Body.String())
		}
	}
}
