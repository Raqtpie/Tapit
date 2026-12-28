package relay

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/coder/websocket"
)

// The host key is specific to one relay URL and is unrelated to the Tapit
// pairing identity. It grants room creation only. Phones never receive it.
const (
	HostHeader    = "X-Tapit-Host"
	Admitted      = "tapit.host.v1 admitted"
	ChallengeSize = 32
)

var (
	ErrAdmission = errors.New("relay did not admit this computer; check tapit relay-key and the relay's allowed public keys")
	ErrKey       = errors.New("invalid relay host key or file permissions")
)

// Client without a profile implements the original local relay protocol.
type Client struct{ Home string }

func (c Client) keyPath(endpoint string) string {
	return filepath.Join(c.Home, fmt.Sprintf("relay-%x.key", sha256.Sum256([]byte(endpoint))))
}
func (c Client) load(endpoint string) (ed25519.PrivateKey, error) {
	if c.Home == "" {
		return nil, nil
	}
	path := c.keyPath(endpoint)
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() != ed25519.SeedSize || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return nil, ErrKey
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) != ed25519.SeedSize {
		return nil, ErrKey
	}
	return ed25519.NewKeyFromSeed(data), nil
}

func publicID(key ed25519.PrivateKey) string {
	return base64.RawURLEncoding.EncodeToString(key.Public().(ed25519.PublicKey))
}

// RegisterKey publishes a complete key atomically, even on concurrent setup.
// Only the public half is returned. Dial never generates missing keys.
func (c Client) RegisterKey(addr string) (string, error) {
	endpoint, err := Endpoint(addr)
	if err != nil {
		return "", err
	}
	if c.Home == "" {
		return "", ErrKey
	}
	if key, err := c.load(endpoint); err != nil {
		return "", err
	} else if key != nil {
		return publicID(key), nil
	}
	var seed [ed25519.SeedSize]byte
	rand.Read(seed[:])
	f, err := os.CreateTemp(c.Home, ".relay-host-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(seed[:])
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return "", err
	}
	if err = os.Link(f.Name(), c.keyPath(endpoint)); err != nil && !os.IsExist(err) {
		return "", err
	}
	key, err := c.load(endpoint)
	if err != nil || key == nil {
		return "", ErrKey
	}
	return publicID(key), nil
}

func ParseHostID(id string) (ed25519.PublicKey, error) {
	if len(id) != base64.RawURLEncoding.EncodedLen(ed25519.PublicKeySize) {
		return nil, ErrKey
	}
	k, err := base64.RawURLEncoding.Strict().DecodeString(id)
	if err != nil || len(k) != ed25519.PublicKeySize {
		return nil, ErrKey
	}
	return ed25519.PublicKey(k), nil
}

// ProofInput binds admission to this role, channel and fresh server challenge.
func ProofInput(channel string, nonce []byte) []byte {
	return append([]byte("tapit.relay.v1\x00host-admission\x00daemon\x00"+channel+"\x00"), nonce...)
}
func prove(ctx context.Context, ws *websocket.Conn, key ed25519.PrivateKey, channel string) error {
	ws.SetReadLimit(ChallengeSize)
	typ, nonce, err := ws.Read(ctx)
	if err != nil || typ != websocket.MessageBinary || len(nonce) != ChallengeSize {
		return ErrAdmission
	}
	if err = ws.Write(ctx, websocket.MessageBinary, ed25519.Sign(key, ProofInput(channel, nonce))); err != nil {
		return ErrAdmission
	}
	typ, ack, err := ws.Read(ctx)
	if err != nil || typ != websocket.MessageText || string(ack) != Admitted {
		return ErrAdmission
	}
	return nil
}
