package main

import (
	"strconv"
	"testing"

	"tapit/protocol"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

func testWindow(t *testing.T) *readWindow {
	t.Helper()
	offer := protocol.HostOffer([]string{"agent.route", "session.read", "session.stream"})
	q, ok := (protocol.SessionRead{SessionID: "s", TurnID: "t", Step: -1, Follow: true}).HostRequest(offer)
	if !ok {
		t.Fatal("no stream negotiation")
	}
	return &readWindow{id: "parent", agent: "sample", offer: offer, next: q}
}

func testPush(id, text string, offset int, more bool) protocol.Frame {
	return protocol.Frame{ID: id, ReplyTo: "parent", Body: &protocol.ReadResult{More: more, Delta: &message.Delta{SessionID: "s", TurnID: "t", Step: 3, Offset: offset, Text: text, State: "running"}}}
}

func TestFollowExactCursor(t *testing.T) {
	w := testWindow(t)
	got, next, err := w.consume(testPush("1", "你🌱", 2, true))
	if err != nil || next != w || got.Body.(*message.Delta).Text != "你🌱" || w.next.Offset != 2 || w.next.Step != 3 {
		t.Fatal("did not advance by Unicode code points", err)
	}
	if !w.matches(w.agent, w.next) || w.matches("other", w.next) {
		t.Fatal("wrong route")
	}
	for _, mutate := range []func(*session.Read){
		func(q *session.Read) { q.SessionID = "other" }, func(q *session.Read) { q.TurnID = "later" },
		func(q *session.Read) { q.Step-- }, func(q *session.Read) { q.Offset++ },
		func(q *session.Read) { q.Follow = false }, func(q *session.Read) { q.IncludeQuestion = true },
	} {
		q := w.next
		mutate(&q)
		if w.matches(w.agent, q) {
			t.Fatal("a stale cursor would have reused the subscription")
		}
	}
	reset := testPush("2", "文", 1, true)
	d := reset.Body.(*protocol.ReadResult).Delta
	d.Reset, d.Step = true, 4
	if _, next, err := w.consume(reset); err != nil || next == nil || w.next.Offset != 1 || w.next.Step != 4 {
		t.Fatal("failed same-turn revision", err)
	}
	if _, next, err := w.consume(testPush("3", "", 1, true)); err != nil || next == nil {
		t.Fatal("failed heartbeat", err)
	}
	change := testPush("4", "new", 3, false)
	d = change.Body.(*protocol.ReadResult).Delta
	d.TurnID, d.Reset = "next", true
	if _, next, err := w.consume(change); err != nil || next != nil {
		t.Fatal("turn boundary did not finish follow", err)
	}
}

func TestFollowRefusesMalformedOrMisroutedFrames(t *testing.T) {
	for name, mutate := range map[string]func(*protocol.Frame, *protocol.ReadResult, *message.Delta){
		"different reply": func(r *protocol.Frame, _ *protocol.ReadResult, _ *message.Delta) { r.ReplyTo = "not-this-stream" },
		"duplicate id":    func(r *protocol.Frame, _ *protocol.ReadResult, _ *message.Delta) { r.ID = "1" },
		"agent in reply":  func(r *protocol.Frame, _ *protocol.ReadResult, _ *message.Delta) { r.Agent = "other" },
		"wrong session":   func(_ *protocol.Frame, _ *protocol.ReadResult, d *message.Delta) { d.SessionID = "other" },
		"wrong turn": func(_ *protocol.Frame, _ *protocol.ReadResult, d *message.Delta) {
			d.TurnID = "new"
			d.Reset = true
			d.Offset = 1
		},
		"offset gap": func(_ *protocol.Frame, _ *protocol.ReadResult, d *message.Delta) { d.Offset++ },
		"terminal offset": func(_ *protocol.Frame, v *protocol.ReadResult, d *message.Delta) {
			v.More = false
			d.Final = true
			d.State = "completed"
			d.Offset++
		},
		"terminal More": func(_ *protocol.Frame, _ *protocol.ReadResult, d *message.Delta) {
			d.Final = true
			d.State = "completed"
		},
		"pending More": func(_ *protocol.Frame, _ *protocol.ReadResult, d *message.Delta) { d.DesktopApprovalPending = true },
		"control receipt": func(r *protocol.Frame, _ *protocol.ReadResult, _ *message.Delta) {
			r.Body = &session.Result{Code: "submitted", Accepted: true}
		},
		"wrong operation": func(r *protocol.Frame, _ *protocol.ReadResult, _ *message.Delta) {
			r.Body = &session.Page{SessionID: "s", Entries: []session.Entry{}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := testWindow(t)
			if _, _, err := w.consume(testPush("1", "x", 1, true)); err != nil {
				t.Fatal(err)
			}
			r := testPush("2", "y", 2, true)
			v := r.Body.(*protocol.ReadResult)
			mutate(&r, v, v.Delta)
			if _, _, err := w.consume(r); err != errFrame {
				t.Fatal("accepted bad frame", err)
			}
		})
	}
}

func TestFollowBoundedAndNegotiated(t *testing.T) {
	for _, extra := range []bool{false, true} {
		w := testWindow(t)
		for i := 1; i <= protocol.MaxFollowFrames; i++ {
			last := i == protocol.MaxFollowFrames
			_, next, err := w.consume(testPush(strconv.Itoa(i), "x", i, !last || extra))
			if (err != nil) != (last && extra) || (next == nil) != last {
				t.Fatalf("wrong bound at %d extra=%v: %v", i, extra, err)
			}
		}
	}
	w := testWindow(t)
	wire := controlWire{}
	q := w.next
	q.Follow = false
	if _, err := wire.reply(&q, w.offer, w.id, testPush("bad", "x", 1, true)); err != errFrame {
		t.Fatal("ordinary read silently subscribed")
	}
	l := &link{}
	l.wire.agents = map[string]protocol.Offer{"sample": protocol.HostOffer([]string{"agent.route", "session.read"})}
	_, err := l.exchange(protocol.Frame{ID: "stale", Agent: "sample", Body: &protocol.SessionRead{SessionID: "s", TurnID: "t", Step: -1, Follow: true}})
	if err != errNotNegotiated || l.broken {
		t.Fatal("withdrawal should be refused before I/O", err)
	}
}
