package daemon

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"

	"tapit/internal/agents"
	repo "tapit/internal/storage/repository"
	"tapit/protocol"
	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/question"
	"tapit/protocol/session"
)

type stopAdapter struct {
	agents.Adapter
	name string
	live *stopRuntime
}

func (a stopAdapter) Name() string                                 { return a.name }
func (a stopAdapter) Open(context.Context) (agents.Runtime, error) { return a.live, nil }

type stopRuntime struct {
	agents.Runtime
	next  protocol.Payload
	stops []session.Stop
}

func (s *stopRuntime) Read(_ context.Context, q session.Read) (protocol.Payload, error) {
	if !q.IncludeQuestion || !q.Valid() {
		return nil, errors.New("not checking pending questions")
	}
	return s.next, nil
}
func (*stopRuntime) Capabilities() []string { return []string{"session.read", "session.stop"} }
func (s *stopRuntime) Stop(_ context.Context, q session.Stop) error {
	s.stops = append(s.stops, q)
	return nil
}
func (*stopRuntime) Close() error { return nil }

type stopStore struct {
	repo.Store
	seen    map[string]bool
	revoked bool
}

func (s *stopStore) ClaimCommand(_ context.Context, _ repo.Link, id string) error {
	if s.revoked || s.seen[id] {
		return errors.New("not authorized")
	}
	s.seen[id] = true
	return nil
}

func TestListStopIsBoundToTheApprovedLiveTurn(t *testing.T) {
	ctx := t.Context()
	live := message.Delta{Step: 5, SessionID: "s", TurnID: "turn", State: "running", Text: "private body"}
	active := &stopRuntime{next: live}
	other := &stopRuntime{next: live}
	reg := agents.Registry{stopAdapter{name: "cc", live: active}, stopAdapter{name: "agy", live: other}}
	snap := snapshot(ctx, reg)
	for _, flag := range []string{"session.stop.preview", "agent.route"} {
		if !slices.Contains(snap.Agents[0].Capabilities, flag) {
			t.Fatal("missing", flag)
		}
	}
	store := &stopStore{seen: map[string]bool{}}
	request := func(id string, body protocol.Payload) protocol.Payload {
		t.Helper()
		f := negotiatedRequest(t, id, "cc", body, "session.stop", "session.stop.preview")
		return deviceReply(ctx, store, repo.Link{}, f, reg)
	}
	peek := session.PreviewStop{SessionID: "s"}
	raw := request("peek", peek)
	target := raw.(session.StopTarget)
	encoded, err := (protocol.Frame{ID: "answer", ReplyTo: "peek", Body: target}).Encode()
	if err != nil || bytes.Contains(encoded, []byte("private")) || target.TurnID != live.TurnID || len(store.seen) > 0 {
		t.Fatal("preview leaked data or claimed a write")
	}
	next := live
	next.TurnID = "new"
	stopped := live
	stopped.Final = true
	mismatched := live
	mismatched.SessionID = "other"
	cmd := session.Stop{Target: target.Target, FromList: true}
	for id, b := range map[string]protocol.Payload{
		"question": &question.Request{}, "approval": approval.Request{}, "finished": stopped,
		"elsewhere": mismatched, "unavailable": nil, "changed": &next,
	} {
		active.next = b
		if got := request(id, cmd).(session.Result); got.Code != "stop_unavailable" || got.Accepted {
			t.Fatal(id, got)
		}
		if id != "changed" && request("peek", peek).(session.Result).Accepted {
			t.Fatal(id)
		}
	}
	store.revoked = true
	active.next = &live
	if request("revoked", cmd).(session.Result).Accepted || len(active.stops) > 0 {
		t.Fatal("revoked or stale write")
	}
	store.revoked = false
	if !request("ok", cmd).(session.Result).Accepted || request("ok", cmd).(session.Result).Accepted {
		t.Fatal("valid action must be accepted exactly once")
	}
	if len(active.stops) != 1 || active.stops[0] != (session.Stop{Target: target.Target}) || len(other.stops) > 0 {
		t.Fatal("wrong target or scope")
	}
	cmd.All = true
	if _, e := (protocol.Frame{ID: "bad", Body: cmd}).Encode(); e == nil {
		t.Fatal("list allowed a tree stop")
	}
}

func TestScopedRequestsCannotOverrideAnExplicitPayloadRoute(t *testing.T) {
	for _, frame := range []protocol.Frame{
		{ID: "start", Agent: "cc", Body: session.Start{Agent: "agy", Project: "work", Text: "x"}},

		{ID: "reply", Agent: "cc", ReplyTo: "peek", Body: protocol.SessionRead{SessionID: "s"}},
	} {
		if _, err := frame.Encode(); err == nil {
			t.Fatalf("unexpected scope accepted: %s", frame.ID)
		}
	}
}

func TestApprovalDetailsRequireNegotiation(t *testing.T) {
	ref := approval.Ref{ApprovalID: "a", SessionID: "s", InstanceID: "i", TurnID: "t", CallID: "c"}
	prompt := &approval.Request{Ref: ref, HostManaged: true, Details: &approval.Details{Operation: "create", TargetKind: "file", Target: "a.txt", Content: "你好", Negative: "decline"}}
	reg := agents.Registry{stopAdapter{name: "agy", live: &stopRuntime{next: prompt}}}
	for _, want := range []bool{false, true, false} {
		caps := []string{"session.read", "question.answer", "approval.host-lifetime"}
		if want {
			caps = append(caps, "approval.details")
		}
		q := negotiatedRequest(t, "read", "agy", protocol.SessionRead{SessionID: "s"}, caps...)
		res := deviceReply(t.Context(), nil, repo.Link{}, q, reg)
		view, raw := negotiatedReadResult(t, *q.Body.(*session.Read), res)
		got, ok := view.(*approval.Request)
		if ok != want || ok && (got.Ref != ref || got.Details.Content != "你好") || bytes.Contains(raw, []byte("summary")) {
			t.Fatal("approval projection mismatch", string(raw))
		}
	}
}
