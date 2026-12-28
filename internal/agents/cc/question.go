package cc

import (
	"context"
	"encoding/json"
	"reflect"

	"github.com/google/uuid"

	"tapit/internal/agents"
	"tapit/protocol/question"
)

// Only the Mod handling the live native tool call can publish this report.
// The local token distinguishes repeated invocations, even with identical text.
type questionReport struct {
	TID, Call, Token string
	DraftID          *string
	Questions        []question.Question
}

// A live Mod keeps one opaque question ID in memory while AskUserQuestion
// is awaiting input. This identifies a draft only. The bridge always issues
// a new instance ID and validates the entire reference after a restart.
const questionDraftPrefix = "ccq-"

func questionID(r *questionReport) string {
	if r.DraftID == nil {
		return ""
	}
	if *r.DraftID == "" {
		return questionDraftPrefix + uuid.NewString()
	}
	id, err := uuid.Parse(*r.DraftID)
	if err != nil || id.Version() != 4 || id.Variant() != uuid.RFC4122 || id.String() != *r.DraftID {
		return ""
	}
	return questionDraftPrefix + id.String()
}

type pendingQuestion struct {
	req    question.Request
	token  string
	closed bool
}

func (e *engine) observeQuestion(v event) {
	r := v.Question
	// A late heartbeat for a spent callback must not mint another reference
	// after a heartbeat without a question. A different native token still
	// starts a new prompt, including within the same turn.
	if r == nil && e.question != nil && e.question.closed && e.current.State == "running" && e.current.TID == e.question.req.TurnID {
		return
	}
	if r == nil || r.Token == "" || len(r.Token) > 128 ||
		v.Turn == nil || v.Turn.State != "running" || v.Turn.TID != r.TID ||
		e.current.State != "running" || r.TID != e.current.TID {
		e.question = nil
		return
	}
	if prev := e.question; prev != nil && prev.token == r.Token && prev.req.CallID == r.Call && prev.req.TurnID == r.TID {
		if !reflect.DeepEqual(prev.req.Questions, r.Questions) ||
			r.DraftID == nil || *r.DraftID != "" && questionID(r) != prev.req.QuestionID {
			prev.closed = true
		}
		return // The live native prompt owns the lifetime. Never reopen a spent request.
	}
	e.question = nil
	req := question.Request{Ref: question.Ref{
		QuestionID: questionID(r), InstanceID: uuid.NewString(), SessionID: v.ID, TurnID: r.TID, CallID: r.Call,
	}, Questions: r.Questions}
	if req.QuestionID == "" || !req.Valid() || len(req.Questions) > 4 {
		return
	}
	seen := map[string]bool{}
	for _, q := range req.Questions {
		// Claude keys its answer map by the full question text.
		if seen[q.Question] || len(q.Options) < 2 || len(q.Options) > 4 {
			return
		}
		seen[q.Question] = true
	}
	if raw, err := json.Marshal(req); err != nil || len(raw) >= 60000 {
		return
	}
	e.question = &pendingQuestion{req: req, token: r.Token}
}

func (e *engine) hasQuestion() bool {
	q := e.question
	return q != nil && e.current.State == "running" && e.current.TID == q.req.TurnID && !q.closed
}

func (e *engine) canAnswer(v question.Answer) bool {
	return e.hasQuestion() && e.question.req.ValidateAnswer(v)
}

// The actual hook races the native dialog. A phone answer is successful only
// after the Mod confirms that it won for this precise invocation.
func (b *bridge) Answer(ctx context.Context, v question.Answer) error {
	if !v.Valid() {
		return agents.ErrQuestionUnavailable
	}
	_, err := b.call(ctx, v.SessionID, command{Op: "answer", TID: v.TurnID, Answer: &v})
	return err
}
