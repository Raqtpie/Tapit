//go:build !windows

package cc

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"tapit/protocol/message"
	"tapit/protocol/session"
)

type phoneCursor struct {
	session.Read
	text string
}

func (p *phoneCursor) read(t *testing.T, b *bridge) message.Delta {
	t.Helper()
	v, err := b.Read(t.Context(), p.Read)
	d, ok := v.(message.Delta)
	if err != nil || !ok || !d.Valid() || !utf8.ValidString(d.Text) {
		t.Fatal("invalid read", err)
	}
	if raw, _ := json.Marshal(d); len(raw) > 60000 {
		t.Fatal("oversized delta frame", len(raw))
	}
	if d.Reset {
		p.text = ""
	}
	p.text += d.Text
	p.Step, p.TurnID, p.Offset = d.Step, d.TurnID, d.Offset
	if d.Offset != utf8.RuneCountInString(p.text) {
		t.Fatal("invalid Unicode cursor", d.Offset)
	}
	return d
}
func (p *phoneCursor) finish(t *testing.T, b *bridge, want string) {
	t.Helper()
	for i := 0; i < 36; i++ {
		d := p.read(t, b)
		if d.Final {
			if d.State != "completed" || p.text != want {
				t.Fatalf("wrong result, got %d bytes, want %d", len(p.text), len(want))
			}
			return
		}
	}
	t.Fatal("read never completed")
}

func TestLongReplyPrefixAndReconnect(t *testing.T) {
	for _, n := range []int{60000, 60001, 65000, 240001} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			a, b, v := isolated(t)
			text := "start" + strings.Repeat("a", n-10) + "final"
			want := text
			if n > maxReplyRunes {
				want = text[:maxReplyRunes] + truncatedReply
			}
			v.Turn = &turn{TID: "turn", State: "running"}
			b.handle("/turn", v)
			v.TID, v.Text, v.Seq = "turn", text, 1
			b.handle("/delta", v)
			p := phoneCursor{Read: session.Read{SessionID: v.ID, Step: -1}}
			if first := p.read(t, b); first.Offset != 8192 || first.Final {
				t.Fatal(first.Offset)
			}
			_ = b.Close()
			if _, err := a.Open(t.Context()); err != nil {
				t.Fatal(err)
			}
			v.Turn = &turn{TID: "turn", Step: 9, State: "completed", Snapshot: true}
			b.handle("/end", v)
			p.finish(t, b, want)
		})
	}
}

func TestReplyRewriteResetsEveryReader(t *testing.T) {
	_, b, v := isolated(t)
	v.Turn = &turn{TID: "turn", State: "running"}
	b.handle("/turn", v)
	v.TID, v.Text, v.Seq = "turn", strings.Repeat("甲", 20000), 1
	b.handle("/delta", v)
	a := phoneCursor{Read: session.Read{SessionID: v.ID}}
	a.read(t, b)
	other := a
	other.read(t, b)
	v.Text = strings.Repeat("🌊中<", 34000)
	v.Turn = &turn{TID: "turn", Step: 0, State: "completed", Snapshot: true}
	b.handle("/end", v)
	for _, p := range []*phoneCursor{&a, &other} {
		if d := p.read(t, b); !d.Reset || d.TurnID != "turn" {
			t.Fatal("did not invalidate stale text for this reader")
		}
		p.finish(t, b, v.Text)
	}
}

func TestMissingDeltaAndSnapshotRecovery(t *testing.T) {
	_, b, v := isolated(t)
	v.Turn = &turn{TID: "turn", State: "running"}
	b.handle("/turn", v)
	v.TID, v.Seq, v.Text = "turn", 1, "prefix"
	b.handle("/delta", v)
	if b.handle("/delta", v) != nil {
		t.Fatal("duplicate chunk")
	}
	v.Seq, v.Text = 3, "tail"
	b.handle("/delta", v)
	p := phoneCursor{Read: session.Read{SessionID: v.ID}}
	if got := p.read(t, b); got.Text != "prefix" || got.Final {
		t.Fatal("joined chunks across a gap")
	}
	v.Turn = &turn{TID: "turn", State: "completed", Snapshot: true}
	if r := b.handle("/poll", v).(map[string]any); r["replay"] != "turn" {
		t.Fatal("did not request missing end event")
	}
	if p.read(t, b).Final {
		t.Fatal("advertised completion without a snapshot")
	}
	v.Text = "prefix🌊tail"
	b.handle("/end", v)
	p.finish(t, b, v.Text)
	if r := b.handle("/poll", v).(map[string]any); r["replay"] != nil {
		t.Fatal("repeated replay after completion")
	}
}

func TestReplyFinalTextIsAuthoritative(t *testing.T) {
	var reply replyText
	tail := strings.Repeat("🌊", 30000)
	if reply.appendReply(event{Text: "unsequenced"}) {
		t.Fatal("accepted unsequenced stream data")
	}
	if !reply.appendReply(event{Seq: 1, Text: "scratch" + tail}) {
		t.Fatal("missing delta")
	}
	reply.finishReply(event{Turn: &turn{TID: "turn", State: "completed"}, Text: tail})
	if reply.revision == 0 || string(reply.text) != tail {
		t.Fatal("did not honor the final message")
	}
}

func TestLostReplayMarksTruncationAndInvalidatesOldReader(t *testing.T) {
	_, b, v := isolated(t)
	v.Turn = &turn{TID: "previous", State: "completed", Snapshot: true}
	p := phoneCursor{Read: session.Read{SessionID: v.ID, TurnID: "previous", Offset: 3}, text: "old"}
	for i := 0; i < 4; i++ {
		b.handle("/poll", v)
	}
	last := p.read(t, b)
	if !last.Reset || !last.Final || p.text != truncatedReply {
		t.Fatal("silent loss or stale reader", last)
	}
}
