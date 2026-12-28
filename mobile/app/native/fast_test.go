package main

import (
	"testing"

	"tapit/protocol"
	"tapit/protocol/message"
	"tapit/protocol/model"
	"tapit/protocol/session"
)

func TestFastWithdrawalRefusesWriteBeforeIO(t *testing.T) {
	l := &link{}
	l.wire.agents = map[string]protocol.Offer{"codex": protocol.HostOffer([]string{
		"agent.route", "model.set", "session.start", "message.send", "message.model", "message.effort",
	})}
	for _, fast := range []bool{true, false} {
		for _, f := range []protocol.Frame{
			{ID: "1", Body: &session.Start{Agent: "codex", Project: "p", Text: "first", Model: "m", Effort: "low", Fast: &fast}},
			{ID: "2", Agent: "codex", Body: &message.Send{SessionID: "s", Text: "next", Model: "m", Effort: "low", Fast: &fast}},
			{ID: "3", Agent: "codex", Body: &model.Set{SessionID: "s", Model: "m", Effort: "low", Fast: &fast, Revision: "r"}},
		} {
			if _, err := l.exchange(f); err != errNotNegotiated {
				t.Fatalf("unexpected stale feature result for %T: %v", f.Body, err)
			}
		}
	}
}
