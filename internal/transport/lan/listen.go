package lan

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"
)

// One endpoint set belongs to exactly one paired link. Its owner must use
// the same pinned TLS server and revocation context as the relay.
type Access struct {
	ctx       context.Context
	serve     func(context.Context, net.Conn)
	mu        sync.Mutex
	group     sync.WaitGroup
	slots     chan struct{}
	next      time.Time
	closed    bool
	listeners map[netip.Prefix]*listener
}

type listener struct {
	net.Listener
	ctx  context.Context
	stop context.CancelFunc
}

func New(ctx context.Context, serve func(context.Context, net.Conn)) *Access {
	return &Access{ctx: ctx, serve: serve, slots: make(chan struct{}, 4), listeners: make(map[netip.Prefix]*listener)}
}

// Offer is called only by a relay hello after authentication. Device loss
// cancels both accept and all outstanding direct streams.
func (a *Access) Offer(enabled bool) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || a.ctx.Err() != nil {
		return nil
	}
	now := time.Now()
	if !enabled {
		a.clear()
		return nil
	}
	if !now.Before(a.next) {
		a.refresh(LocalNetworks())
		a.next = now.Add(15 * time.Second)
	}
	var out []string
	for _, s := range a.listeners {
		out = append(out, s.Addr().String())
	}
	slices.Sort(out)
	return out
}

func (a *Access) refresh(networks []netip.Prefix) {
	for p, s := range a.listeners {
		found := false
		for _, current := range networks {
			if p == current {
				found = true
				break
			}
		}
		if !found {
			s.stop()
			s.Close()
			delete(a.listeners, p)
		}
	}
	for _, p := range networks {
		if !PrivatePrefix(p) || a.listeners[p] != nil {
			continue
		}
		l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IP(p.Addr().AsSlice())})
		if err != nil {
			continue
		}
		ctx, stop := context.WithCancel(a.ctx)
		s := &listener{l, ctx, stop}
		a.listeners[p] = s
		a.group.Go(func() { a.accept(s, p) })
	}
}

func (a *Access) accept(s *listener, network netip.Prefix) {
	for {
		c, err := s.Accept()
		if err != nil {
			return
		}
		remote := c.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap()
		if !usable(network, remote) || s.ctx.Err() != nil {
			c.Close()
			continue
		}
		select {
		case a.slots <- struct{}{}:
			a.group.Go(func() {
				defer func() { <-a.slots }()
				defer c.Close()
				stop := context.AfterFunc(s.ctx, func() { c.Close() })
				defer stop()
				a.serve(s.ctx, c)
			})
		default:
			c.Close()
		}
	}
}

func (a *Access) clear() {
	for p, s := range a.listeners {
		s.stop()
		s.Close()
		delete(a.listeners, p)
	}
	a.next = time.Time{}
}

func (a *Access) Close() {
	a.mu.Lock()
	a.closed = true
	a.clear()
	a.mu.Unlock()
	a.group.Wait()
}
