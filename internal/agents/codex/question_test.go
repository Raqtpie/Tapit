package codex

import (
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"tapit/internal/agents"
	"tapit/protocol/message"
	"tapit/protocol/question"
	"tapit/protocol/session"
)

func codedQuestion(c *client, other, secret bool) {
	sendEvent(c, "item/tool/requestUserInput", object{"threadId": tid, "turnId": "now", "itemId": "fmt", "questions": []object{
		{"id": "format", "question": "Format?", "isOther": other, "isSecret": secret, "options": []object{{"label": "Markdown"}, {"label": "Text"}}},
		{"id": "color", "question": "Color?", "isOther": true, "options": nil},
	}}, "0")
}
func asked(t *testing.T) (*client, *state, question.Answer) {
	t.Helper()
	c, s := example(t)
	c.cfg.Commands = false
	c.cfg.WriteRoot = ""
	s.syncTurn(turn{ID: "now", Status: "inProgress"})
	codedQuestion(c, true, false)
	codedQuestion(c, true, false)
	if len(s.questions) != 1 || len(s.pending) > 0 {
		t.Fatal("duplicate or misclassified request")
	}
	req := session.Read{SessionID: prefix + tid}
	v, e := c.Read(t.Context(), req)
	if _, ok := v.(message.Delta); !ok || e != nil {
		t.Fatal("legacy client received new frame", v, e)
	}
	req.IncludeQuestion = true
	v, e = c.Read(t.Context(), req)
	q, ok := v.(question.Request)
	if !ok || e != nil || q.Questions[0].Multiple || !q.Questions[1].AllowCustom {
		t.Fatal(v, e)
	}
	return c, s, question.Answer{Ref: q.Ref, Answers: []question.Response{
		{ID: "color", Custom: "Ocean", Selected: []int{}}, {ID: "format", Selected: []int{1}},
	}}
}
func TestSteeringPendingQuestionTracksUnansweredItems(t *testing.T) {
	_, s, _ := asked(t)
	pending := s.questions[0]
	answered := &pendingQuestion{async: true, sent: true, card: pending.card}
	s.questions = append([]*pendingQuestion{answered}, s.questions...)
	if s.openQuestion() != pending {
		t.Fatal("earlier answered item hid a live question")
	}
	pending.sent = true
	if s.openQuestion() != nil || len(s.questions) != 2 {
		t.Fatal("answered items should only prevent repeat answers")
	}
}

func TestQuestionConcurrentReply(t *testing.T) {
	c, s, a := asked(t)
	var wg sync.WaitGroup
	var count atomic.Int32
	for range 8 {
		wg.Go(func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			msg, err := s.takeAnswer(a)
			if errors.Is(err, agents.ErrQuestionUnavailable) {
				return
			}
			if err != nil {
				t.Error(err)
				return
			}
			count.Add(1)
			b, _ := json.Marshal(msg)
			if string(b) != `{"id":0,"result":{"answers":{"color":{"answers":["Ocean"]},"format":{"answers":["Text"]}}}}` {
				t.Error(string(b))
			}
		})
	}
	wg.Wait()
	if count.Load() != 1 {
		t.Fatalf("answers sent %d times", count.Load())
	}
}
func TestQuestionDesktopWinsOrTurnChanges(t *testing.T) {
	for _, op := range []string{"serverRequest/resolved", "turn/completed", "turn/started", "item/completed"} {
		c, s, a := asked(t)
		tr := turn{ID: "now", Status: "completed"}
		if op == "turn/started" {
			tr = turn{ID: "next", Status: "inProgress"}
		}
		sendEvent(c, op, object{"threadId": tid, "turnId": "now", "turn": tr, "item": item{ID: "fmt"}, "requestId": 0}, "")
		if _, e := s.takeAnswer(a); !errors.Is(e, agents.ErrQuestionUnavailable) {
			t.Fatal(op)
		}
	}
}
func TestSecretOrPrivilegedQuestionStaysLocal(t *testing.T) {
	c, s := example(t)
	s.syncTurn(turn{ID: "now", Status: "inProgress"})
	codedQuestion(c, false, false)
	codedQuestion(c, true, true)
	if len(s.questions) != 0 || len(s.pending) != 0 {
		t.Fatal("exposed protected input")
	}
}
func TestAsyncTypedItemsOnly(t *testing.T) {
	c, s := example(t)
	s.syncTurn(turn{ID: "now", Status: "inProgress"})
	text := "Which one?\n- A\n- B"
	prompt := item{ID: "bg", Type: "agentMessage", Text: text, Delivery: "async", Questions: []asyncQuestion{{Title: "Which one?", Options: []string{"A", "B"}}, {Title: "Why?"}}}
	send := func(it item) {
		sendEvent(c, "item/completed", object{"threadId": tid, "turnId": "now", "item": it}, "")
	}
	send(item{Type: "agentMessage", ID: "plain", Text: text})
	if len(s.questions) > 0 {
		t.Fatal("acted on plain text")
	}
	c, s = example(t)
	s.syncTurn(turn{ID: "now", Status: "inProgress"})
	send(prompt)
	send(prompt)
	if len(s.questions) != 1 || !s.questions[0].async || s.text != "" {
		t.Fatal("async item not isolated")
	}
	old := s.questions[0].card.QuestionID
	answer := func(id string) {
		data, _ := json.Marshal([]asyncReply{{ID: asyncID("bg", id), Question: "sample", Answer: "B"}})
		send(item{Type: "userMessage", ID: "reply", Content: []struct{ Type, Text string }{{"text", beginReplies + string(data) + endReplies}}})
	}
	answer("0")
	q := s.questions[0]
	if q.card.QuestionID == old || len(q.card.Questions) != 1 || q.card.Questions[0].ID != "1" {
		t.Fatal("partial response stale")
	}
	answer("1")
	send(prompt)
	if !q.sent || len(s.questions) != 1 {
		t.Fatal("replayed closed question")
	}
	send(item{ID: "final", Type: "agentMessage", Text: "Recorded"})
	if s.text != "Recorded" {
		t.Fatal("duplicated question in final message")
	}
}

func TestAsyncReplayMergesWithLiveRequests(t *testing.T) {
	for _, gate := range []string{"file", "question"} {
		t.Run(gate, func(t *testing.T) {
			c, s := example(t)
			s.replaying = true
			if gate == "file" {
				sendEvent(c, "item/fileChange/requestApproval", object{"threadId": tid, "turnId": "now", "itemId": "file"}, "17")
			} else {
				codedQuestion(c, true, false)
			}
			if s.turnID != "now" || s.status != "running" {
				t.Fatal("gate did not open the subscription")
			}
			// This reply reaches the subscription before the older turns/list
			// result. Keep only the second question with its original index.
			msg := asyncReplyItem(t, "decision", 0)
			sendEvent(c, "item/started", object{"threadId": tid, "turnId": "now", "item": msg}, "")
			sendEvent(c, "item/completed", object{"threadId": tid, "turnId": "now", "item": msg}, "")
			ask := item{Type: "agentMessage", ID: "decision", Delivery: "async", Questions: []asyncQuestion{{Title: "Format?", Options: []string{"A", "B"}}, {Title: "Color?"}}}
			saved := turn{ID: "now", Status: "inProgress", Items: []item{ask, ask}}
			s.restoreAsyncQuestions(c.instance, tid, saved)
			s.restoreAsyncQuestions(c.instance, tid, saved)
			c.finishReplay(s, page[turn]{})
			if s.replaying || s.replayAnswers != nil {
				t.Fatal("replay markers retained")
			}
			if gate == "question" {
				if len(s.questions) != 2 || s.questions[0].async {
					t.Fatal("synchronous question lost or reordered")
				}
				sendEvent(c, "serverRequest/resolved", object{"threadId": tid, "requestId": 0}, "")
			}
			if len(s.questions) != 1 {
				t.Fatal("duplicate or missing async item", len(s.questions))
			}
			q := s.questions[0]
			if !q.async || q.sent || len(q.card.Questions) != 1 || q.card.Questions[0].ID != "1" || q.card.Questions[0].Question != "Color?" {
				t.Fatal("stale or renumbered replay")
			}
		})
	}
}

func asyncReplyItem(t *testing.T, call string, index int) item {
	t.Helper()
	id, _ := json.Marshal([]any{"request_user_input_async", call, index})
	input, _ := json.Marshal([]asyncReply{{ID: string(id), Question: "Format?", Answer: "A"}})
	return item{Type: "userMessage", ID: "answer", Content: []struct{ Type, Text string }{{"text", beginReplies + string(input) + endReplies}}}
}

func TestAsyncReplayCannotResurrectClosedOrUnrelatedItems(t *testing.T) {
	for _, scenario := range []string{"terminal history", "different history", "terminal event", "turn changed", "fully answered"} {
		t.Run(scenario, func(t *testing.T) {
			c, s := example(t)
			s.replaying = true
			s.syncTurn(turn{ID: "now", Status: "inProgress"})
			ask := item{Type: "agentMessage", ID: "decision", Delivery: "async", Questions: []asyncQuestion{{Title: "Format?", Options: []string{"A", "B"}}}}
			saved := turn{ID: "now", Status: "inProgress", Items: []item{ask}}
			switch scenario {
			case "terminal history":
				saved.Status = "completed"
			case "different history":
				saved.ID = "old"
			case "terminal event":
				s.syncTurn(turn{ID: "now", Status: "interrupted"})
			case "turn changed":
				s.syncTurn(turn{ID: "new", Status: "inProgress"})
			case "fully answered":
				s.asyncItem(c.instance, tid, asyncReplyItem(t, "decision", 0))
			}
			s.restoreAsyncQuestions(c.instance, tid, saved)
			c.finishReplay(s, page[turn]{})
			if scenario == "fully answered" {
				s.asyncItem(c.instance, tid, ask)
			}
			for _, p := range s.questions {
				if !p.sent {
					t.Fatal("stale question reappeared")
				}
			}
		})
	}
}

func TestHistoryPairsRepliesWithTheirOriginalQuestions(t *testing.T) {
	answers := []asyncReply{{ID: asyncID("earlier", "0"), Question: "Archive or delete?", Answer: "Delete"}, {ID: asyncID("earlier", "1"), Question: "Which one?", Answer: "Only the failed one\nkeep the rest"}}
	data, _ := json.Marshal(answers)
	reply := item{Type: "userMessage", Content: []struct{ Type, Text string }{{"text", beginReplies + string(data) + endReplies}}}
	entries := (turn{Items: []item{{Type: "agentMessage", Text: "An unrelated later question?"}, reply}}).appendHistory(nil, selection{})
	if len(entries) != 2 || entries[0].Text != "Archive or delete?\nDelete\n\nWhich one?\nOnly the failed one\nkeep the rest" || len(entries[0].Replies) != 2 || entries[0].Replies[1].Question != answers[1].Question || entries[0].Replies[1].Answer != answers[1].Answer {
		t.Fatal(entries)
	}
	reply.Content[0].Text = "quoting: " + reply.Content[0].Text
	if e, _ := textEntry(reply, selection{}); len(e.Replies) > 0 || e.Text != reply.Content[0].Text {
		t.Fatal("rewrote a user quote")
	}
}
