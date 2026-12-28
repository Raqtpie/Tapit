package codex

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"tapit/internal/agents"
	"tapit/protocol/question"
)

// Asynchronous questions are typed agentMessage items. They have no server
// request ID. Only an answer to the active turn may be sent via turn/steer.
type asyncQuestion struct {
	Title   string
	Options []string
}
type asyncReply struct {
	ID       string `json:"questionItemId"`
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

const (
	beginReplies = "<send_user_message_question_reply>"
	endReplies   = "</send_user_message_question_reply>"
)

func asyncID(itemID, index string) string {
	if strings.ContainsAny(itemID, "\r\n\t") {
		return ""
	}
	i, err := strconv.Atoi(index)
	if err != nil || i < 0 {
		return ""
	}
	b, _ := json.Marshal([]any{"request_user_input_async", itemID, i})
	return string(b)
}

func replies(it item) []asyncReply {
	if it.Type != "userMessage" || len(it.Content) != 1 || it.Content[0].Type != "text" {
		return nil
	}
	raw := strings.TrimSpace(it.Content[0].Text)
	if len(raw) > 128<<10 || !strings.HasPrefix(raw, beginReplies) || !strings.HasSuffix(raw, endReplies) {
		return nil
	}
	data := []byte(strings.TrimSpace(raw[len(beginReplies) : len(raw)-len(endReplies)]))
	var out []asyncReply
	if json.Unmarshal(data, &out) != nil {
		var one asyncReply
		if json.Unmarshal(data, &one) != nil {
			return nil
		}
		out = []asyncReply{one}
	}
	for _, r := range out {
		if r.ID == "" || r.Question == "" || r.Answer == "" {
			return nil
		}
	}
	return out
}

func (i item) asyncQuestion() bool {
	return i.Type == "agentMessage" && i.Delivery == "async" && len(i.Questions) > 0
}

// A blocking approval can replay before thread/turns/list completes, setting
// turnID without replaying earlier async items. Merge only the live turn and
// never overwrite a newer turn or an approval already on the subscription.
func (s *state) restoreAsyncQuestions(instance, threadID string, t turn) {
	if s.status != "running" || t.Status != "inProgress" || s.turnID != t.ID {
		return
	}
	for _, it := range t.Items {
		s.asyncItem(instance, threadID, it)
	}
}

// Use only structured native questions. A Markdown list in an ordinary
// message, and even a user message quoting a question, cannot create a card.
func (s *state) asyncItem(instance, threadID string, it item) {
	if s.status != "running" {
		return
	}
	if it.Type == "userMessage" {
		answers := replies(it)
		if len(answers) == 0 {
			return
		}
		// A peer may answer after the history read was taken but before
		// its response arrived. Keep only IDs until this replay finishes.
		if s.replaying {
			if s.replayAnswers == nil {
				s.replayAnswers = make(map[string]bool)
			}
			for _, a := range answers {
				if len(a.ID) <= 512 && len(s.replayAnswers) < 128 {
					s.replayAnswers[a.ID] = true
				}
			}
		}
		for _, p := range s.questions {
			if !p.async || p.sent {
				continue
			}
			remaining := slices.DeleteFunc(slices.Clone(p.card.Questions), func(q question.Question) bool {
				for _, a := range answers {
					if a.ID == asyncID(p.card.CallID, q.ID) || a.ID == p.card.CallID {
						return true
					}
				}
				return false
			})
			if len(remaining) != len(p.card.Questions) {
				p.card.QuestionID = uuid.NewString()
				p.card.Questions = remaining
				p.sent = len(remaining) == 0
			}
		}
		return
	}
	if !it.asyncQuestion() || it.ID == "" || len(it.Questions) > 8 || len(s.questions) >= 12 {
		return
	}
	for _, p := range s.questions {
		if p.card.CallID == it.ID {
			return
		}
	}
	card := question.Request{Ref: question.Ref{InstanceID: instance, QuestionID: uuid.NewString(), CallID: it.ID, TurnID: s.turnID, SessionID: prefix + threadID}}
	for i, q := range it.Questions {
		if len(q.Title) > 512 || len(q.Options) > 32 || len(asyncID(it.ID, strconv.Itoa(i))) > 512 {
			return
		}
		row := question.Question{ID: strconv.Itoa(i), Question: q.Title, Options: []question.Option{}, AllowCustom: true}
		for _, o := range q.Options {
			row.Options = append(row.Options, question.Option{Label: o})
		}
		card.Questions = append(card.Questions, row)
	}
	if card.Valid() {
		p := &pendingQuestion{card: card, async: true}
		if s.replaying && len(s.replayAnswers) != 0 {
			// A bounded set covers the 12 tracked cards of up to 8 items.
			// With an ambiguous overflow leave the request on the host.
			p.card.Questions = slices.DeleteFunc(p.card.Questions, func(q question.Question) bool {
				return len(s.replayAnswers) >= 128 || s.replayAnswers[it.ID] || s.replayAnswers[asyncID(it.ID, q.ID)]
			})
			p.sent = len(p.card.Questions) == 0
		}
		s.questions = append(s.questions, p)
	}
}

// The desktop and phone can both answer an in-flight item. Reconcile
// against the latest typed history before claiming it. Do not start a new
// turn if it has already ended, even when an answer was partially entered.
func (c *client) steerAnswer(ctx context.Context, id string, v question.Answer, card question.Request) error {
	page, err := c.turns(ctx, id, 1, "")
	if err != nil {
		return err
	}
	if len(page.Data) != 1 || page.Data[0].ID != v.TurnID || page.Data[0].Status != "inProgress" {
		return agents.ErrQuestionUnavailable
	}
	live := state{turnID: v.TurnID, status: "running"}
	for _, it := range page.Data[0].Items {
		live.asyncItem(c.instance, id, it)
	}
	if !slices.ContainsFunc(live.questions, func(q *pendingQuestion) bool {
		return !q.sent && q.card.CallID == card.CallID && reflect.DeepEqual(q.card.Questions, card.Questions)
	}) {
		return agents.ErrQuestionUnavailable
	}
	messages := make([]asyncReply, 0, len(card.Questions))
	for _, q := range card.Questions {
		for _, a := range v.Answers {
			if a.ID != q.ID {
				continue
			}
			value := a.Custom
			if len(a.Selected) == 1 {
				value = q.Options[a.Selected[0]].Label
			}
			messages = append(messages, asyncReply{ID: asyncID(card.CallID, q.ID), Question: q.Question, Answer: value})
		}
	}
	b, err := json.Marshal(messages)
	if err != nil {
		return errUnavailable
	}
	// Match the native reply envelope. Keep mentions in model-provided text inert.
	payload := strings.NewReplacer("$", `\u0024`, "@", `\u0040`).Replace(string(b))
	text := beginReplies + "\n" + payload + "\n" + endReplies + "\n"
	c.mu.Lock()
	s := c.states[id]
	if s == nil || s.turnID != v.TurnID || s.status != "running" || s.replaying {
		c.mu.Unlock()
		return agents.ErrQuestionUnavailable
	}
	pending := slices.IndexFunc(s.questions, func(p *pendingQuestion) bool { return p.async && !p.sent && p.card.ValidateAnswer(v) })
	if pending < 0 {
		c.mu.Unlock()
		return agents.ErrQuestionUnavailable
	}
	s.questions[pending].sent = true
	c.mu.Unlock()
	var result struct{ TurnID string }
	params := object{"threadId": id, "expectedTurnId": v.TurnID, "input": []object{{"type": "text", "text": text, "text_elements": []any{}}}}
	if err := c.call(ctx, "turn/steer", params, &result); err != nil || result.TurnID != v.TurnID {
		return errUnavailable
	}
	return nil
}
