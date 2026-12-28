package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"slices"
	"sync"
	"time"

	"tapit/internal/agents"
	"tapit/internal/push"
	repo "tapit/internal/storage/repository"
	"tapit/protocol"
	"tapit/protocol/session"
)

// These four messages are device operations. No adapter receives push tokens.
// Registration and resolution always use the authenticated peer's own link.
func (p *controlPeer) pushReply(ctx context.Context, body protocol.Payload) protocol.Payload {
	denied := session.Result{Code: "not_available"}
	if !p.pushEnabled || !body.Valid() || !p.wire.deviceOffer.SupportsExtension(body) {
		return denied
	}
	var err error
	switch v := body.(type) {
	case *protocol.PushRegister:
		err = p.db.PutPush(ctx, p.link, repo.PushSubscription{Platform: v.Platform, Token: v.Token, Approval: slices.Contains(v.Events, "approval"), Done: slices.Contains(v.Events, "done")})
	case *protocol.PushUnregister:
		err = p.db.RemovePush(ctx, p.link, v.Platform, v.Token)
	case *protocol.PushResolve:
		route, e := p.db.ResolvePushRoute(ctx, p.link, v.Route)
		if e != nil || !p.wire.offers[route.Agent].Has("controls", "agent.route") {
			return denied
		}
		return protocol.PushTarget{Agent: route.Agent, SessionID: route.SessionID}
	default:
		return denied
	}
	if err != nil {
		return denied
	}
	return session.Result{Accepted: true, Code: "ok"}
}

type wakePublisher struct {
	db               repo.Store
	gateway, webhook push.PushProvider
	observer         wakeObserver
	last             map[wakeKey]time.Time
}
type wakeKey struct {
	device string
	wakeEvent
}

func (p *wakePublisher) run(ctx context.Context, adapters agents.Registry) {
	timer := time.NewTicker(5 * time.Second)
	defer timer.Stop()
	for ctx.Err() == nil {
		p.sample(ctx, adapters, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}

func (p *wakePublisher) sample(ctx context.Context, adapters agents.Registry, now time.Time) {
	var devices []repo.PushSubscription
	if p.gateway != nil {
		var err error
		devices, err = p.db.ListPush(ctx)
		if err != nil && p.webhook == nil {
			return
		}
	}
	if len(devices) == 0 && p.webhook == nil {
		p.observer = wakeObserver{}
		p.last = nil
		return
	}
	scan, cancel := context.WithTimeout(ctx, 12*time.Second)
	events := p.observer.scan(scan, adapters, now)
	cancel()
	p.publish(ctx, events, devices, now)
}

// Coalesce repeats per recipient and task, never across two conversations.
// Send outside host polling, the mobile connection and SQLite transactions.
func (p *wakePublisher) publish(ctx context.Context, events []wakeEvent, devices []repo.PushSubscription, now time.Time) {
	if p.last == nil {
		p.last = make(map[wakeKey]time.Time)
	}
	for k, t := range p.last {
		if now.Sub(t) >= 5*time.Second {
			delete(p.last, k)
		}
	}
	var group sync.WaitGroup
	slots := make(chan struct{}, 8)
	queue := func(provider push.PushProvider, sub repo.PushSubscription, e wakeEvent) {
		key := wakeKey{sub.Link.DeviceID, e}
		if _, sent := p.last[key]; sent || provider == nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case slots <- struct{}{}:
		}
		p.last[key] = now
		group.Go(func() {
			defer func() { <-slots }()
			if err := p.deliver(ctx, provider, sub, e); err != nil && ctx.Err() == nil {
				// Transport errors may contain the complete endpoint or device token.
				slog.Warn("Could not send a Tapit wake")
			}
		})
	}
	for _, e := range events {
		if e.Agent == "" || e.SessionID == "" || e.Event != "approval" && e.Event != "done" {
			continue
		}
		queue(p.webhook, repo.PushSubscription{}, e)
		for _, sub := range devices {
			if sub.Link.DeviceID != "" && ((e.Event == "approval" && sub.Approval) || (e.Event == "done" && sub.Done)) {
				queue(p.gateway, sub, e)
			}
		}
	}
	group.Wait()
}

func (p *wakePublisher) deliver(ctx context.Context, provider push.PushProvider, sub repo.PushSubscription, e wakeEvent) error {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	wake := protocol.Wake{Event: e.Event, Route: hex.EncodeToString(nonce[:])}
	dst := push.Destination{Platform: sub.Platform, Token: sub.Token}
	if sub.Link.DeviceID != "" {
		// A preference update, token rotation or revocation while waiting for
		// a delivery slot must not grant a stale recipient a fresh route.
		current := false
		err := p.db.WithinTx(ctx, func(q repo.Repositories) error {
			devices, err := q.ListPush(ctx)
			if err != nil {
				return err
			}
			if !slices.Contains(devices, sub) {
				return nil
			}
			current = true
			return q.PutPushRoute(ctx, sub.Link, repo.PushRoute{Route: wake.Route, Agent: e.Agent, SessionID: e.SessionID, ExpiresAt: time.Now().Add(7 * 24 * time.Hour)})
		})
		if err != nil || !current {
			return err
		}
	}
	return provider.Send(ctx, dst, wake)
}
