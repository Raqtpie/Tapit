package codex

import (
	"encoding/json"
	"strings"
	"testing"

	"tapit/protocol"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

func TestLiveReplyReplacesCommentaryAndRepairsMissedDeltas(t *testing.T) {
	c, s := example(t)
	s.syncTurn(turn{ID: "t", Status: "inProgress"})
	q := session.Read{SessionID: prefix + tid, TurnID: "t", Step: -1}
	read := func() message.Delta {
		t.Helper()
		body, e := c.Read(t.Context(), q)
		d, ok := body.(message.Delta)
		if e != nil || !ok {
			t.Fatal(e)
		}
		q.Step, q.Offset = d.Step, d.Offset
		return d
	}
	reply := func(id, text string) {
		sendEvent(c, "item/completed", object{"threadId": tid, "turnId": "t", "item": item{ID: id, Type: "agentMessage", Text: text}}, "")
	}
	reply("note", "checking")
	note := read()
	sendEvent(c, "item/agentMessage/delta", object{"threadId": tid, "turnId": "t", "itemId": "answer", "delta": "15 16 17 "}, "")
	fragment := read()
	if !fragment.Reset || fragment.Step <= note.Step || fragment.Text != "15 16 17 " {
		t.Fatal("mixed commentary and answer", fragment)
	}
	other := q
	reply("answer", "01 02 03 15 16 17 ")
	fixed := read()
	if !fixed.Reset || fixed.Step <= fragment.Step || fixed.Text != "01 02 03 15 16 17 " {
		t.Fatal("missed prefix not repaired", fixed)
	}
	body, e := c.Read(t.Context(), other)
	if e != nil || body != fixed {
		t.Fatal("correction was consumed by another device", e)
	}
	if d := read(); d.Reset || d.Text != "" {
		t.Fatal("same revision reset twice", d)
	}
	sendEvent(c, "turn/completed", object{"threadId": tid, "turn": turn{ID: "t", Status: "completed", ItemsView: "summary", Items: []item{{ID: "answer", Type: "agentMessage", Text: "01 02 04 15 16 17 "}}}}, "")
	if final := read(); !final.Reset || !final.Final || final.Step <= fixed.Step || final.Text != "01 02 04 15 16 17 " {
		t.Fatal("same-length host correction lost", final)
	}
}

func TestResumePrefixUsesWirePositionForRepeatedText(t *testing.T) {
	f := newSessionFixture(t)
	result := make(chan any, 1)
	go func() {
		v, e := f.client.Read(t.Context(), session.Read{SessionID: prefix + tid, Step: -1})
		if e != nil {
			result <- e
			return
		}
		result <- v
	}()
	resume := f.next("thread/resume")
	delta := object{"method": "item/agentMessage/delta", "params": object{"threadId": tid, "turnId": "active", "itemId": "a", "delta": "文"}}
	resume.send(delta)
	current := turn{ID: "active", Status: "inProgress", ItemsView: "full", Items: []item{{ID: "a", Type: "agentMessage", Text: "文文文"}}}
	resume.reply(threadResult{Thread: f.row(tid), InitialTurnsPage: page[turn]{Data: []turn{current}}})
	resume.send(delta)
	f.next("thread/turns/list").reply(page[turn]{Data: []turn{{ID: "active", Status: "inProgress", ItemsView: "full"}}})
	v := <-result
	if d, ok := v.(message.Delta); !ok || d.Text != "文文文文" || d.Offset != 4 || d.Final {
		t.Fatal("resume lost or duplicated characters", v)
	}
}

func TestHistoryEscapedPageBudgetAndNoPrefetch(t *testing.T) {
	f := newSessionFixture(t)
	c := f.client
	c.bind(f.project, tid)
	q := session.History{SessionID: prefix + tid, Reader: "device", Limit: 2}
	read := func(native *page[turn]) session.Page {
		t.Helper()
		result := make(chan any, 1)
		go func() {
			page, e := c.History(t.Context(), q)
			if e != nil {
				result <- e
				return
			}
			result <- page
		}()
		if native != nil {
			call := f.next("thread/turns/list")
			var params struct {
				Limit     int
				ItemsView string
			}
			if json.Unmarshal(call.Params, &params) != nil || params.Limit != 1 || params.ItemsView != "full" {
				t.Fatal("unbounded native page")
			}
			call.reply(*native)
		}
		value := <-result
		out, ok := value.(session.Page)
		if !ok || !out.Valid() {
			t.Fatal("invalid response", value)
		}
		raw, err := (protocol.Frame{ID: "reply", Body: out}).Encode()
		if err != nil || len(raw) > 60000 {
			t.Fatal("oversized mobile page", err)
		}
		q.Before = out.Entries[0].Step
		return out
	}
	head := page[turn]{NextCursor: "older", Data: []turn{{ID: "last", Status: "completed", Items: []item{
		{Type: "agentMessage", Text: "before"}, {Type: "agentMessage", Text: "after"},
	}}}}
	if x := read(&head); len(x.Entries) != 2 || !x.More {
		t.Fatal("full page prefetched older data")
	}
	older := page[turn]{Data: []turn{{ID: "earlier", Status: "completed", Items: []item{
		{Type: "agentMessage", Text: strings.Repeat("🌳", 8100)}, {Type: "agentMessage", Text: strings.Repeat("<", 8200)},
	}}}}
	x := read(&older)
	if len(x.Entries) != 1 || x.Entries[0].Text != strings.Repeat("<", 8000) || !x.Entries[0].Truncated || !x.More {
		t.Fatal("wrong escaped page bound")
	}
	x = read(nil)
	if len(x.Entries) != 1 || x.Entries[0].Text != strings.Repeat("🌳", 8000) || !x.Entries[0].Truncated || x.More {
		t.Fatal("lost Unicode continuation")
	}
}

func TestInterleavedUnicodeReplyCursors(t *testing.T) {
	all := []rune(strings.Repeat("ab你好🌏", 6000))
	text := string(all)
	var pos replyPosition
	for _, offset := range []int{0, 8192, 16384, 17, 0, 8192, 24000, 30000, 30000, 50000, 90000, 15000, 31} {
		got, reset := pos.chunk(text, offset, false)
		start := offset
		if start > len(all) {
			start = 0
		}
		end := min(start+8192, len(all))
		if got != string(all[start:end]) || reset != (offset > len(all)) || pos.runes != end {
			t.Fatalf("wrong slice at %d", offset)
		}
	}
}
