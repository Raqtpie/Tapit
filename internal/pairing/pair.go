// Package pairing exchanges a short-lived, out-of-band Tapit invitation for
// one mobile public key. No registration data is kept at the relay.
package pairing

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"tapit/internal/security"
	repo "tapit/internal/storage/repository"

	"tapit/internal/transport/relay"
)

var ErrInvite = errors.New("pairing rejected or invitation expired")

type Invitation struct {
	route  string
	token  string
	addr   string
	pin    string
	expiry time.Time
	spent  atomic.Bool
}

func New(host tls.Certificate, addr string, lifetime time.Duration) (*Invitation, error) {
	if _, err := relay.Endpoint(addr); err != nil {
		return nil, err
	}
	if lifetime < time.Second || lifetime > 5*time.Minute {
		return nil, errors.New("invitation lifetime must be 1s to 5m")
	}
	var b [32]byte
	rand.Read(b[:])
	return &Invitation{route: relay.NewChannel(), token: base64.RawURLEncoding.EncodeToString(b[:]), addr: addr, pin: security.Pin(host.Leaf), expiry: time.Now().Add(lifetime)}, nil
}

// URI is a single-use capability. Never send this string to the relay or logs.
func (i *Invitation) URI() string {
	v := url.Values{"v": {"1"}, "route": {i.route}, "pin": {i.pin}, "token": {i.token}, "relay": {i.addr}, "exp": {strconv.FormatInt(i.expiry.UnixMilli(), 10)}}
	return "tapit://pair?" + v.Encode()
}

type request struct {
	Version int    `json:"v"`
	Type    string `json:"type"`
	Token   string `json:"token"`
	Name    string `json:"name"`
}
type result struct {
	Version  int    `json:"v"`
	Type     string `json:"type"`
	DeviceID string `json:"device_id"`
	Channel  string `json:"channel"`
}

func (i *Invitation) Run(ctx context.Context, host tls.Certificate, db repo.Store) (repo.Device, error) {
	return i.RunWithRelay(ctx, host, db, relay.Client{}, nil)
}
func (i *Invitation) RunWithRelay(ctx context.Context, host tls.Certificate, db repo.Store, rc relay.Client, waiting func() error) (repo.Device, error) {
	if security.Pin(host.Leaf) != i.pin || i.spent.Load() {
		return repo.Device{}, ErrInvite
	}
	ctx, cancel := context.WithDeadline(ctx, i.expiry)
	defer cancel()
	for {
		var displayErr error
		raw, err := rc.Stream(ctx, i.addr, i.route, relay.Daemon, func() error {
			if waiting != nil {
				displayErr = waiting()
				waiting = nil
			}
			return displayErr
		})
		if displayErr != nil {
			return repo.Device{}, displayErr
		}
		if errors.Is(err, relay.ErrAdmission) || errors.Is(err, relay.ErrKey) {
			return repo.Device{}, err
		}
		if err == nil {
			defer raw.Close()
			return i.exchange(ctx, host, db, raw)
		}
		select {
		case <-ctx.Done():
			return repo.Device{}, ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
	}
}
func (i *Invitation) exchange(ctx context.Context, host tls.Certificate, db repo.Store, raw net.Conn) (repo.Device, error) {
	c, err := security.Accept(ctx, raw, host, "", true)
	if err != nil {
		return repo.Device{}, ErrInvite
	}
	if err = c.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return repo.Device{}, err
	}
	data, err := security.Read(c)
	if err != nil || len(data) > 2048 {
		return repo.Device{}, ErrInvite
	}
	var req request
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF || req.Version != 1 || req.Type != "device.pair" {
		return repo.Device{}, ErrInvite
	}
	name := strings.TrimSpace(req.Name)
	if len(name) == 0 || len(name) > 96 || strings.IndexFunc(name, unicode.IsControl) != -1 {
		return repo.Device{}, ErrInvite
	}
	if subtle.ConstantTimeCompare([]byte(req.Token), []byte(i.token)) != 1 || !time.Now().Before(i.expiry) || !i.spent.CompareAndSwap(false, true) {
		return repo.Device{}, ErrInvite
	}
	id, err := repo.NewID()
	if err != nil {
		return repo.Device{}, err
	}
	dev := repo.Device{ID: id, Name: name, CreatedAt: time.Now().UTC()}
	link := repo.Link{DeviceID: id, PeerPin: security.Pin(c.ConnectionState().PeerCertificates[0]), Channel: relay.NewChannel(), Relay: i.addr}
	err = db.WithinTx(ctx, func(tx repo.Repositories) error {
		if !time.Now().Before(i.expiry) {
			return ErrInvite
		}
		if err := tx.CreateDevice(ctx, dev); err != nil {
			return err
		}
		return tx.CreateLink(ctx, link)
	})
	if err != nil {
		return repo.Device{}, err
	}
	msg, err := json.Marshal(result{1, "device.paired", id, link.Channel})
	if err == nil {
		err = security.Write(c, msg)
	}
	if err != nil {
		return dev, errors.New("device registered but response delivery failed; check tapit devices")
	}
	return dev, nil
}
