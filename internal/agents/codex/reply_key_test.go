package codex

import (
	"tapit/protocol/message"
	"tapit/protocol/session"
	"testing"
)

func TestHistoryAndLiveReplyIdentity(t *testing.T) {
	c, s := example(t)
	s.syncTurn(turn{ID: "t", Status: "inProgress"})
	s.text, s.item = "prior", "item"
	for _, keys := range []bool{true, false} {
		p, err := c.Read(t.Context(), session.Read{SessionID: prefix + tid, Step: -1, IncludeReplyKey: keys})
		d, ok := p.(message.Delta)
		if err != nil || !ok || !d.Valid() || (d.ReplyKey != "") != keys {
			t.Fatal("read", err)
		}
		page := turn{ID: "t", Status: "inProgress", Items: []item{{ID: "item", Type: "agentMessage", Text: "prior"}}}.appendHistory(nil, selection{})
		if keys && (len(page) != 1 || page[0].ReplyKey != d.ReplyKey || replyKey("t", "other") == d.ReplyKey) {
			t.Fatal("history/live reply identity")
		}
	}
}
