// Package server forwards opaque frames between the two sides of a relay channel.
// It intentionally never imports the command protocol, daemon, or database.
package server

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"

	"tapit/internal/transport/relay"
)

const maxRooms = 128

type room struct {
	peers    [2]*websocket.Conn
	host     string
	admitted chan struct{}
	ready    chan struct{}
	done     chan struct{}
	timer    *time.Timer
}

type Hub struct {
	mu     sync.Mutex
	rooms  map[string]*room
	closed bool
	access *admission
}

func New() *Hub { return &Hub{rooms: make(map[string]*room)} }

func (h *Hub) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"service":"tapit-server","status":"ok"}`))
	})
	mux.HandleFunc("GET "+relay.Path, h.servePeer)
	return mux
}

func (h *Hub) join(id, host string, slot int, c *websocket.Conn) (*room, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, false
	}
	r := h.rooms[id]
	if r == nil {
		if len(h.rooms) >= maxRooms {
			return nil, false
		}
		if h.access != nil {
			if slot != 0 || host == "" {
				return nil, false
			}
			n := 0
			for _, other := range h.rooms {
				if other.host == host {
					n++
				}
			}
			if n >= maxHostRooms {
				return nil, false
			}
		}
		r = &room{host: host, ready: make(chan struct{}), done: make(chan struct{})}
		if h.access != nil {
			r.admitted = make(chan struct{})
		}
		h.rooms[id] = r
		r.timer = time.AfterFunc(30*time.Second, func() { h.drop(id, r, true) })
	}
	if r.peers[slot] != nil {
		return nil, false
	}
	r.peers[slot] = c
	paired := r.peers[1-slot] != nil
	if paired {
		r.timer.Stop()
	}
	return r, paired
}

// An old reader exiting must never tear down a later pair reusing this channel.
func (h *Hub) drop(id string, r *room, waitingOnly bool) {
	h.mu.Lock()
	if h.rooms[id] != r || (waitingOnly && r.peers[0] != nil && r.peers[1] != nil) {
		h.mu.Unlock()
		return
	}
	delete(h.rooms, id)
	close(r.done)
	r.timer.Stop()
	h.mu.Unlock()
	for _, p := range r.peers {
		if p != nil {
			p.CloseNow()
		}
	}
}

func (h *Hub) Close() {
	h.mu.Lock()
	h.closed = true
	rooms := h.rooms
	h.rooms = make(map[string]*room)
	h.mu.Unlock()
	for _, r := range rooms {
		close(r.done)
		r.timer.Stop()
		for _, p := range r.peers {
			if p != nil {
				p.CloseNow()
			}
		}
	}
}

func write(c *websocket.Conn, t websocket.MessageType, b []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return c.Write(ctx, t, b)
}

func (h *Hub) servePeer(w http.ResponseWriter, req *http.Request) {
	id, role := req.Header.Get(relay.ChannelHeader), req.Header.Get(relay.RoleHeader)
	if req.URL.RawQuery != "" || req.URL.ForceQuery || len(req.Header.Values("Origin")) != 0 ||
		len(req.Header.Values(relay.ChannelHeader)) != 1 || !relay.ValidChannel(id) ||
		len(req.Header.Values(relay.RoleHeader)) != 1 || (role != relay.Daemon && role != relay.Mobile) ||
		len(req.Header.Values("Sec-WebSocket-Protocol")) != 1 || req.Header.Get("Sec-WebSocket-Protocol") != relay.Subprotocol {
		http.Error(w, "invalid relay handshake", http.StatusBadRequest)
		return
	}
	c, host := h.accept(w, req, id, role)
	if c == nil {
		return
	}
	slot := 0
	if role == relay.Mobile {
		slot = 1
	}
	r, paired := h.join(id, host, slot, c)
	if r == nil {
		c.CloseNow()
		return
	}
	defer h.drop(id, r, false)
	if r.admitted != nil {
		if slot == 0 {
			if write(c, websocket.MessageText, []byte(relay.Admitted)) != nil {
				return
			}
			close(r.admitted)
		} else {
			// Do not let the second connection's ready signal overtake admission.
			select {
			case <-r.admitted:
			case <-r.done:
				return
			}
		}
	}
	if paired {
		slog.Debug("Paired relay peers")
		for _, p := range r.peers {
			if err := write(p, websocket.MessageText, []byte(relay.Ready)); err != nil {
				return
			}
		}
		close(r.ready)
	}
	for {
		// Paired phones suspend polling in the background. The independent
		// admission timer still closes rooms without a second peer in 30s.
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		typ, body, err := c.Read(ctx)
		cancel()
		if err != nil || typ != websocket.MessageBinary || len(body) == 0 {
			return
		}
		// Neither side may transmit application data before both peers are present.
		select {
		case <-r.ready:
		default:
			h.mu.Lock()
			joined := r.peers[1-slot] != nil
			h.mu.Unlock()
			if !joined {
				return
			}
			// One peer may have seen "ready" while the other write finishes.
			select {
			case <-r.ready:
			case <-r.done:
				return
			}
		}

		if err := write(r.peers[1-slot], typ, body); err != nil {
			return
		}
	}
}
