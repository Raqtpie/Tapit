package daemon

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net"
	"sync"
	"time"

	"tapit/internal/agents"
	"tapit/internal/push"
	"tapit/internal/security"
	repo "tapit/internal/storage/repository"
	"tapit/internal/transport/lan"
	"tapit/internal/transport/relay"
	"tapit/protocol"
	"tapit/protocol/model"
	"tapit/protocol/permission"
	"tapit/protocol/session"
)

const refreshInterval = 250 * time.Millisecond

// Shared by all authenticated peers of one daemon, including reconnects.
type deviceRouter struct {
	adapters    agents.Registry
	pushEnabled bool
	usage       usageCache
}

// Manage holds one relay slot per active phone. It reconciles local changes
// even when another CLI process updates SQLite. No persistent state on the relay.
func Manage(ctx context.Context, store repo.Store, identity tls.Certificate, rc relay.Client, adapter agents.Registry) {
	var group sync.WaitGroup
	gateway, webhook, err := push.FromEnv()
	if err != nil {
		slog.Warn("Push configuration invalid, notifications disabled")
		gateway, webhook = nil, nil
	}
	if gateway != nil || webhook != nil {
		publisher := &wakePublisher{db: store, gateway: gateway, webhook: webhook}
		group.Go(func() { publisher.run(ctx, adapter) })
	}
	if rc.Home != "" {
		group.Go(func() { sweepUploadCache(ctx) })
	}
	router := &deviceRouter{adapters: adapter, pushEnabled: gateway != nil}
	active := map[repo.Link]context.CancelFunc{}
	storeFailed := false
	defer func() {
		for _, stop := range active {
			stop()
		}
		group.Wait()
	}()
	ticker := time.NewTicker(refreshInterval)
	defer ticker.Stop()
	for {
		q, cancel := context.WithTimeout(ctx, time.Second)
		links, err := store.ActiveLinks(q)
		cancel()
		if err != nil && !storeFailed && ctx.Err() == nil {
			slog.Warn("Device registry unavailable, suspending connections")
		}
		if storeFailed && err == nil {
			slog.Info("Device registry recovered")
		}
		storeFailed = err != nil
		next := map[repo.Link]bool{}
		if err == nil {
			for _, link := range links {
				next[link] = true
				if _, ok := active[link]; !ok {
					run, stop := context.WithCancel(ctx)
					active[link] = stop
					group.Go(func() { router.watch(run, store, identity, rc, link) })
				}
			}
		}
		// Losing access to the authority also closes existing connections.
		for k, stop := range active {
			if !next[k] {
				stop()
				delete(active, k)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (r *deviceRouter) watch(ctx context.Context, store repo.Store, host tls.Certificate, rc relay.Client, l repo.Link) {
	if l.Relay == "" {
		return
	}
	// The relay remains available while the phone uses a direct stream.
	access := lan.New(ctx, func(local context.Context, raw net.Conn) {
		_ = r.serveConnectedPeer(local, store, host, raw, l, nil)
	})
	defer access.Close()
	delay := 250 * time.Millisecond
	for ctx.Err() == nil {
		start := time.Now()
		raw, err := rc.Stream(ctx, l.Relay, l.Channel, relay.Daemon, nil)
		if err == nil {
			stop := context.AfterFunc(ctx, func() { raw.Close() })
			err = r.serveConnectedPeer(ctx, store, host, raw, l, access)
			stop()
			raw.Close()
		}
		if err != nil && ctx.Err() == nil && delay == 250*time.Millisecond {
			// Neither the raw error nor endpoint is safe to log (URLs and invitations).
			slog.Debug("Device channel ended", "duration_ms", time.Since(start).Milliseconds())
		}
		if time.Since(start) > 3*time.Second {
			delay = 250 * time.Millisecond
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(delay*2, 3*time.Second)
	}
}

func servePeer(ctx context.Context, db repo.Store, host tls.Certificate, raw net.Conn, link repo.Link, adapter agents.Registry) error {
	return (&deviceRouter{adapters: adapter}).serveConnectedPeer(ctx, db, host, raw, link, nil)
}
func (r *deviceRouter) serveConnectedPeer(ctx context.Context, db repo.Store, host tls.Certificate, raw net.Conn, link repo.Link, access *lan.Access) error {
	conn, err := security.AcceptControl(ctx, raw, host, link.PeerPin)
	if err != nil {
		return err
	}
	if err = db.CheckLink(ctx, link); err != nil {
		return err
	}
	if conn.ConnectionState().NegotiatedProtocol != security.ControlALPN {
		return errors.New("control protocol not negotiated")
	}
	peer := controlPeer{conn: conn, db: db, link: link, deviceRouter: r, lan: access}
	return peer.serve(ctx)
}

func requestTimeout(body protocol.Payload) time.Duration {
	if start, ok := body.(*session.Start); ok {
		return start.HostBudget()
	}
	return 33 * time.Second
}

// A valid payload can still exceed the frame budget after JSON escaping.
// Keep the same correlation ID and connection. Never repeat a host action
// or turn an uncertain receipt into an explicit rejection.
func failedReceipt(request protocol.Payload) session.Result {
	code := "not_available"
	switch request.(type) {
	case *session.Start:
		code = "creation_not_confirmed"
	case *session.RunCommand:
		code = "rejected_or_unknown"
	case *model.Set:
		code = "model_unconfirmed"
	case *permission.Set:
		code = "permission_unconfirmed"
	}
	return session.Result{Code: code}
}
