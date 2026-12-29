package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"tapit/internal/agents"
	"tapit/internal/daemon"
	"tapit/internal/pairing"
	"tapit/internal/security"
	"tapit/internal/transport/relay"
	"tapit/protocol"
	"tapit/protocol/approval"
	"tapit/protocol/device"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

// Exercise the real daemon and protocol. The test double ends at the agent
// boundary, so the Android lab cannot accidentally use a different wire format.
type labAdapter struct {
	agents.Scaffold
	data demo
}

func (a labAdapter) Open(context.Context) (agents.Runtime, error) { return a, nil }
func (a labAdapter) Close() error                                 { return nil }
func (a labAdapter) Capabilities() []string {
	snapshot := a.data.reply(&device.Hello{}).(device.Snapshot)
	for _, agent := range snapshot.Agents {
		if agent.Name == a.ID {
			return agent.Capabilities
		}
	}
	return nil
}

var errLab = errors.New("unexpected lab operation")

func (a labAdapter) List(_ context.Context, q session.List) (session.Snapshot, error) {
	s, ok := a.data.reply(&q).(session.Snapshot)
	if !ok {
		return s, errLab
	}
	return s, nil
}
func (a labAdapter) History(_ context.Context, q session.History) (session.Page, error) {
	s, ok := a.data.reply(&q).(session.Page)
	if !ok {
		return s, errLab
	}
	return s, nil
}
func (a labAdapter) Start(_ context.Context, q session.Start) (session.Info, error) {
	s, ok := a.data.reply(&q).(session.Snapshot)
	if !ok || len(s.Sessions) != 1 {
		return session.Info{}, errLab
	}
	return s.Sessions[0], nil
}
func (a labAdapter) Read(_ context.Context, q session.Read) (protocol.Payload, error) {
	return a.data.reply(&q), nil
}
func (a labAdapter) submit(q protocol.Payload) error {
	if r, ok := a.data.reply(q).(session.Result); ok && r.Accepted {
		return nil
	}
	return errLab
}
func (a labAdapter) Stop(_ context.Context, q session.Stop) error         { return a.submit(&q) }
func (a labAdapter) Send(_ context.Context, q message.Send) error         { return a.submit(&q) }
func (a labAdapter) Decide(_ context.Context, q approval.Decision) error  { return a.submit(&q) }
func (a labAdapter) Continue(_ context.Context, q session.Continue) error { return a.submit(&q) }
func labAgents() agents.Registry {
	d := fixtures()
	reg := agents.Registry{}
	for _, name := range []string{"codex", "cc", "agy"} {
		reg = append(reg, labAdapter{Scaffold: agents.Scaffold{ID: name}, data: d})
	}
	return reg
}

func TestControlWireMobileRoundTrip(t *testing.T) {
	addr, db := local(t)
	host, err := security.Identity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	offer, err := pairing.New(host, addr, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, e := offer.Run(ctx, host, db); done <- e }()
	b, err := pair(offer.URI(), "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	go func() { daemon.Manage(ctx, db, host, relay.Client{}, labAgents()); done <- nil }()
	defer func() { cancel(); <-done }()
	l, snap, err := b.connect()
	if err != nil {
		t.Fatal(err)
	}
	defer l.close()
	if len(snap.Agents) != 3 || l.conn.ConnectionState().NegotiatedProtocol != security.ControlALPN {
		t.Fatal("missing negotiated capabilities")
	}
	send := func(id, agent string, p protocol.Payload) protocol.Payload {
		t.Helper()
		res, e := l.exchange(protocol.Frame{ID: id, Agent: agent, Body: p})
		if e != nil || res.ReplyTo != id {
			t.Fatal(id, e)
		}
		return res.Body
	}
	refreshed, ok := send("refresh", "", &protocol.DeviceHello{DeviceID: b.Device}).(*device.Snapshot)
	if !ok || len(refreshed.Agents) != 3 || !l.wire.agents["cc"].Has("controls", "session.read") {
		t.Fatal("heartbeat lost negotiated capabilities")
	}
	for _, name := range []string{"cc", "agy", "codex"} {
		s, ok := send(name, "", &protocol.SessionList{Agent: name}).(*session.Snapshot)
		if !ok || len(s.Sessions) < 1 {
			t.Fatalf("missing %s catalog", name)
		}
	}
	read := &protocol.SessionRead{SessionID: "local_beta", Step: -1}
	card, ok := send("read", "cc", read).(*approval.Request)
	if !ok || card.Details == nil || card.Details.Target != "report.md" {
		t.Fatal("bad structured approval")
	}
	q := protocol.ApprovalDecision(approval.Decision{Ref: card.Ref, Choice: "deny"})
	if r := send("decision", "cc", &q).(*session.Result); !r.Accepted {
		t.Error(r.Code)
	}
	if r := send("decision", "cc", &q).(*session.Result); r.Accepted {
		t.Fatal("duplicate accepted")
	}
	if _, ok := send("again", "cc", read).(*message.Delta); !ok {
		t.Fatal("card did not clear")
	}
	if _, ok := send("history", "cc", &protocol.SessionHistory{SessionID: "local_beta", Limit: 20}).(*session.Page); !ok {
		t.Fatal("missing history")
	}
	if _, ok := send("new", "", &session.Start{Agent: "agy", Project: "orbit", Text: "fixture"}).(*session.Snapshot); !ok {
		t.Fatal("creation not confirmed")
	}
	if exchangeBudget(&session.Start{Agent: "agy"}) <= 55*time.Second || exchangeBudget(read) != 35*time.Second {
		t.Fatal("unexpected mobile deadline")
	}
}

func TestStartExchangeBudgets(t *testing.T) {
	for _, v := range []struct {
		start session.Start
		inner time.Duration
	}{
		{session.Start{Agent: "agy"}, 50 * time.Second},
		{session.Start{Agent: "agy", Permission: "review"}, 65 * time.Second},
		{session.Start{Agent: "agy", Permission: "review", Worktree: &session.Worktree{}}, 95 * time.Second},
		{session.Start{Agent: "codex", Worktree: &session.Worktree{}}, 40 * time.Second},
	} {
		host := v.start.HostBudget()
		if host <= v.inner || exchangeBudget(&v.start) <= host {
			t.Fatalf("deadlines did not preserve verification window for %s", v.start.Agent)
		}
	}
}
