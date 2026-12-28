package daemon

import (
	"context"
	"testing"

	"tapit/internal/agents"
	repo "tapit/internal/storage/repository"
	"tapit/protocol"
	"tapit/protocol/message"
	"tapit/protocol/model"
	"tapit/protocol/session"
)

type speedRuntime struct {
	agents.Runtime
	caps     []string
	response *bool
	writes   int
}

func (a *speedRuntime) Close() error           { return nil }
func (a *speedRuntime) Capabilities() []string { return a.caps }
func (a *speedRuntime) SetModelSettings(_ context.Context, q model.Set) (model.Snapshot, error) {
	a.writes++
	return model.Snapshot{SessionID: q.SessionID, Model: q.Model, Effort: q.Effort, Fast: a.response, Revision: "new"}, nil
}

func TestFastChecksLiveHostBeforeClaimAndConfirmsExactSetting(t *testing.T) {
	a := &speedRuntime{caps: []string{"model.set", "message.send", "session.start", "message.model"}}
	reg := agents.Registry{prepareAdapter{name: "codex", runtime: a}}
	db := &stopStore{seen: map[string]bool{}}
	run := func(id string, p protocol.Payload) protocol.Payload {
		return deviceReply(t.Context(), db, repo.Link{}, hostRequest{ID: id, Agent: "codex", Body: p}, reg)
	}
	on, off := true, false
	change := &model.Set{SessionID: "s", Model: "m", Fast: &off, Revision: "old"}
	for _, p := range []protocol.Payload{
		change,
		&message.Send{SessionID: "s", Text: "next", Model: "m", Fast: &on},
		&session.Start{Agent: "codex", Project: "p", Text: "first", Model: "m", Fast: &off},
	} {
		if got := run("first", p); got != (session.Result{Code: "not_available"}) || len(db.seen) != 0 {
			t.Fatal("unavailable speed sent to host", got)
		}
	}
	a.caps = append(a.caps, "model.fast")
	if got := run("first", change); got != (session.Result{Code: "model_unconfirmed"}) {
		t.Fatal("missing setting was treated as Off")
	}
	a.response = &on
	if got := run("second", change); got != (session.Result{Code: "model_unconfirmed"}) {
		t.Fatal("mismatched setting acknowledged")
	}
	a.response = &off
	if got, ok := run("third", change).(model.Snapshot); !ok || got.Fast == nil || *got.Fast {
		t.Fatal("explicit Off not acknowledged")
	}
	if got := run("third", change); got != (session.Result{Code: "duplicate_or_revoked"}) || a.writes != 3 {
		t.Fatal("replayed speed change")
	}
}
