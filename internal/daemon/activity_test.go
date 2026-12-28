package daemon

import (
	"bytes"
	"context"
	"slices"
	"testing"

	"tapit/internal/agents"
	repo "tapit/internal/storage/repository"
	"tapit/protocol"
	"tapit/protocol/session"
)

// Any attempt to wake, open, or read one of the threads will fail the test.
type pageAdapter struct{ agents.Adapter }

func (pageAdapter) Name() string                                 { return "cc" }
func (pageAdapter) Open(context.Context) (agents.Runtime, error) { return indexOnly{}, nil }

type indexOnly struct{ agents.Runtime }

func (indexOnly) Close() error           { return nil }
func (indexOnly) Capabilities() []string { return []string{"session.list"} }
func (indexOnly) List(_ context.Context, q session.List) (session.Snapshot, error) {
	rows := []session.Info{{ID: "a", Activity: session.Running}, {ID: "b", Activity: session.Pending}, {ID: "c"}}
	if q.Project == "empty" {
		rows = []session.Info{}
	}
	return session.Snapshot{Agent: q.Agent, Sessions: rows}, nil
}

func TestActivityNegotiation(t *testing.T) {
	reg := agents.Registry{pageAdapter{}}
	hello := snapshot(t.Context(), reg)
	if !slices.Contains(hello.Agents[0].Capabilities, "session.activity") {
		t.Fatal("missing capability")
	}
	read := func(q session.List) (session.Snapshot, []byte) {
		caps := []string{"session.list"}
		if q.IncludeActivity {
			caps = append(caps, "session.activity")
		}
		f := negotiatedRequest(t, "fetch", q.Agent, protocol.SessionList{Agent: q.Agent, Offset: q.Offset, Project: q.Project}, caps...)
		result := deviceReply(t.Context(), nil, repo.Link{}, f, reg)
		wire, err := (protocol.Frame{ID: "response", ReplyTo: f.ID, Body: result}).Encode()
		if err != nil {
			t.Fatal(err)
		}
		resp, err := protocol.Decode(wire)
		if err != nil {
			t.Fatal(err)
		}
		return *resp.Body.(*session.Snapshot), wire
	}
	_, wire := read(session.List{Agent: "cc"})
	if bytes.Contains(wire, []byte("activity")) || bytes.Contains(wire, []byte("summary")) {
		t.Fatal("unsolicited fields")
	}
	s, wire := read(session.List{Agent: "cc", IncludeActivity: true})
	a := s.Summary
	if a == nil || a.AsOfMS <= 0 || a.Pending != 1 || a.Running != 1 || a.Unknown != 1 || !a.Incomplete || s.Sessions[2].Activity != session.Unknown || bytes.Contains(wire, []byte("approval_id")) {
		t.Fatal("unexpected summary", a)
	}
	s.Summary.Pending = 0
	if s.Valid() {
		t.Fatal("summary disagrees with the session rows")
	}
	s, _ = read(session.List{Agent: "cc", Project: "empty", IncludeActivity: true})
	if s.Summary == nil || s.Summary.Incomplete || s.Summary.Pending != 0 {
		t.Fatal("zero and unknown confused")
	}
	s, _ = read(session.List{Agent: "cc", Project: "empty", Offset: 10, IncludeActivity: true})
	if !s.Summary.Incomplete {
		t.Fatal("offset page mislabeled as a total")
	}
}
