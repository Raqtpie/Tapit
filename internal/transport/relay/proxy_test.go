package relay

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// The standard library caches environment proxy settings once per process.
// Exercise the real policy in a child with an isolated environment.
func TestHTTPSProxy(t *testing.T) {
	const flag = "TAPIT_SYNTHETIC_PROXY_TEST"
	if os.Getenv(flag) != "child" {
		bin, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, "-test.run=^TestHTTPSProxy$")
		cmd.Env = []string{flag + "=child"}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("proxy child: %v %s", err, out)
		}
		return
	}
	var visits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		visits.Add(1)
		if r.Method != "CONNECT" || r.Host != "relay.invalid:443" || r.Header.Get(ChannelHeader) != "" ||
			r.Header.Get(RoleHeader) != "" || r.Header.Get(HostHeader) != "" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected proxy request or leaked Tapit metadata")
		}
		h, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer h.Close()
		_, _ = h.Write([]byte("HTTP/1.1 407 private-proxy-message\r\nContent-Length: 0\r\n\r\n"))
	}))
	defer proxy.Close()
	t.Setenv("HTTPS_PROXY", proxy.URL)
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("NO_PROXY", "direct.invalid")
	// Never attempt to resolve any synthetic hostname on the real network.
	tr := handshakeClient.Transport.(*http.Transport)
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != proxy.Listener.Addr().String() {
			return nil, errors.New("external dial blocked")
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	for _, endpoint := range []string{"https://127.0.0.1:9000", "https://[::1]", "https://localhost.", "https://direct.invalid", "http://127.0.0.1:80", "http://relay.invalid"} {
		r, err := http.NewRequest("GET", endpoint, nil)
		if err != nil {
			t.Fatal(err)
		}
		if u, err := tr.Proxy(r); err != nil || u != nil {
			t.Fatal("proxy should be bypassed for", endpoint)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	client := Client{Home: t.TempDir()}
	if _, err := client.RegisterKey("wss://relay.invalid"); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{Daemon, Mobile} {
		_, err := client.Dial(ctx, "wss://relay.invalid", NewChannel(), role)
		if err == nil || !strings.Contains(err.Error(), "proxy refused") || strings.Contains(err.Error(), "private-proxy-message") {
			t.Fatalf("unexpected proxy rejection %v", err)
		}
	}
	if visits.Load() != 2 {
		t.Fatal("proxy was not used for both WSS roles")
	}
}

func TestFailedUpgradeClosesIdleHTTPWithoutDisruptingWebSockets(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	closed := make(chan struct{}, 1)
	refuse := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	refuse.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateClosed {
			select {
			case closed <- struct{}{}:
			default:
			}
		}
	}
	refuse.Start()
	defer refuse.Close()
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{Subprotocol}})
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.CloseNow()
		kind, b, err := ws.Read(ctx)
		if err == nil {
			err = ws.Write(ctx, kind, b)
		}
		if err != nil {
			t.Error(err)
		}
	}))
	defer peer.Close()
	c, err := Dial(ctx, peer.Listener.Addr().String(), NewChannel(), Mobile)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	if _, err := Dial(ctx, refuse.Listener.Addr().String(), NewChannel(), Daemon); !errors.Is(err, ErrAdmission) {
		t.Fatal(err)
	}
	select {
	case <-closed:
	case <-ctx.Done():
		t.Fatal("failed upgrade retained its HTTP connection")
	}
	if err := c.Write(ctx, websocket.MessageText, []byte("ok")); err != nil {
		t.Fatal(err)
	}
	_, msg, err := c.Read(ctx)
	if err != nil || string(msg) != "ok" {
		t.Fatal("live WebSocket closed by idle cleanup", err)
	}
}
