package storage_test

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	r "tapit/internal/storage/repository"
)

func TestCommandReplayAndRevocation(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "local.db")
	db := open(t, path)
	l := r.Link{DeviceID: "test", PeerPin: strings.Repeat("1", 64), Channel: strings.Repeat("a", 64), Relay: "127.0.0.1:7788"}
	must(t, db.CreateDevice(ctx, r.Device{ID: l.DeviceID, Name: "fake", CreatedAt: now}))
	must(t, db.CreateLink(ctx, l))
	must(t, db.ClaimCommand(ctx, l, "request"))
	must(t, db.Close())
	second := open(t, path)
	if !errors.Is(second.ClaimCommand(ctx, l, "request"), r.ErrConflict) {
		t.Fatal("duplicate accepted after restart")
	}
	stale := l
	stale.PeerPin = strings.Repeat("2", 64)
	if !errors.Is(second.ClaimCommand(ctx, stale, "mismatch"), r.ErrConflict) {
		t.Fatal("wrong key accepted")
	}
	must(t, second.RevokeDevice(ctx, l.DeviceID, now))
	if !errors.Is(second.ClaimCommand(ctx, l, "different"), r.ErrConflict) {
		t.Fatal("revoked command accepted")
	}
}

func TestLinkDestinationSurvivesReopen(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "relay.db")
	db := open(t, path)
	cloud := r.Link{DeviceID: "cloud", PeerPin: strings.Repeat("1", 64), Channel: strings.Repeat("a", 64), Relay: "wss://relay.example/lab/v1/relay"}
	loopback := r.Link{DeviceID: "loopback", PeerPin: strings.Repeat("2", 64), Channel: strings.Repeat("b", 64), Relay: "127.0.0.1:7788"}
	for _, l := range []r.Link{loopback, cloud} {
		must(t, db.CreateDevice(ctx, r.Device{ID: l.DeviceID, Name: l.DeviceID, CreatedAt: now}))
		must(t, db.CreateLink(ctx, l))
	}
	must(t, db.Close())
	db = open(t, path)
	links, err := db.ActiveLinks(ctx)
	must(t, err)
	if len(links) != 2 {
		t.Fatal("missing links")
	}
	expected := map[string]r.Link{cloud.DeviceID: cloud, loopback.DeviceID: loopback}
	for _, got := range links {
		if got != expected[got.DeviceID] {
			t.Fatal("wrong device relay", got.DeviceID)
		}
		must(t, db.CheckLink(ctx, got))
		stale := got
		stale.Relay = "wss://different.example"
		if db.CheckLink(ctx, stale) == nil || !errors.Is(db.ClaimCommand(ctx, stale, "stale"), r.ErrConflict) {
			t.Fatal("accepted wrong relay")
		}
		must(t, db.ClaimCommand(ctx, got, "owned"))
	}
	must(t, db.RevokeDevice(ctx, cloud.DeviceID, now))
	links, err = db.ActiveLinks(ctx)
	must(t, err)
	if len(links) != 1 || links[0] != loopback {
		t.Fatal("revocation affected other device")
	}
}
