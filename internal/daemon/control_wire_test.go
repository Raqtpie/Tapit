package daemon

import (
	"context"
	"crypto/tls"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tapit/internal/agents"
	"tapit/internal/security"
	repo "tapit/internal/storage/repository"
	"tapit/protocol"
	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

type controlRuntime struct {
	agents.Runtime
	name          string
	starts, sends atomic.Int32
}

func (*controlRuntime) Close() error { return nil }
func (a *controlRuntime) Capabilities() []string {
	caps := []string{"session.read", "session.list", "approval.decision"}
	if a.name == "codex" {
		caps = append(caps, "approval.network", "session.start", "message.send")
	}
	return caps
}
func (a *controlRuntime) Read(_ context.Context, q session.Read) (protocol.Payload, error) {
	if q.IncludeNetwork {
		return approval.Request{
			Ref:         approval.Ref{ApprovalID: "a", SessionID: q.SessionID, InstanceID: "i", TurnID: "t", CallID: "c"},
			HostManaged: true,
			Details:     &approval.Details{Operation: "network", Target: "host.test", TargetKind: "host", NetworkProtocol: "https", Negative: "decline"},
		}, nil
	}
	return message.Delta{SessionID: q.SessionID, TurnID: "t", State: "running", Text: a.name}, nil
}
func (a *controlRuntime) List(_ context.Context, q session.List) (session.Snapshot, error) {
	return session.Snapshot{Agent: a.name, Sessions: []session.Info{{ID: "s", Activity: session.Pending}}}, nil
}
func (a *controlRuntime) Start(_ context.Context, q session.Start) (session.Info, error) {
	a.starts.Add(1)
	s := session.Info{ID: "new", Project: q.Project}
	if q.Text == "oversize" {
		s.Title = strings.Repeat("x", protocol.MaxBytes)
	}
	return s, nil
}
func (a *controlRuntime) Send(context.Context, message.Send) error {
	a.sends.Add(1)
	return nil
}

func controlRPC(t *testing.T, c *tls.Conn, id, agent string, body protocol.Payload) protocol.Payload {
	t.Helper()
	data, err := (protocol.Frame{ID: id, Agent: agent, Body: body}).Encode()
	if err != nil {
		t.Fatal(id, err)
	}
	if err = security.Write(c, data); err != nil {
		t.Fatal(id, err)
	}
	out, err := security.Read(c)
	if err != nil {
		t.Fatal(id, err)
	}
	r, err := protocol.Decode(out)
	if err != nil || r.ReplyTo != id || r.Agent != "" {
		t.Fatal("wrong control response", id, err)
	}
	return r.Body
}

func TestControlPerPhoneAndPerAgent(t *testing.T) {
	codex, cc := &controlRuntime{name: "codex"}, &controlRuntime{name: "cc"}
	reg := agents.Registry{prepareAdapter{name: "codex", runtime: codex}, prepareAdapter{name: "cc", runtime: cc}}
	connect := func(id string) *tls.Conn {
		db := replyStore{&stopStore{seen: map[string]bool{}}}
		c, _ := pipeControl(t, t.Context(), id, db, reg)
		return c
	}
	a, b := connect("a"), connect("b")
	full := protocol.ClientOffer()
	limited := protocol.Offer{Controls: protocol.Group{Version: 1, Features: []string{"agent.route", "session.read", "session.list"}}}
	hello := func(c *tls.Conn, id string, o protocol.Offer) *protocol.DeviceSnapshot {
		return controlRPC(t, c, "hello", "", protocol.DeviceHello{DeviceID: id, Offer: o}).(*protocol.DeviceSnapshot)
	}
	fa, fb := hello(a, "a", full), hello(b, "b", limited)
	if len(fa.Agents) != 2 || len(fb.Agents) != 2 || !fa.Agents[0].Offer.Has("approvals", "network") ||
		fa.Agents[1].Offer.Has("approvals", "network") || fb.Agents[0].Offer.Has("approvals", "network") {
		t.Fatal("intersection crossed devices or agents")
	}
	// Both names deliberately use an ID starting with a CC-looking prefix.
	read := protocol.SessionRead{SessionID: "local_s", Step: -1}
	for _, tc := range []struct {
		c    *tls.Conn
		name string
		card bool
	}{{a, "codex", true}, {a, "cc", false}, {b, "codex", false}, {a, "codex", true}} {
		r := controlRPC(t, tc.c, "read", tc.name, read).(*protocol.ReadResult)
		if r.SessionID() != read.SessionID || tc.card && (r.Approval == nil || r.Approval.Operation != "network") ||
			!tc.card && (r.Delta == nil || r.Delta.Text != tc.name) {
			t.Fatal("wrong per-device read", r)
		}
	}
	for _, c := range []*tls.Conn{a, b} {
		r := controlRPC(t, c, "list", "", protocol.SessionList{Agent: "cc"}).(*session.Snapshot)
		if r.Agent != "cc" || (r.Summary != nil) != (c == a) {
			t.Fatal("unexpected projection", r)
		}
	}
	send := message.Send{SessionID: "local_s", Text: "synthetic"}
	for _, tc := range []struct {
		c    *tls.Conn
		name string
	}{{a, ""}, {a, "unknown"}, {a, "cc"}, {b, "codex"}} {
		if got := controlRPC(t, tc.c, "once", tc.name, send).(*session.Result); got.Accepted || got.Code != "not_available" {
			t.Fatal("unnegotiated action", got)
		}
	}
	if !controlRPC(t, a, "once", "codex", send).(*session.Result).Accepted ||
		controlRPC(t, a, "once", "codex", send).(*session.Result).Code != "duplicate_or_revoked" ||
		codex.sends.Load() != 1 || cc.sends.Load() != 0 {
		t.Fatal("duplicate or misrouted send")
	}
	start := session.Start{Agent: "codex", Project: "p", Text: "oversize"}
	for _, code := range []string{"creation_not_confirmed", "duplicate_or_revoked"} {
		if got := controlRPC(t, a, "create", "", start).(*session.Result); got.Code != code {
			t.Fatal("wrong receipt", got)
		}
	}
	if codex.starts.Load() != 1 || cc.starts.Load() != 0 {
		t.Fatal("retried start")
	}
	hello(a, "a", limited)
	if got := controlRPC(t, a, "new", "", start).(*session.Result); got.Code != "not_available" || codex.starts.Load() != 1 {
		t.Fatal("hello retained stale grants")
	}
	noRoute := protocol.Offer{Controls: protocol.Group{Version: 1, Features: []string{"message.send"}}}
	hello(b, "b", noRoute)
	if got := controlRPC(t, b, "route", "codex", send).(*session.Result); got.Code != "not_available" || codex.sends.Load() != 1 {
		t.Fatal("route not negotiated")
	}
}

func TestControlRejectsWrongIdentityOrDirection(t *testing.T) {
	encode := func(q protocol.Frame) []byte {
		t.Helper()
		raw, err := q.Encode()
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	hello := protocol.DeviceHello{DeviceID: "phone", Offer: protocol.ClientOffer()}
	other := hello
	other.DeviceID = "other"
	for _, tc := range []struct {
		name string
		raw  []byte
	}{
		{"wrong-device", encode(protocol.Frame{ID: "hello", Body: other})},
		{"response", encode(protocol.Frame{ID: "hello", ReplyTo: "other", Body: hello})},
		{"missing-hello", encode(protocol.Frame{ID: "send", Agent: "codex", Body: message.Send{SessionID: "s", Text: "synthetic"}})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := replyStore{&stopStore{seen: map[string]bool{}}}
			c, done := pipeControl(t, t.Context(), "phone", db, nil)
			if err := security.Write(c, tc.raw); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if err == nil || len(db.seen) > 0 {
					t.Fatal("bad request accepted")
				}
			case <-time.After(time.Second):
				t.Fatal("accepted an unbound request")
			}
		})
	}
}

type revocableControlStore struct {
	replyStore
	removed atomic.Bool
}

func (s *revocableControlStore) CheckLink(context.Context, repo.Link) error {
	if s.removed.Load() {
		return repo.ErrNotFound
	}
	return nil
}

func TestControlRevocationPrecedesCommand(t *testing.T) {
	h := &controlRuntime{name: "codex"}
	db := &revocableControlStore{replyStore: replyStore{&stopStore{seen: map[string]bool{}}}}
	reg := agents.Registry{prepareAdapter{name: "codex", runtime: h}}
	c, done := pipeControl(t, t.Context(), "phone", db, reg)
	hello := protocol.DeviceHello{DeviceID: "phone", Offer: protocol.ClientOffer()}
	if _, ok := controlRPC(t, c, "hello", "", hello).(*protocol.DeviceSnapshot); !ok {
		t.Fatal("not negotiated")
	}
	db.removed.Store(true)
	b, err := (protocol.Frame{ID: "send", Agent: "codex", Body: message.Send{SessionID: "s", Text: "synthetic"}}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	if err = security.Write(c, b); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != repo.ErrNotFound || len(db.seen) != 0 || h.sends.Load() != 0 {
			t.Fatal("revoked command reached the registry or host", err)
		}
	case <-time.After(time.Second):
		t.Fatal("kept revoked stream open")
	}
}
