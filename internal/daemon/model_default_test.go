package daemon

import (
	"bytes"
	"context"
	"testing"

	"tapit/internal/agents"
	repo "tapit/internal/storage/repository"
	"tapit/protocol"
	"tapit/protocol/session"
)

type draftAdapter struct{ agents.Adapter }
type draftRuntime struct{ agents.Runtime }

func (draftAdapter) Name() string                                 { return "agy" }
func (draftAdapter) Open(context.Context) (agents.Runtime, error) { return draftRuntime{}, nil }
func (draftRuntime) Close() error                                 { return nil }
func (draftRuntime) List(context.Context, session.List) (session.Snapshot, error) {
	return session.Snapshot{
		Agent: "agy", Sessions: []session.Info{},
		Projects:     []session.Project{{ID: "p", CanCreate: true}},
		Models:       []session.Model{{ID: "neon", Efforts: []string{"xhigh"}}},
		StartDefault: &session.StartDefault{Model: "neon", Effort: "xhigh"},
	}, nil
}

func TestStartDefaultWireOptIn(t *testing.T) {
	for _, tc := range []struct {
		opt    bool
		offset int
		want   bool
	}{
		{false, 0, false}, {true, 0, true}, {true, 100, false},
	} {
		caps := []string{"session.list"}
		if tc.opt {
			caps = append(caps, "message.start-default")
		}
		f := negotiatedRequest(t, "req", "agy", protocol.SessionList{Agent: "agy", Offset: tc.offset}, caps...)
		result := deviceReply(t.Context(), nil, repo.Link{}, f, agents.Registry{draftAdapter{}})
		wire, err := (protocol.Frame{ID: "reply", ReplyTo: f.ID, Body: result}).Encode()
		if err != nil {
			t.Fatal(err)
		}
		got, err := protocol.Decode(wire)
		if err != nil {
			t.Fatal(err)
		}
		d := got.Body.(*session.Snapshot).StartDefault
		if bytes.Contains(wire, []byte("start_default")) != tc.want || (d != nil) != tc.want ||
			(d != nil && (d.Model != "neon" || d.Effort != "xhigh")) {
			t.Fatalf("unexpected default %+v for %+v", d, tc)
		}
	}
}
