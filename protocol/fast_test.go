package protocol

import (
	"bytes"
	"encoding/json"
	"testing"

	"tapit/protocol/message"
	"tapit/protocol/model"
	"tapit/protocol/session"
)

func TestFastRequiresNegotiationAndExplicitTarget(t *testing.T) {
	legacy := HostOffer([]string{"session.list", "session.start", "model.read", "model.set", "message.send", "message.model", "message.effort"})
	for _, enabled := range []bool{true, false} {
		for _, p := range []Payload{
			session.Start{Agent: "codex", Project: "p", Text: "hi", Model: "m", Effort: "high", Fast: &enabled},
			message.Send{SessionID: "s", Text: "hi", Model: "m", Effort: "high", Fast: &enabled},
			model.Set{SessionID: "s", Model: "m", Effort: "high", Revision: "r", Fast: &enabled},
		} {
			q := roundTrip(t, p)
			if _, ok := HostRequest(q, legacy); ok {
				t.Fatalf("%T allowed without model.fast", p)
			}
			if _, ok := HostRequest(q, ClientOffer()); !ok {
				t.Fatalf("%T lost explicit %v", p, enabled)
			}
		}
		if (session.Start{Agent: "codex", Project: "p", Text: "hi", Fast: &enabled}).Valid() ||
			(message.Send{SessionID: "s", Text: "hi", Fast: &enabled}).Valid() ||
			(model.Snapshot{SessionID: "s", Fast: &enabled}).Valid() {
			t.Fatal("Fast without target")
		}
		rows := []session.Model{{ID: "m", Name: "model", Efforts: []string{"high"}, Fast: true}}
		view := model.Snapshot{SessionID: "s", Model: "m", Effort: "high", Models: rows, Fast: &enabled}
		for _, tc := range []struct{ q, p Payload }{
			{session.List{Agent: "codex"}, session.Snapshot{Agent: "codex", Sessions: []session.Info{}, Projects: []session.Project{{ID: "p", StartModels: rows}}, Models: rows}},
			{model.Read{SessionID: "s"}, view},
			{model.Set{SessionID: "s", Model: "m", Revision: "r"}, view},
		} {
			old, ok := HostReply(tc.q, tc.p, legacy)
			raw, err := json.Marshal(old)
			if !ok || err != nil || bytes.Contains(raw, []byte(`"fast"`)) {
				t.Fatal("legacy projection", string(raw))
			}
			newReply, ok := HostReply(tc.q, tc.p, ClientOffer())
			if !ok || !rows[0].Fast {
				t.Fatal("catalog mutated")
			}
			decoded := roundTrip(t, newReply)
			if _, ok = ClientReply(tc.q, decoded, ClientOffer()); !ok {
				t.Fatal("lost negotiated fast response")
			}
			if v, ok := decoded.(*model.Snapshot); ok && (v.Fast == nil || *v.Fast != enabled) {
				t.Fatal("lost explicit service tier")
			}
		}
		other := !enabled
		q := model.Set{SessionID: "s", Model: "m", Revision: "r", Fast: &other}
		if _, ok := HostReply(q, view, ClientOffer()); ok {
			t.Fatal("mismatched Fast setting accepted")
		}
	}
}
