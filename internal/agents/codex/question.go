package codex

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/google/uuid"
	"tapit/internal/agents"
	"tapit/protocol/question"
)

// Keep the App Server request ID private. A new WebSocket may replay that ID,
// so it is never a durable identifier or sufficient authority to reply.
type pendingQuestion struct {
	id    json.RawMessage
	card  question.Request
	sent  bool
	async bool
}

// Answered async items remain in this turn to suppress duplicate delivery.
// Use the same pending state for the chat, sidebar and turn steering.
func (s *state) openQuestion() *pendingQuestion {
	for _, p := range s.questions {
		if !p.sent && p.card.TurnID == s.turnID {
			return p
		}
	}
	return nil
}

type inputQuestion struct {
	ID, Header, Question string
	IsOther, IsSecret    bool
	Options              []struct{ Label, Description string }
}

// App Server also uses this method for app access, connector approval and
// secret input. Only ordinary request_user_input sets isOther on every item.
// Never infer a choice or permission from an option's human-readable label.
func (c *client) receiveQuestion(s *state, p packet, ev notification) {
	if len(p.ID) == 0 || string(p.ID) == "null" || ev.ItemID == "" || len(s.questions) >= 12 {
		return
	}
	for _, r := range s.questions {
		if string(r.id) == string(p.ID) || r.card.CallID == ev.ItemID {
			return
		}
	}
	card := question.Request{Ref: question.Ref{SessionID: prefix + ev.ThreadID, InstanceID: c.instance, TurnID: ev.TurnID, CallID: ev.ItemID, QuestionID: uuid.NewString()}}
	for _, item := range ev.Questions {
		if item.IsSecret || !item.IsOther {
			return
		}
		// The Codex request_user_input spec has mutually exclusive choices.
		// Multiple questions in one request are answered together.
		row := question.Question{ID: item.ID, Header: item.Header, Question: item.Question, AllowCustom: true, Options: []question.Option{}}
		for _, o := range item.Options {
			row.Options = append(row.Options, question.Option{Label: o.Label, Description: o.Description})
		}
		card.Questions = append(card.Questions, row)
	}
	if card.Valid() {
		s.questions = append(s.questions, &pendingQuestion{id: slices.Clone(p.ID), card: card})
	}
}

type inputAnswer struct {
	Answers []string `json:"answers"`
}

func (s *state) takeAnswer(v question.Answer) (object, error) {
	if s == nil || s.status != "running" || s.turnID != v.TurnID || s.replaying {
		return nil, agents.ErrQuestionUnavailable
	}
	for _, q := range s.questions {
		if q.async || q.sent || !q.card.ValidateAnswer(v) {
			continue
		}
		answers := make(map[string]inputAnswer, len(v.Answers))
		for _, a := range v.Answers {
			value := a.Custom
			if len(a.Selected) == 1 {
				for _, item := range q.card.Questions {
					if item.ID == a.ID {
						value = item.Options[a.Selected[0]].Label
						break
					}
				}
			}
			answers[a.ID] = inputAnswer{[]string{value}}
		}
		// Claim before I/O. Never replay after an uncertain write. A desktop
		// response can still win at the server, which owns the final decision.
		q.sent = true
		return object{"id": q.id, "result": object{"answers": answers}}, nil
	}
	return nil, agents.ErrQuestionUnavailable
}

func (c *client) Answer(ctx context.Context, v question.Answer) error {
	if !v.Valid() || v.InstanceID != c.instance {
		return agents.ErrQuestionUnavailable
	}
	id := nativeID(v.SessionID)
	unlock, err := c.sessions.acquire(ctx, id)
	if err != nil {
		return err
	}
	defer unlock()
	p, err := c.validate(ctx, id)
	if err != nil {
		return err
	}
	c.mu.Lock()
	s := c.states[id]
	if s == nil || !s.project.sameBinding(p) {
		c.mu.Unlock()
		return agents.ErrQuestionUnavailable
	}
	for _, q := range s.questions {
		if q.async && !q.sent && q.card.ValidateAnswer(v) {
			card := q.card
			c.mu.Unlock()
			return c.steerAnswer(ctx, id, v, card)
		}
	}
	reply, err := s.takeAnswer(v)
	c.mu.Unlock()
	if err != nil {
		return err
	}
	if !c.connected() {
		return errUnavailable
	}
	return c.write(ctx, reply)
}
