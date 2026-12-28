package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"tapit/internal/transport/relay"
)

// Failed proofs consume only a short-lived handshake slot. A phone can
// join an existing daemon, but cannot create a room or hold a waiting slot.
const (
	maxProofs    = 32
	maxHostRooms = 16
	proofTimeout = 4 * time.Second
)

type admission struct {
	hosts   map[string]ed25519.PublicKey
	proving chan struct{}
}

func NewRestricted(ids []string) (*Hub, error) {
	if len(ids) == 0 {
		return nil, errors.New("at least one relay host is required")
	}
	h := New()
	h.access = &admission{hosts: make(map[string]ed25519.PublicKey), proving: make(chan struct{}, maxProofs)}
	for _, id := range ids {
		k, err := relay.ParseHostID(id)
		if err != nil {
			return nil, errors.New("expected a public key from tapit relay-key")
		}
		h.access.hosts[id] = k
	}
	return h, nil
}

func (h *Hub) waiting(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.rooms[id]
	return !h.closed && r != nil && r.peers[0] != nil && r.peers[1] == nil
}

func (h *Hub) accept(w http.ResponseWriter, req *http.Request, id, role string) (*websocket.Conn, string) {
	headers := req.Header.Values(relay.HostHeader)
	host := ""
	switch {
	case h.access == nil || role == relay.Mobile:
		if len(headers) != 0 {
			http.Error(w, "unexpected host identity", http.StatusForbidden)
			return nil, ""
		}
		if h.access != nil && !h.waiting(id) {
			http.Error(w, "peer unavailable", http.StatusConflict)
			return nil, ""
		}
	default:
		if len(headers) != 1 || h.access.hosts[headers[0]] == nil {
			http.Error(w, "host admission required", http.StatusForbidden)
			return nil, ""
		}
		host = headers[0]
		select {
		case h.access.proving <- struct{}{}:
			defer func() { <-h.access.proving }()
		default:
			http.Error(w, "busy", http.StatusTooManyRequests)
			return nil, ""
		}
	}
	c, err := websocket.Accept(w, req, &websocket.AcceptOptions{Subprotocols: []string{relay.Subprotocol}})
	if err != nil {
		return nil, ""
	}
	if host != "" && !verifyHost(req.Context(), c, id, h.access.hosts[host]) {
		c.CloseNow()
		return nil, ""
	}
	c.SetReadLimit(relay.MaxFrame)
	return c, host
}

func verifyHost(ctx context.Context, c *websocket.Conn, id string, key ed25519.PublicKey) bool {
	ctx, cancel := context.WithTimeout(ctx, proofTimeout)
	defer cancel()
	var nonce [relay.ChallengeSize]byte
	rand.Read(nonce[:])
	c.SetReadLimit(ed25519.SignatureSize)
	if c.Write(ctx, websocket.MessageBinary, nonce[:]) != nil {
		return false
	}
	typ, sig, err := c.Read(ctx)
	return err == nil && typ == websocket.MessageBinary && ed25519.Verify(key, relay.ProofInput(id, nonce[:]), sig)
}
