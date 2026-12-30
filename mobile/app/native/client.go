// Tapit's phone-side TLS stream. Only one actor should read a link at a time.
package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"tapit/internal/security"
	"tapit/internal/transport/relay"
	"tapit/protocol"
	"tapit/protocol/device"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

type invitation struct {
	route, pin, token, relay string
	expires                  time.Time
}

var (
	errInvite        = errors.New("invalid_invite")
	errAuth          = errors.New("authentication")
	errLink          = errors.New("offline")
	errFrame         = errors.New("invalid_frame")
	errNotNegotiated = errors.New("not_available")
	errUncertain     = errors.New("pair_unconfirmed")
)

func parseInvitation(raw string) (invitation, error) {
	if len(raw) > 2048 {
		return invitation{}, errInvite
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "tapit" || u.Host != "pair" || u.User != nil || u.Path != "" || strings.Contains(raw, "#") {
		return invitation{}, errInvite
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(q) != 6 || q.Get("v") != "1" {
		return invitation{}, errInvite
	}
	for _, values := range q {
		if len(values) != 1 {
			return invitation{}, errInvite
		}
	}
	expiry, err := strconv.ParseInt(q.Get("exp"), 10, 64)
	if err != nil || expiry <= time.Now().UnixMilli() {
		return invitation{}, errInvite
	}
	token, err := base64.RawURLEncoding.Strict().DecodeString(q.Get("token"))
	if err != nil || len(token) != 32 || !relay.ValidChannel(q.Get("route")) || !relay.ValidChannel(q.Get("pin")) {
		return invitation{}, errInvite
	}
	if _, err := relay.Endpoint(q.Get("relay")); err != nil {
		return invitation{}, errInvite
	}
	return invitation{q.Get("route"), q.Get("pin"), q.Get("token"), q.Get("relay"), time.UnixMilli(expiry)}, nil
}

// The record is opaque to the UI. It must only be persisted through the platform vault.
type binding struct {
	Device  string
	Channel string
	Pin     string
	Relay   string
	Key     []byte
	LAN     []string `json:",omitempty"`
}

func (b binding) certificate() (tls.Certificate, error) {
	key, err := x509.ParseECPrivateKey(b.Key)
	if err != nil || key.Curve != elliptic.P256() {
		return tls.Certificate{}, errAuth
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 126))
	if err != nil {
		return tls.Certificate{}, errAuth
	}
	now := time.Now()
	spec := &x509.Certificate{
		SerialNumber: serial.Add(serial, big.NewInt(1)), Subject: pkix.Name{CommonName: "Tapit Mobile"},
		NotBefore: now.Add(-time.Minute * 5), NotAfter: now.AddDate(1, 0, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, spec, spec, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, errAuth
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

// The invitation pins a public key. The desktop renews its self-signed leaf at startup.
// Trust only that exact leaf after its key, signature, name, lifetime and usage check out.
func pinnedHost(pin string) func(tls.ConnectionState) error {
	return func(s tls.ConnectionState) error {
		if len(s.PeerCertificates) != 1 || s.DidResume {
			return errAuth
		}
		cert := s.PeerCertificates[0]
		if security.Pin(cert) != pin || cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature) != nil {
			return errAuth
		}
		roots := x509.NewCertPool()
		roots.AddCert(cert)
		if _, e := cert.Verify(x509.VerifyOptions{Roots: roots, DNSName: "tapit.local"}); e != nil {
			return errAuth
		}
		return nil
	}
}

type link struct {
	preferLAN bool
	direct    bool
	wire      controlWire
	mu        sync.Mutex
	follow    *readWindow
	broken    bool
	conn      *tls.Conn
	raw       net.Conn
	ctx       context.Context
	cancel    context.CancelFunc
	once      sync.Once
}

var keepaliveInterval atomic.Int64

func init() {
	keepaliveInterval.Store(int64(35 * time.Second))
}

func (l *link) close() {
	l.once.Do(func() { l.cancel(); _ = l.raw.Close() })
}

func (l *link) fail() {
	l.broken = true
	l.follow = nil
	l.close()
}

func (l *link) keepalive(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	pkt := []byte{protocol.BinaryKeepaliveTag}
	for {
		select {
		case <-l.ctx.Done():
			return
		case <-ticker.C:
			if !l.mu.TryLock() {
				continue
			}
			if l.broken {
				l.mu.Unlock()
				return
			}
			if l.follow == nil && l.wire.device.Has("controls", "device.keepalive") {
				if l.conn.SetWriteDeadline(time.Now().Add(5*time.Second)) != nil || security.Write(l.conn, pkt) != nil {
					l.fail()
					l.mu.Unlock()
					return
				}
				_ = l.conn.SetWriteDeadline(time.Time{})
			}
			l.mu.Unlock()
		}
	}
}

func (b binding) dial(deadline time.Time) (*link, error) {
	return b.openTransport(deadline, func(ctx context.Context) (net.Conn, error) {
		return relay.Stream(ctx, b.Relay, b.Channel, relay.Mobile)
	})
}

// Direct connections and relay streams have identical identity checks.
// Only the relay may be used to enroll a new device.
func (b binding) openTransport(deadline time.Time, dial func(context.Context) (net.Conn, error)) (*link, error) {
	cert, err := b.certificate()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	timeout := time.AfterFunc(time.Until(deadline), cancel)
	defer timeout.Stop()
	raw, err := dial(ctx)
	if err != nil {
		cancel()
		return nil, errLink
	}
	// The WSS dialer retains normal system trust. Only this inner mTLS connection
	// uses the invitation pin instead of the public Web PKI.
	var protocols []string
	if b.Device != "" {
		protocols = []string{security.ControlALPN}
	}
	conn := tls.Client(raw, &tls.Config{NextProtos: protocols, MinVersion: tls.VersionTLS13, ServerName: "tapit.local",
		Certificates: []tls.Certificate{cert}, InsecureSkipVerify: true, VerifyConnection: pinnedHost(b.Pin),
		SessionTicketsDisabled: true})
	if err = conn.HandshakeContext(ctx); err != nil {
		cancel()
		raw.Close()
		return nil, errAuth
	}
	if b.Device != "" && conn.ConnectionState().NegotiatedProtocol != security.ControlALPN {
		cancel()
		raw.Close()
		return nil, errFrame
	}
	return &link{conn: conn, raw: raw, ctx: ctx, cancel: cancel}, nil
}

func pair(raw, name string) (binding, error) {
	var empty binding
	invitation, err := parseInvitation(raw)
	if err != nil {
		return empty, err
	}
	if name == "" || len(name) > 96 {
		return empty, errInvite
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return empty, errAuth
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return empty, errAuth
	}
	b := binding{Pin: invitation.pin, Relay: invitation.relay, Channel: invitation.route, Key: der}
	deadline := time.Now().Add(20 * time.Second)
	if invitation.expires.Before(deadline) {
		deadline = invitation.expires
	}
	l, err := b.dial(deadline)
	if err != nil {
		return empty, err
	}
	defer l.close()
	if time.Now().After(deadline) || l.conn.SetDeadline(deadline) != nil {
		return empty, errInvite
	}
	data, _ := json.Marshal(map[string]any{"v": 1, "type": "device.pair", "name": name, "token": invitation.token})
	if security.Write(l.conn, data) != nil {
		return empty, errUncertain
	}
	ack, err := security.Read(l.conn)
	var resp struct {
		V       int    `json:"v"`
		Kind    string `json:"type"`
		Device  string `json:"device_id"`
		Channel string `json:"channel"`
	}
	if err != nil || json.Unmarshal(ack, &resp) != nil || resp.V != 1 || resp.Kind != "device.paired" || uuid.Validate(resp.Device) != nil || !relay.ValidChannel(resp.Channel) || resp.Channel == invitation.route {
		return empty, errUncertain
	}
	b.Device, b.Channel = resp.Device, resp.Channel
	return b, nil
}

func (l *link) exchange(frame protocol.Frame) (protocol.Frame, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var empty protocol.Frame
	if l.broken {
		return empty, errLink
	}
	// Only the compiled native bridge may declare device capabilities, including
	// periodic hello refreshes produced by the foreground UI.
	if h, ok := frame.Body.(*protocol.DeviceHello); ok {
		copy := *h
		copy.Offer = protocol.ClientOffer()
		if l.preferLAN {
			copy.Offer = copy.Offer.WithLAN()
		}
		frame.Body = &copy
	}
	data, err := frame.Encode()
	if err != nil || frame.ReplyTo != "" {
		return empty, errFrame
	}
	offer := l.wire.offer(frame)
	request, ok := protocol.HostRequest(frame.Body, offer)
	if !ok {
		// A heartbeat may have withdrawn this feature while a previously
		// valid request waited on the link. Reject locally, before any I/O.
		if protocol.RequestsFast(frame.Body) {
			return empty, errNotNegotiated
		}
		if read, ok := frame.Body.(*protocol.SessionRead); ok && read.Follow && frame.Agent != "" {
			return empty, errNotNegotiated
		}
		switch v := frame.Body.(type) {
		case *protocol.PushRegister, *protocol.PushUnregister, *protocol.PushResolve, *protocol.AttachmentBegin, *protocol.AttachmentChunk, *protocol.AttachmentCancel:
			return empty, errNotNegotiated
		case *message.Send:
			if len(v.Attachments) > 0 {
				return empty, errNotNegotiated
			}
		case *session.Start:
			if v.Worktree != nil || len(v.Attachments) > 0 {
				return empty, errNotNegotiated
			}
		case *session.Task, *session.FileRead, *session.FileStream, *protocol.StepsRead, *protocol.ContextRead, *protocol.ChangesRead, *message.Steer,
			*session.PanelRead, *session.CommandsRead, *session.RunCommand, *session.WorkspaceRead:
			if frame.Agent != "" {
				return empty, errNotNegotiated
			}
		}
		return empty, errFrame
	}
	reply, err := l.transfer(frame, data, request, offer)
	if err != nil {
		// Stop queued exchanges before releasing the lock. The JS caller
		// will also drop this handle, but that happens after we return.
		l.fail()
		return empty, err
	}
	return reply, nil
}

func (b binding) connect() (*link, *device.Snapshot, error) {
	return b.connectWith(false, nil)
}

func (l *link) hello(id string) (*device.Snapshot, error) {
	snap, err := l.exchange(protocol.Frame{ID: uuid.NewString(), Body: &protocol.DeviceHello{DeviceID: id}})
	caps, ok := snap.Body.(*device.Snapshot)
	if err != nil || !ok {
		l.close()
		return nil, errAuth
	}
	return caps, nil
}
