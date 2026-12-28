package daemon

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"tapit/internal/push"
	"tapit/internal/storage"
	repo "tapit/internal/storage/repository"
	"tapit/protocol"
)

type wakeCapture struct {
	mu   sync.Mutex
	seen map[string][]protocol.Wake
}

func (c *wakeCapture) Send(_ context.Context, dst push.Destination, w protocol.Wake) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.seen == nil {
		c.seen = map[string][]protocol.Wake{}
	}
	c.seen[dst.Token] = append(c.seen[dst.Token], w)
	return nil
}

func TestWakeDeliveryScopes(t *testing.T) {
	ctx := t.Context()
	cfg := storage.Config{Driver: "sqlite"}
	cfg.SQLite.Path = ":memory:"
	db, err := storage.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	subs := []repo.PushSubscription{}
	for _, id := range []string{"a", "b", "c"} {
		l := repo.Link{DeviceID: id, Channel: strings.Repeat(id, 64), PeerPin: strings.Repeat("e"+id, 32), Relay: "127.0.0.1:7788"}
		must(db.CreateDevice(ctx, repo.Device{ID: id, Name: "test", CreatedAt: time.Now()}))
		must(db.CreateLink(ctx, l))
		sub := repo.PushSubscription{Link: l, Platform: "fcm", Token: "test-" + id, Approval: id != "b", Done: id != "a"}
		must(db.PutPush(ctx, l, sub))
		subs = append(subs, sub)
	}
	g, h := &wakeCapture{}, &wakeCapture{}
	p := wakePublisher{db: db, gateway: g, webhook: h}
	ts := time.Now()
	a := wakeEvent{"cc", "private-session", "approval"}
	b := wakeEvent{"agy", "private-session", "done"}
	p.publish(ctx, []wakeEvent{a, b, a}, subs, ts)
	p.publish(ctx, []wakeEvent{b, a}, subs, ts.Add(time.Second))
	if len(g.seen["test-a"]) != 1 || g.seen["test-a"][0].Event != "approval" || len(g.seen["test-b"]) != 1 || g.seen["test-b"][0].Event != "done" || len(g.seen["test-c"]) != 2 || len(h.seen[""]) != 2 {
		t.Fatal("duplicate or cross-preference delivery")
	}
	routes := map[string]bool{}
	for _, sub := range subs {
		for _, w := range g.seen[sub.Token] {
			if !w.Valid() || routes[w.Route] {
				t.Fatal("invalid or reused wake handle")
			}
			routes[w.Route] = true
			r, e := db.ResolvePushRoute(ctx, sub.Link, w.Route)
			must(e)
			if r.SessionID != "private-session" || (r.Agent == "cc") != (w.Event == "approval") {
				t.Fatal("incorrect private target")
			}
			for _, other := range subs {
				if other != sub {
					if _, e = db.ResolvePushRoute(ctx, other.Link, w.Route); e == nil {
						t.Fatal("other device resolved a wake")
					}
				}
			}
		}
	}
	for _, w := range h.seen[""] {
		if !w.Valid() || routes[w.Route] {
			t.Fatal("webhook reused private route")
		}
	}
	// Revocation and preference changes between observation and delivery.
	must(db.RevokeDevice(ctx, subs[0].Link.DeviceID, time.Now()))
	changed := subs[2]
	changed.Approval = false
	must(db.PutPush(ctx, changed.Link, changed))
	p.publish(ctx, []wakeEvent{a, b}, subs, ts.Add(time.Minute))
	if len(g.seen["test-a"]) != 1 || len(g.seen["test-b"]) != 2 || len(g.seen["test-c"]) != 2 {
		t.Fatal("stale recipient")
	}
}
