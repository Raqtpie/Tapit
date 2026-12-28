//go:build !windows

package cc

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"tapit/internal/agents"
	"tapit/protocol/message"
	"tapit/protocol/question"
	"tapit/protocol/session"
)

func questionFixture(t *testing.T) (*Adapter, *bridge, event, question.Request, question.Answer) {
	t.Helper()
	a, b, v := isolatedScope(t, func(a *Adapter) {
		a.WriteRoot = ""
		a.NativeCreate = false
	})
	v.Turn = &turn{TID: "turn", State: "running"}
	v.Question = &questionReport{DraftID: new(string), TID: v.Turn.TID, Call: "call", Token: "1", Questions: []question.Question{
		{ID: "q0", Header: "Color", Question: "Which color?", AllowCustom: true,
			Options: []question.Option{{Label: "Amber"}, {Label: "Teal"}}},
		{ID: "q1", Header: "Include", Question: "Which sections?", Multiple: true, AllowCustom: true,
			Options: []question.Option{{Label: "Map"}, {Label: "Calendar"}}},
	}}
	b.handle("/poll", v)
	p, err := b.Read(t.Context(), session.Read{SessionID: v.ID, IncludeQuestion: true})
	req, ok := p.(question.Request)
	if err != nil || !ok || !req.Valid() || req.TurnID != v.Turn.TID || req.CallID != v.Question.Call {
		t.Fatal("no valid question", p, err)
	}
	answer := question.Answer{Ref: req.Ref, Answers: []question.Response{
		{ID: "q1", Selected: []int{1, 0}, Custom: "Notes"},
		{ID: "q0", Selected: []int{1}},
	}}
	return a, b, v, req, answer
}

func TestQuestionIsOptInAndSurvivesPhoneReconnect(t *testing.T) {
	a, b, v, req, answer := questionFixture(t)
	if caps := b.Capabilities(); !slices.Contains(caps, "question.answer") || slices.Contains(caps, "approval.decision") {
		t.Fatal(caps)
	}
	if engineActivity(b.live(v.ID)) != session.Pending {
		t.Fatal("missing activity")
	}
	legacy, err := b.Read(t.Context(), session.Read{SessionID: v.ID})
	if d, ok := legacy.(message.Delta); err != nil || !ok || d.State != "running" {
		t.Fatal("legacy reader saw a question", legacy, err)
	}
	_ = b.Close()
	b.handle("/poll", v)
	rt, err := a.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got, err := rt.Read(t.Context(), session.Read{SessionID: v.ID, IncludeQuestion: true})
	if err != nil || !reflect.DeepEqual(got, req) || b.engines[v.ID].job != nil {
		t.Fatal("question was replaced or answered", got, err)
	}
	for _, alter := range []func(*question.Answer){
		func(a *question.Answer) { a.TurnID = "old" },
		func(a *question.Answer) { a.CallID = "different" },
		func(a *question.Answer) { a.InstanceID = "different" },
		func(a *question.Answer) { a.QuestionID = "different" },
		func(a *question.Answer) { a.Answers = a.Answers[:1] },
		func(a *question.Answer) { a.Answers[1].Selected = []int{2} },
		func(a *question.Answer) { a.Answers[1].Custom = "ambiguous" },
	} {
		bad := answer
		bad.Answers = slices.Clone(answer.Answers)
		alter(&bad)
		if !errors.Is(b.Answer(t.Context(), bad), agents.ErrQuestionUnavailable) {
			t.Fatal("accepted mismatched answer")
		}
	}
	if !b.engines[v.ID].canAnswer(answer) {
		t.Fatal("invalid request consumed the question")
	}
}

func TestOnlyLiveModReissuesDraftWithFreshInstance(t *testing.T) {
	a, b, v, initial, _ := questionFixture(t)
	// The next tool invocation gets its own draft identifier.
	v.Question.Token = "2"
	empty := ""
	v.Question.DraftID = &empty
	firstReply, ok := b.handle("/poll", v).(map[string]any)
	id, okID := firstReply["questionDraft"].(string)
	first := b.engines[v.ID].question.req
	if !ok || !okID || id == "" || first.QuestionID != questionDraftPrefix+id || first.QuestionID == initial.QuestionID {
		t.Fatal("missing question-specific draft identity")
	}
	v.Question.DraftID = &id
	b.handle("/poll", v)
	if b.engines[v.ID].question.req.Ref != first.Ref {
		t.Fatal("echo replaced the in-flight reference")
	}
	b = restoredBridge(t, a, v)
	next := b.engines[v.ID].question.req
	if next.QuestionID != first.QuestionID || next.InstanceID == first.InstanceID || next.CallID != first.CallID {
		t.Fatal("restart did not preserve only the draft")
	}
	answer := question.Answer{Ref: first.Ref, Answers: []question.Response{{ID: "q0", Selected: []int{0}}, {ID: "q1", Selected: []int{1}}}}
	if !errors.Is(b.Answer(t.Context(), answer), agents.ErrQuestionUnavailable) {
		t.Fatal("old instance still actionable")
	}
	answer.Ref = next.Ref
	if !b.engines[v.ID].canAnswer(answer) {
		t.Fatal("new question cannot be answered")
	}
	bad := "wrong"
	v.Question.DraftID = &bad
	b.handle("/poll", v)
	if b.engines[v.ID].hasQuestion() {
		t.Fatal("a mutated id kept a live grant")
	}
	b = restoredBridge(t, a, v)
	if b.engines[v.ID].hasQuestion() {
		t.Fatal("invalid id accepted on new bridge")
	}
	v.Question.DraftID = &empty
	v.Question.Token = "3"
	b.handle("/poll", v)
	if !b.engines[v.ID].hasQuestion() || b.engines[v.ID].question.req.QuestionID == first.QuestionID {
		t.Fatal("new prompt inherited an old identity")
	}
}

func queueAnswer(t *testing.T, ctx context.Context, b *bridge, value question.Answer) <-chan error {
	t.Helper()
	ch := make(chan error, 1)
	go func() { ch <- b.Answer(ctx, value) }()
	for i := 0; i < 500; i++ {
		b.mu.Lock()
		queued := b.engines[value.SessionID].job != nil
		b.mu.Unlock()
		if queued {
			return ch
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("no queued answer")
	return nil
}

func TestQuestionAcknowledgmentAndSingleUse(t *testing.T) {
	_, b, v, req, answer := questionFixture(t)
	first := queueAnswer(t, t.Context(), b, answer)
	if !errors.Is(b.Answer(t.Context(), answer), agents.ErrQuestionUnavailable) {
		t.Fatal("competing answer was accepted")
	}
	b.mu.Lock()
	cmd, ok := b.handle("/poll", v).(command)
	_, twice := b.handle("/poll", v).(command)
	v.Key, v.OK = cmd.Key, true
	ack := b.handle("/ack", v)
	b.mu.Unlock()
	if !ok || twice || cmd.Op != "answer" || cmd.Token != v.Question.Token || !reflect.DeepEqual(cmd.Answer, &answer) || ack == nil || <-first != nil {
		t.Fatal("answer did not reach its bound hook exactly once")
	}
	b.handle("/poll", v)
	if !errors.Is(b.Answer(t.Context(), answer), agents.ErrQuestionUnavailable) {
		t.Fatal("replayed answer")
	}
	v.Question.Token = "2"
	b.handle("/poll", v)
	if fresh := b.engines[v.ID].question; fresh == nil || fresh.req.Ref == req.Ref || b.engines[v.ID].canAnswer(answer) {
		t.Fatal("old reply associated with new dialog")
	}
}

func TestQuestionNativeWinAndTransportFailures(t *testing.T) {
	for _, tc := range []string{"native-before", "native-after", "cancelled", "engine-lost"} {
		t.Run(tc, func(t *testing.T) {
			_, b, v, _, answer := questionFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ch := queueAnswer(t, ctx, b, answer)
			if tc == "native-before" {
				v.Question = nil
			}
			b.mu.Lock()
			cmd, dispatched := b.handle("/poll", v).(command)
			switch tc {
			case "native-after":
				v.Key = cmd.Key
				b.handle("/ack", v) // explicit negative response from the Mod
			case "cancelled":
				cancel()
			case "engine-lost":
				b.engines[v.ID].clear()
			}
			b.mu.Unlock()
			err := <-ch
			wantStale := tc == "native-before" || tc == "native-after"
			if dispatched == (tc == "native-before") || err == nil || errors.Is(err, agents.ErrQuestionUnavailable) != wantStale {
				t.Fatal("incorrect answer delivery classification", dispatched, err)
			}
		})
	}
}

func TestQuestionExpiresOnChangeOrInterrupt(t *testing.T) {
	for _, tc := range []string{"closed", "changed", "duplicate-text", "same-turn-finished", "different-turn", "poll-mismatch"} {
		t.Run(tc, func(t *testing.T) {
			_, b, v, _, answer := questionFixture(t)
			e := b.engines[v.ID]
			switch tc {
			case "closed":
				e.question.closed = true
			case "changed":
				v.Question.Questions = slices.Clone(v.Question.Questions)
				v.Question.Questions[0].Question = "Replaced?"
			case "duplicate-text":
				v.Question.Token = "another"
				v.Question.Questions = slices.Clone(v.Question.Questions)
				v.Question.Questions[1].Question = v.Question.Questions[0].Question
			case "same-turn-finished":
				e.update(turn{TID: v.Turn.TID, State: "cancelled"})
			case "different-turn":
				e.update(turn{TID: "other", State: "running"})
			case "poll-mismatch":
				v.Turn = &turn{TID: "other", State: "running"}
			}
			b.handle("/poll", v)
			if e.hasQuestion() || !errors.Is(b.Answer(t.Context(), answer), agents.ErrQuestionUnavailable) {
				t.Fatal("expired or mismatched question was answerable")
			}
		})
	}
}
