package protocol

import (
	"bytes"
	"encoding/json"
	"testing"

	"tapit/protocol/message"
	"tapit/protocol/question"
	"tapit/protocol/session"
)

func TestFollowNegotiationAndEnvelope(t *testing.T) {
	q := SessionRead{SessionID: "s", TurnID: "t", Step: -1, Offset: 2, Follow: true}
	if MaxFollowFrames != 24 {
		t.Fatal("frame budget changed")
	}
	for _, turn := range []string{"", "idle", " ", "\u202e"} {
		bad := q
		bad.TurnID = turn
		if bad.Valid() {
			t.Fatal("no explicit active turn")
		}
	}
	for _, caps := range [][]string{{"agent.route", "session.read"}, {"session.read", "session.stream"}, {"agent.route", "session.stream"}} {
		if _, ok := HostRequest(q, HostOffer(caps)); ok {
			t.Fatal("missing stream prerequisite", caps)
		}
	}
	if _, err := (Frame{ID: "r", Body: q}).Encode(); err == nil {
		t.Fatal("unrouted follow")
	}
	frame := Frame{ID: "r", Agent: "agent", Body: q}
	raw, err := frame.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Decode(bytes.Replace(raw, []byte(`"agent":"agent",`), nil, 1)); err == nil {
		t.Fatal("unrouted incoming follow")
	}
	decoded, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	local, ok := HostRequest(decoded.Body, ClientOffer())
	if !ok || !local.(*session.Read).Follow || !local.(*session.Read).IncludeQuestion {
		t.Fatal("lost read negotiation")
	}
	body, err := json.Marshal(local)
	if err != nil || bytes.Contains(body, []byte("follow")) {
		t.Fatal("link state in adapter RPC")
	}
	d := message.Delta{SessionID: "s", TurnID: "t", State: "running", Text: "字🌲", Step: 4, Offset: 4}
	reply := ReadResult{More: true, Delta: &d}
	if _, err = (Frame{ID: "a", Body: reply}).Encode(); err == nil {
		t.Fatal("uncorrelated continuation")
	}
	raw, err = (Frame{ID: "a", ReplyTo: "r", Body: reply}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Decode(bytes.Replace(raw, []byte(`"reply_to":"r",`), nil, 1)); err == nil {
		t.Fatal("uncorrelated incoming continuation")
	}
	decoded, err = Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if view, ok := ClientReply(local, decoded.Body, ClientOffer()); !ok || *view.(*message.Delta) != d {
		t.Fatal("lost delta")
	}
	if _, ok := ClientReply(local, reply, HostOffer([]string{"session.read", "agent.route"})); ok {
		t.Fatal("unnegotiated continuation")
	}
	q.Follow = false
	ordinary, ok := q.HostRequest(ClientOffer())
	if !ok {
		t.Fatal("lost ordinary read")
	}
	if _, ok = ClientReply(ordinary, reply, ClientOffer()); ok {
		t.Fatal("unsolicited continuation")
	}
}

func TestFollowCursorHonorsUnicodeResetsAndEnds(t *testing.T) {
	q := session.Read{SessionID: "s", TurnID: "turn", Follow: true, Step: 3, Offset: 8, IncludeNetwork: true}
	d := message.Delta{SessionID: q.SessionID, TurnID: q.TurnID, Step: 4, Offset: 10, State: "running", Text: "🔔文"}
	next, ok := FollowCursor(q, d)
	if !ok || next.Step != 4 || next.Offset != 10 || !next.IncludeNetwork || !next.Follow {
		t.Fatal("cursor not preserved")
	}
	d.Text = ""
	if same, ok := FollowCursor(next, d); !ok || same != next {
		t.Fatal("heartbeat changed cursor")
	}
	d.Text = "a"
	d.Reset = true
	d.Offset = 1
	d.Step = -1
	if reset, ok := FollowCursor(next, d); !ok || reset.Offset != 1 || reset.Step != -1 {
		t.Fatal("same turn revision refused")
	}
	for _, bad := range []func(*message.Delta){
		func(d *message.Delta) { d.Final = true },
		func(d *message.Delta) { d.TurnID = "idle" },
		func(d *message.Delta) { d.TurnID = "" },
		func(d *message.Delta) { d.State = "completed" },
		func(d *message.Delta) { d.DesktopApprovalPending = true },
		func(d *message.Delta) { d.Offset = -1 },
		func(d *message.Delta) { d.Text = string([]byte{0xff}) },
	} {
		v := d
		bad(&v)
		if (ReadResult{Delta: &v, More: true}).Valid() {
			t.Fatal("invalid More", v)
		}
	}
	for _, bad := range []func(*message.Delta){
		func(d *message.Delta) { d.SessionID = "other" },
		func(d *message.Delta) { d.TurnID = "other" },
		func(d *message.Delta) { d.Offset++ },
		func(d *message.Delta) { d.Reset = false },
	} {
		v := d
		bad(&v)
		if _, ok := FollowCursor(next, v); ok {
			t.Fatal("bad cursor advanced")
		}
		if _, ok := ClientReply(next, ReadResult{Delta: &v, More: true}, ClientOffer()); ok {
			t.Fatal("bad continuation exposed")
		}
	}
	d.TurnID = "new"
	if _, ok := ClientReply(next, ReadResult{Delta: &d}, ClientOffer()); !ok {
		t.Fatal("reset into new turn should end normally")
	}
	if (ReadResult{Question: &question.Request{}, More: true}).Valid() || (ReadResult{Approval: &ApprovalRequest{}, More: true}).Valid() {
		t.Fatal("pending interaction cannot promise another frame")
	}
}
