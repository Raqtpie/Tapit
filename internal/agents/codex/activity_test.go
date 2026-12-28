package codex

import (
	"encoding/json"
	"tapit/protocol/approval"
	"tapit/protocol/session"
	"testing"
	"time"
)

func TestActivityUsesOnlyExistingThreadMetadata(t *testing.T) {
	c, s := example(t)
	for body, want := range map[string]session.Activity{
		`{}`: session.Unknown,
		`{"status":{"type":"active","activeFlags":[]}}`:                     session.Running,
		`{"status":{"type":"active","activeFlags":["waitingOnApproval"]}}`:  session.Pending,
		`{"status":{"type":"active","activeFlags":["waitingOnUserInput"]}}`: session.Pending,
		`{"status":{"type":"notLoaded"}}`:                                   session.Idle,
		`{"status":{"type":"systemError"}}`:                                 session.Failed,
	} {
		var row thread
		if err := json.Unmarshal([]byte(body), &row); err != nil {
			t.Fatal(err)
		}
		if got := c.activity(row, s.project); got != want {
			t.Fatal(body, got)
		}
	}
	s.turnID = "test"
	s.status = "running"
	s.pending = []*request{{msg: approval.Request{Ref: approval.Ref{TurnID: "test"}, ExpiresAtMS: time.Now().Add(time.Minute).UnixMilli()}}}
	if got := c.activity(thread{ID: tid}, s.project); got != session.Pending {
		t.Fatal(got)
	}
	s.pending[0].used = true
	if got := c.activity(thread{ID: tid}, s.project); got != session.Running {
		t.Fatal(got)
	}
	if got := c.activity(thread{ID: tid}, project{ID: "other"}); got != session.Unknown {
		t.Fatal(got)
	}
}
