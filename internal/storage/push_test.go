package storage_test

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	r "tapit/internal/storage/repository"
)

func pushLink(t *testing.T, db r.Store, id string) r.Link {
	t.Helper()
	l := r.Link{DeviceID: id, PeerPin: strings.Repeat(id, 64), Channel: strings.Repeat("1"+id, 32), Relay: "127.0.0.1:7788"}
	must(t, db.CreateDevice(t.Context(), r.Device{ID: id, Name: "test", CreatedAt: now}))
	must(t, db.CreateLink(t.Context(), l))
	return l
}

func pushRoute(id string) r.PushRoute {
	return r.PushRoute{Route: strings.Repeat(id, 32), Agent: "cc", SessionID: "local_" + id,
		ExpiresAt: time.Now().UTC().Truncate(time.Millisecond).Add(time.Hour)}
}

func checkPush(t *testing.T, db r.Push, expected ...r.PushSubscription) {
	t.Helper()
	got, err := db.ListPush(t.Context())
	must(t, err)
	if !slices.Equal(got, expected) {
		t.Fatal("wrong push registrations")
	}
}

func checkRoute(t *testing.T, db r.Push, l r.Link, route r.PushRoute, exists bool) {
	t.Helper()
	got, err := db.ResolvePushRoute(t.Context(), l, route.Route)
	if exists {
		must(t, err)
		if got != route {
			t.Fatal("route was redirected")
		}
	} else if !errors.Is(err, r.ErrNotFound) || got != (r.PushRoute{}) {
		t.Fatal("unexpected route", err)
	}
}

func TestPushReopenRotationAndUnregister(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "push.db")
	db := open(t, path)
	a, b := pushLink(t, db, "a"), pushLink(t, db, "b")
	first := r.PushSubscription{Platform: "fcm", Token: "test:token_A", Approval: true}
	second := r.PushSubscription{Link: b, Platform: "apns", Token: "abcd", Done: true}
	must(t, db.PutPush(ctx, a, first))
	first.Link = a
	must(t, db.PutPush(ctx, b, second))
	ra, rb := pushRoute("a"), pushRoute("b")
	must(t, db.PutPushRoute(ctx, a, ra))
	must(t, db.PutPushRoute(ctx, b, rb))
	must(t, db.Close())
	db = open(t, path)
	checkPush(t, db, first, second)
	checkRoute(t, db, a, ra, true)
	checkRoute(t, db, b, ra, false)
	checkRoute(t, db, a, rb, false)
	must(t, db.PutPush(ctx, a, first))
	checkRoute(t, db, a, ra, true)

	next := r.PushSubscription{Link: a, Platform: "fcm", Token: "abcd", Done: true}
	must(t, db.PutPush(ctx, a, next))
	newRoute := pushRoute("c")
	must(t, db.PutPushRoute(ctx, a, newRoute))
	must(t, db.RemovePush(ctx, a, first.Platform, first.Token))
	must(t, db.RemovePush(ctx, a, second.Platform, second.Token))
	checkPush(t, db, next, second)
	checkRoute(t, db, a, newRoute, true)
	must(t, db.RemovePush(ctx, a, next.Platform, next.Token))
	must(t, db.RemovePush(ctx, a, next.Platform, next.Token))
	checkPush(t, db, second)
	checkRoute(t, db, b, rb, true)
	must(t, db.PutPush(ctx, a, next))
	checkRoute(t, db, a, newRoute, false)
	checkRoute(t, db, a, ra, false)
}

func TestPushBindingAndCollisions(t *testing.T) {
	ctx := t.Context()
	db := open(t, ":memory:")
	a, b := pushLink(t, db, "a"), pushLink(t, db, "b")
	sub := r.PushSubscription{Platform: "fcm", Token: "sample", Approval: true, Done: true}
	ra := pushRoute("a")
	if !errors.Is(db.PutPushRoute(ctx, a, ra), r.ErrConflict) {
		t.Fatal("stored a wake before registration")
	}
	must(t, db.PutPush(ctx, a, sub))
	must(t, db.PutPushRoute(ctx, a, ra))
	for _, mutate := range []func(*r.Link){
		func(l *r.Link) { l.DeviceID = b.DeviceID },
		func(l *r.Link) { l.PeerPin = b.PeerPin },
		func(l *r.Link) { l.Channel = b.Channel },
		func(l *r.Link) { l.Relay = "127.0.0.1:9999" },
	} {
		stale := a
		mutate(&stale)
		if db.PutPush(ctx, stale, sub) == nil || db.RemovePush(ctx, stale, sub.Platform, sub.Token) == nil ||
			db.PutPushRoute(ctx, stale, pushRoute("c")) == nil {
			t.Fatal("accepted mismatched link")
		}
		checkRoute(t, db, stale, ra, false)
	}
	must(t, db.PutPush(ctx, b, sub))
	sub.Link = a
	if db.PutPush(ctx, b, sub) == nil {
		t.Fatal("accepted ambiguous registration")
	}
	collision := ra
	collision.SessionID = "different"
	for _, l := range []r.Link{a, b} {
		if !errors.Is(db.PutPushRoute(ctx, l, collision), r.ErrConflict) {
			t.Fatal("rebound wake")
		}
	}
	checkRoute(t, db, a, ra, true)
	checkRoute(t, db, b, ra, false)
}

func TestPushRejectsInvalidData(t *testing.T) {
	ctx := t.Context()
	db := open(t, ":memory:")
	l := pushLink(t, db, "a")
	for _, bad := range []r.PushSubscription{
		{Platform: "webhook", Token: "token", Done: true},
		{Platform: "fcm", Token: "token"},
		{Platform: "fcm", Token: "", Approval: true},
		{Platform: "fcm", Token: strings.Repeat("x", 4097), Approval: true},
		{Platform: "fcm", Token: "private\ntext", Done: true},
		{Platform: "fcm", Token: "https://example.invalid", Done: true},
		{Platform: "apns", Token: "not-hex", Done: true},
	} {
		if !errors.Is(db.PutPush(ctx, l, bad), r.ErrInvalid) {
			t.Fatal("invalid registration")
		}
	}
	checkPush(t, db)
	must(t, db.PutPush(ctx, l, r.PushSubscription{Platform: "fcm", Token: "token", Done: true}))
	for _, mutate := range []func(*r.PushRoute){
		func(v *r.PushRoute) { v.Route = "abc" },
		func(v *r.PushRoute) { v.Route = strings.Repeat("F", 32) },
		func(v *r.PushRoute) { v.Route = strings.Repeat("g", 32) },
		func(v *r.PushRoute) { v.SessionID = v.Route },
		func(v *r.PushRoute) { v.SessionID = "private\ntext" },
		func(v *r.PushRoute) { v.SessionID = "https://example.invalid" },
		func(v *r.PushRoute) { v.Agent = "" },
		func(v *r.PushRoute) { v.Agent = strings.Repeat("a", 129) },
		func(v *r.PushRoute) { v.ExpiresAt = now },
	} {
		v := pushRoute("a")
		mutate(&v)
		if !errors.Is(db.PutPushRoute(ctx, l, v), r.ErrInvalid) {
			t.Fatal("invalid wake")
		}
	}
}

func TestPushMigrationAndPurge(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "upgrade.db")
	raw, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)")
	must(t, err)
	defer raw.Close()
	provider, err := goose.NewProvider(goose.DialectSQLite3, raw, os.DirFS("sqlite/migrations"), goose.WithDisableGlobalRegistry(true))
	must(t, err)
	_, err = provider.UpTo(ctx, 1)
	must(t, err)
	a := r.Link{DeviceID: "a", PeerPin: strings.Repeat("a", 64), Channel: strings.Repeat("1", 64), Relay: "127.0.0.1:7788"}
	_, err = raw.Exec("INSERT INTO devices(id,name,created_at) VALUES(?,?,?)", a.DeviceID, "old", now.UnixMilli())
	must(t, err)
	_, err = raw.Exec("INSERT INTO device_links VALUES(?,?,?,?)", a.DeviceID, a.PeerPin, a.Channel, a.Relay)
	must(t, err)
	_, err = raw.Exec("INSERT INTO agent_commands VALUES('a','old',1)")
	must(t, err)
	db := open(t, path)
	must(t, db.CheckLink(ctx, a))
	if !errors.Is(db.ClaimCommand(ctx, a, "old"), r.ErrConflict) {
		t.Fatal("lost replay protection")
	}
	checkPush(t, db)
	b := pushLink(t, db, "b")
	for _, link := range []r.Link{a, b} {
		must(t, db.PutPush(ctx, link, r.PushSubscription{Platform: "fcm", Token: "token", Done: true}))
		must(t, db.PutPushRoute(ctx, link, pushRoute(link.DeviceID)))
	}
	rollback := errors.New("rollback")
	err = db.WithinTx(ctx, func(tx r.Repositories) error {
		if err := tx.RevokeDevice(ctx, a.DeviceID, now); err != nil {
			return err
		}
		if err := tx.RemovePush(ctx, b, "fcm", "token"); err != nil {
			return err
		}
		checkPush(t, tx)
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	checkCounts := func(want int) {
		t.Helper()
		var subs, routes int
		must(t, raw.QueryRow("SELECT (SELECT count(*) FROM push_subscriptions),(SELECT count(*) FROM push_routes)").Scan(&subs, &routes))
		if subs != want || routes != want {
			t.Fatalf("expected %d pairs, got %d subscriptions and %d routes", want, subs, routes)
		}
	}
	checkCounts(2)
	must(t, db.RevokeDevice(ctx, a.DeviceID, now))
	checkCounts(1)
	if db.PutPush(ctx, a, r.PushSubscription{Platform: "fcm", Token: "token", Done: true}) == nil ||
		db.PutPushRoute(ctx, a, pushRoute("d")) == nil {
		t.Fatal("registered a revoked device")
	}
	_, err = raw.Exec("DELETE FROM device_links WHERE device_id=?", b.DeviceID)
	must(t, err)
	checkCounts(0)
}

func TestPushExpiry(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "expiry.db")
	db := open(t, path)
	l := pushLink(t, db, "a")
	must(t, db.PutPush(ctx, l, r.PushSubscription{Platform: "fcm", Token: "token", Approval: true}))
	raw, err := sql.Open("sqlite", path)
	must(t, err)
	defer raw.Close()
	// Age rows deterministically. Expiry must hold even before physical cleanup.
	age := func(v r.PushRoute) {
		t.Helper()
		_, err := raw.Exec("UPDATE push_routes SET expires_at=1 WHERE route=?", v.Route)
		must(t, err)
		checkRoute(t, db, l, v, false)
	}
	checkCount := func(want int) {
		t.Helper()
		var count int
		must(t, raw.QueryRow("SELECT count(*) FROM push_routes").Scan(&count))
		if count != want {
			t.Fatalf("expected %d routes, got %d", want, count)
		}
	}
	one, two := pushRoute("1"), pushRoute("2")
	must(t, db.PutPushRoute(ctx, l, one))
	age(one)
	checkCount(1)
	must(t, db.PutPushRoute(ctx, l, two))
	checkCount(1)
	checkRoute(t, db, l, two, true)
	age(two)
	must(t, db.Close())
	db = open(t, path)
	checkCount(0)
	checkRoute(t, db, l, two, false)
}

func TestPushConcurrentRevocation(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "race.db")
	a, b := open(t, path), open(t, path)
	l := pushLink(t, a, "a")
	sub := r.PushSubscription{Platform: "fcm", Token: "token", Done: true}
	must(t, a.PutPush(ctx, l, sub))
	route := pushRoute("d")
	gate, results := make(chan struct{}), make(chan error, 2)
	go func() { <-gate; results <- a.PutPush(ctx, l, sub) }()
	go func() { <-gate; results <- a.PutPushRoute(ctx, l, route) }()
	close(gate)
	must(t, b.RevokeDevice(ctx, l.DeviceID, now))
	for range 2 {
		if err := <-results; err != nil && !errors.Is(err, r.ErrConflict) {
			t.Fatal(err)
		}
	}
	checkPush(t, a)
	checkRoute(t, a, l, route, false)
}
