package codex

import (
	"bytes"
	"encoding/json"
	"testing"

	"tapit/protocol/session"
)

func TestMixedThreadItemContent(t *testing.T) {
	const fixture = `{
		"id":"mixed","status":"completed","itemsView":"full",
		"items":[
			{"type":"userMessage","id":"ask","content":[{"type":"text","text":"visible question"},{"type":"image","url":"hidden-image"}]},
			{"type":"reasoning","id":"summary","summary":["public summary"],"content":["private-reasoning"]},
			{"type":"commandExecution","id":"action","commandActions":[{"type":"read","path":"file.txt"}],"durationMs":4,"status":"completed"},
			{"type":"agentMessage","id":"reply","phase":"final_answer","text":"visible reply"}
		]
	}`
	var v turn
	if err := json.Unmarshal([]byte(fixture), &v); err != nil {
		t.Fatal(err)
	}
	if v.ItemsView != "full" || len(v.Items) != 4 || v.Items[1].Content != nil || len(v.Items[1].Summary) != 1 || v.Items[1].Summary[0] != "public summary" {
		t.Fatal("failed to retain only the public summary")
	}
	action := v.Items[2]
	if action.Status != "completed" || action.DurationMS == nil || *action.DurationMS != 4 || len(action.CommandActions) != 1 || action.CommandActions[0].Path != "file.txt" {
		t.Fatal("lost tool status")
	}
	raw, err := json.Marshal(v)
	if err != nil || bytes.Contains(raw, []byte("private-reasoning")) || bytes.Contains(raw, []byte("hidden-image")) {
		t.Fatal("retained private content")
	}
	c, s := example(t)
	s.syncTurn(turn{ID: "mixed", Status: "inProgress"})
	sendEvent(c, "turn/completed", object{"threadId": tid, "turn": json.RawMessage(fixture)}, "")
	if s.status != "completed" || s.text != "visible reply" {
		t.Fatal("a non-message item swallowed turn completion")
	}

	f := newSessionFixture(t)
	f.client.bind(f.project, tid)
	done := make(chan session.Page, 1)
	go func() {
		page, err := f.client.History(t.Context(), session.History{SessionID: prefix + tid})
		if err != nil {
			t.Error(err)
		}
		done <- page
	}()
	f.next("thread/turns/list").reply(object{"data": []json.RawMessage{json.RawMessage(fixture)}})
	page := <-done
	if !page.Valid() || len(page.Entries) != 2 || page.Entries[0].Text != "visible question" || page.Entries[1].Text != "visible reply" {
		t.Fatal("lost visible history around mixed content")
	}
}
