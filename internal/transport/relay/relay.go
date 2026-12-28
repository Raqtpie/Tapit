// Package relay defines the loopback and WSS relay transport. It has no agent dependencies.
package relay

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"
)

const (
	Subprotocol   = "tapit.relay.v1"
	ChannelHeader = "X-Tapit-Channel"
	RoleHeader    = "X-Tapit-Role"
	Path          = "/v1/relay"
	Daemon        = "daemon"
	Mobile        = "mobile"
	Ready         = "ready"
	MaxFrame      = 512 << 10
)

// One isolated HTTP/1 transport serves every WebSocket upgrade. Neither
// HTTP redirects nor a cleartext proxy may receive Tapit routing headers.
var handshakeClient = &http.Client{
	Transport: &http.Transport{
		Proxy: relayProxy,
		OnProxyConnectResponse: func(_ context.Context, _ *url.URL, _ *http.Request, r *http.Response) error {
			if r.StatusCode != http.StatusOK {
				// A proxy can place arbitrary text in the status line.
				return errors.New("relay proxy refused the TLS tunnel")
			}
			return nil
		},
		IdleConnTimeout: 30 * time.Second,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// coder/websocket translates ws(s) to http(s) before calling the transport.
// ProxyFromEnvironment handles HTTPS_PROXY and NO_PROXY for remote WSS only.
func relayProxy(r *http.Request) (*url.URL, error) {
	host := r.URL.Hostname()
	ip, _ := netip.ParseAddr(host)
	if r.URL.Scheme != "https" || ip.IsLoopback() || strings.EqualFold(strings.TrimSuffix(host, "."), "localhost") {
		return nil, nil
	}
	return http.ProxyFromEnvironment(r)
}

func NewChannel() string {
	var buf [32]byte
	rand.Read(buf[:])
	return hex.EncodeToString(buf[:])
}

func ValidChannel(id string) bool {
	if len(id) != 64 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func Dial(ctx context.Context, addr, channel, role string) (*websocket.Conn, error) {
	return Client{}.Dial(ctx, addr, channel, role)
}

func (rc Client) Dial(ctx context.Context, addr, channel, role string) (*websocket.Conn, error) {
	endpoint, err := Endpoint(addr)
	if err != nil {
		return nil, err
	}
	if !ValidChannel(channel) || (role != Daemon && role != Mobile) {
		return nil, errors.New("invalid relay parameters")
	}
	header := http.Header{}
	header.Set(ChannelHeader, channel)
	header.Set(RoleHeader, role)
	var key ed25519.PrivateKey
	if role == Daemon {
		key, err = rc.load(endpoint)
		if err != nil {
			return nil, err
		}
		if key != nil {
			header.Set(HostHeader, publicID(key))
		}
	}
	c, response, err := websocket.Dial(ctx, endpoint, &websocket.DialOptions{HTTPClient: handshakeClient, HTTPHeader: header, Subprotocols: []string{Subprotocol}})
	if err != nil {
		handshakeClient.CloseIdleConnections()
		if role == Daemon && response != nil && response.StatusCode == http.StatusForbidden {
			return nil, ErrAdmission
		}
		return nil, err
	}
	if c.Subprotocol() != Subprotocol {
		closeSocket(c)
		return nil, errors.New("unsupported relay protocol")
	}
	if key != nil {
		if err = prove(ctx, c, key, channel); err != nil {
			closeSocket(c)
			return nil, err
		}
	}
	c.SetReadLimit(MaxFrame)
	return c, nil
}

// HTTP 101 detaches the upgraded connection. Closing it also gives the
// shared transport a chance to drop any remaining idle HTTP connections.
// Live upgrades for other peers are unaffected.
func closeSocket(c *websocket.Conn) error {
	defer handshakeClient.CloseIdleConnections()
	return c.CloseNow()
}

// Probe exercises a temporary pair with random test bytes. It never sends user data.
func Probe(ctx context.Context, addr string) error {
	return Client{}.Probe(ctx, addr)
}
func (rc Client) Probe(ctx context.Context, addr string) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	channel := NewChannel()
	a, err := rc.Dial(ctx, addr, channel, Daemon)
	if err != nil {
		return err
	}
	defer closeSocket(a)
	b, err := rc.Dial(ctx, addr, channel, Mobile)
	if err != nil {
		return err
	}
	defer closeSocket(b)
	for _, c := range []*websocket.Conn{a, b} {
		typ, body, err := c.Read(ctx)
		if err != nil {
			return err
		}
		if typ != websocket.MessageText || string(body) != Ready {
			return errors.New("missing relay ready message")
		}
	}
	for range 2 {
		data := NewChannel()
		if err := a.Write(ctx, websocket.MessageBinary, []byte(data)); err != nil {
			return err
		}
		typ, body, err := b.Read(ctx)
		if err != nil {
			return err
		}
		if typ != websocket.MessageBinary || string(body) != data {
			return errors.New("relay response mismatch")
		}
		a, b = b, a
	}
	return nil
}
