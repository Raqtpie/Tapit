package codex

import (
	"encoding/json"
	"testing"

	"tapit/protocol/approval"
	"tapit/protocol/session"
)

func TestWakeActivityOmitsDraftAndConversationReads(t *testing.T) {
	f := newSessionFixture(t)
	rows, err := f.client.WakeActivity(t.Context())
	if err != nil || len(rows) != 2 || rows[0] != (session.Info{ID: prefix + tid, Activity: session.Idle}) ||
		rows[1] != (session.Info{ID: prefix + foreign, Activity: session.Idle}) || len(f.calls) != 0 {
		t.Fatal("unexpected catalog or non-list RPC", rows, err)
	}
}

func TestWakeStatusCodexOnlySubscribesToActiveApproval(t *testing.T) {
	f := newSessionFixture(t)
	c := f.client
	type observation struct {
		turn    string
		ref     approval.Ref
		desktop bool
		err     error
	}
	observe := func(status runtimeStatus) <-chan observation {
		t.Helper()
		result := make(chan observation, 1)
		go func() {
			turn, ref, desktop, err := c.WakeStatus(t.Context(), prefix+tid)
			result <- observation{turn, ref, desktop, err}
		}()
		read := f.next("thread/read")
		var input object
		if json.Unmarshal(read.Params, &input) != nil || input["threadId"] != tid || input["includeTurns"] != false {
			t.Fatal("not a metadata-only recheck")
		}
		row := f.row(tid)
		row.Status = status
		read.reply(threadResult{Thread: row})
		return result
	}
	for _, status := range []runtimeStatus{
		{Type: "notLoaded"}, {Type: "idle"}, {Type: "active"}, {Type: "active", ActiveFlags: []string{"waitingOnUserInput"}},
		{Type: "idle", ActiveFlags: []string{"waitingOnApproval"}},
	} {
		if got := <-observe(status); got != (observation{}) || len(f.calls) != 0 {
			t.Fatal("subscribed to a question or a dormant thread", got)
		}
	}
	row := f.row(tid)
	row.Status = runtimeStatus{Type: "active", ActiveFlags: []string{"waitingOnApproval"}}
	result := observe(row.Status)
	resume := f.next("thread/resume")
	active := turn{ID: "current", Status: "inProgress"}
	resume.send(object{"id": 42, "method": "item/commandExecution/requestApproval", "params": object{
		"threadId": tid, "turnId": active.ID, "itemId": "command", "cwd": f.project.Dir, "command": "echo fixture",
	}})
	resume.reply(threadResult{Thread: row, InitialTurnsPage: page[turn]{Data: []turn{active}}})
	f.next("thread/turns/list").reply(page[turn]{Data: []turn{active}})
	got := <-result
	if got.err != nil || !got.ref.Valid() || got.ref.SessionID != prefix+tid || got.ref.TurnID != active.ID ||
		got.ref.CallID != "command" || got.turn != active.ID || got.desktop {
		t.Fatal("missing verified native approval", got)
	}
	// The same request can be observed repeatedly without a second resume
	// or a reply to the native approval.
	_, ref, _, err := c.WakeStatus(t.Context(), prefix+tid)
	if err != nil || ref != got.ref || len(f.calls) != 0 {
		t.Fatal("subscription was not reused", err)
	}
	sendEvent(c, "serverRequest/resolved", object{"threadId": tid, "requestId": 42}, "")
	if _, ref, _, err := c.WakeStatus(t.Context(), prefix+tid); err != nil || ref != (approval.Ref{}) || len(f.calls) != 0 {
		t.Fatal("resolved request still visible", err)
	}
}
