package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"tapit/internal/agents"
	"tapit/internal/daemon"
	"tapit/internal/pairing"
	"tapit/internal/security"
	"tapit/internal/server"
	repo "tapit/internal/storage/repository"
	"tapit/internal/storage/sqlite"
	"tapit/internal/transport/relay"
	"tapit/protocol"
	"tapit/protocol/approval"
	"tapit/protocol/session"
)

type pushAdapter struct {
	agents.Scaffold
	agents.Runtime
	baseline chan struct{}
	pending  atomic.Bool
}

func (a *pushAdapter) Open(context.Context) (agents.Runtime, error) { return a, nil }
func (a *pushAdapter) Close() error                                 { return nil }
func (a *pushAdapter) Capabilities() []string {
	return []string{"session.list", "session.read", "approval.decision"}
}

func (a *pushAdapter) List(_ context.Context, q session.List) (session.Snapshot, error) {
	row := session.Info{ID: "private-session", Project: "private-project", Title: "Private conversation", Activity: session.Running}
	if a.pending.Load() {
		row.Activity = session.Pending
	} else {
		select {
		case a.baseline <- struct{}{}:
		default:
		}
	}
	return session.Snapshot{Agent: q.Agent, Sessions: []session.Info{row}}, nil
}

func (a *pushAdapter) Read(_ context.Context, q session.Read) (protocol.Payload, error) {
	if !a.pending.Load() || q.SessionID != "private-session" {
		return nil, agents.ErrApprovalUnavailable
	}
	return approval.Request{
		Ref: approval.Ref{SessionID: q.SessionID, TurnID: "private-turn", ApprovalID: "private-approval",
			InstanceID: "private-instance", CallID: "private-call"},
		HostManaged: true,
		Details: &approval.Details{Operation: "create", TargetKind: "file", Target: "private.txt",
			Content: "confidential file contents", Negative: "decline"},
	}, nil
}

func TestPushOfflineApprovalAndReconnect(t *testing.T) {
	const bearer = "0123456789abcdef0123456789abcdef"
	const token = "synthetic-device"
	deliveries := make(chan []byte, 1)
	var expectWake atomic.Bool
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !expectWake.Swap(false) {
			t.Error("premature or duplicate wake")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.Method != http.MethodPost || r.RequestURI != "/v1/push" ||
			r.Header.Get("Authorization") != "Bearer "+bearer || r.Header.Get("Content-Type") != "application/json" {
			t.Error("unexpected gateway request")
		}
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		deliveries <- data
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(gateway.Close)
	t.Setenv("TAPIT_PUSH_GATEWAY_URL", gateway.URL+"/v1/push")
	t.Setenv("TAPIT_PUSH_GATEWAY_TOKEN", bearer)
	t.Setenv("TAPIT_PUSH_WEBHOOK_URL", "")
	t.Setenv("TAPIT_PUSH_WEBHOOK_TYPE", "")

	// Keep the relay and phone binding across a full daemon and SQLite restart.
	hub := server.New()
	srv := httptest.NewServer(hub.Handler())
	t.Cleanup(func() { hub.Close(); srv.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	path := filepath.Join(t.TempDir(), "push.db")
	openDB := func() repo.Store {
		t.Helper()
		db, err := sqlite.Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
	db := openDB()
	host, err := security.Identity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	offer, err := pairing.New(host, srv.Listener.Addr().String(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	paired := make(chan error, 1)
	go func() { _, e := offer.Run(ctx, host, db); paired <- e }()
	b, err := pair(offer.URI(), "push-test")
	if err != nil {
		t.Fatal(err)
	}
	if err := <-paired; err != nil {
		t.Fatal(err)
	}
	start := func(db repo.Store, a *pushAdapter) func() {
		run, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			daemon.Manage(run, db, host, relay.Client{}, agents.Registry{a})
		}()
		shutdown := func() { stop(); <-done }
		t.Cleanup(shutdown)
		return shutdown
	}
	connect := func() *link {
		t.Helper()
		l, snap, err := b.connect()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(l.close)
		if !slices.Equal(snap.Push, []string{"apns", "fcm"}) {
			t.Fatalf("negotiated device push features: %v", snap.Push)
		}
		return l
	}
	send := func(l *link, id, agent string, p protocol.Payload) protocol.Payload {
		t.Helper()
		r, err := l.exchange(protocol.Frame{ID: id, Agent: agent, Body: p})
		if err != nil {
			t.Fatal(id, err)
		}
		return r.Body
	}

	agent := agents.Scaffold{ID: "sample"}
	shutdown := start(db, &pushAdapter{Scaffold: agent})
	phone := connect()
	register := &protocol.PushRegister{Platform: "fcm", Token: token, Events: []string{"approval"}}
	if r, ok := send(phone, "register", "", register).(*session.Result); !ok || !r.Accepted {
		t.Fatal("registration failed")
	}
	subs, err := db.ListPush(ctx)
	if err != nil || len(subs) != 1 || subs[0].Link.DeviceID != b.Device || subs[0].Link.Channel != b.Channel ||
		subs[0].Platform != "fcm" || subs[0].Token != token || !subs[0].Approval || subs[0].Done {
		t.Fatal("subscription not bound to the paired phone and its preferences", err)
	}
	phone.close()
	shutdown()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// The first scan is a baseline. Only raise the approval on the next
	// scan, with the phone disconnected and no foreground session reads.
	db = openDB()
	a := &pushAdapter{Scaffold: agent, baseline: make(chan struct{}, 1)}
	start(db, a)
	select {
	case <-a.baseline:
		expectWake.Store(true)
		a.pending.Store(true)
	case <-ctx.Done():
		t.Fatal("no background scan after restart")
	}
	var raw []byte
	select {
	case raw = <-deliveries:
	case <-ctx.Done():
		t.Fatal("no offline approval wake")
	}
	var envelope struct{ Wake protocol.Wake }
	if err := json.Unmarshal(raw, &envelope); err != nil || !envelope.Wake.Valid() {
		t.Fatal("invalid anonymous wake", err)
	}
	route := envelope.Wake.Route
	want := `{"platform":"fcm","token":"` + token + `","wake":{"event":"approval","route":"` + route + `"}}`
	if string(raw) != want {
		t.Fatal("gateway must receive only the destination, event and opaque route")
	}

	resumed := connect()
	resolve := &protocol.PushResolve{Route: route}
	target, ok := send(resumed, "resolve", "", resolve).(*protocol.PushTarget)
	if !ok || target.Agent != agent.ID || target.SessionID != "private-session" {
		t.Fatal("wake did not resolve to the original conversation")
	}
	read := &protocol.SessionRead{SessionID: target.SessionID, Step: -1}
	card, ok := send(resumed, "read", target.Agent, read).(*approval.Request)
	if !ok || card.ApprovalID != "private-approval" || card.Details == nil || card.Details.Content != "confidential file contents" {
		t.Fatal("private approval unavailable on the authenticated link")
	}
	unregister := &protocol.PushUnregister{Platform: "fcm", Token: token}
	if r, ok := send(resumed, "unregister", "", unregister).(*session.Result); !ok || !r.Accepted {
		t.Fatal("unregister failed")
	}
	if subs, err := db.ListPush(ctx); err != nil || len(subs) != 0 {
		t.Fatal("subscription persisted after unregister", err)
	}
	if r, ok := send(resumed, "stale", "", resolve).(*session.Result); !ok || r.Accepted || r.Code != "not_available" {
		t.Fatal("unregistered phone could still resolve an old wake")
	}
}
