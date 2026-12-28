// Package question transports explicit answers to a pending user interaction.
// It cannot convey a tool approval, a policy change or a new chat message.
package question

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"tapit/protocol/textsafe"
)

// Ref identifies one exact question set, including the adapter incarnation.
// Never recover a reference by comparing the visible text of two prompts.
type Ref struct {
	QuestionID string `json:"question_id"`
	SessionID  string `json:"session_id"`
	InstanceID string `json:"instance_id"`
	TurnID     string `json:"turn_id"`
	CallID     string `json:"call_id"`
}

func text(s string, max int) bool {
	if len(s) > max || !utf8.ValidString(s) || strings.TrimSpace(s) == "" {
		return false
	}
	return !strings.ContainsFunc(s, textsafe.UnsafeMultiline)
}

func identifier(s string) bool { return text(s, 256) && !strings.ContainsAny(s, "\n\r\t") }
func (v Ref) Valid() bool {
	return identifier(v.QuestionID) && identifier(v.SessionID) && identifier(v.InstanceID) &&
		identifier(v.TurnID) && identifier(v.CallID)
}

type Option struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}
type Question struct {
	ID          string   `json:"id"`
	Header      string   `json:"header,omitempty"`
	Question    string   `json:"question"`
	Multiple    bool     `json:"multiple"`
	AllowCustom bool     `json:"allow_custom"`
	Options     []Option `json:"options"`
}

type Request struct {
	Ref
	Questions []Question `json:"questions"`
}

func (Request) Kind() string { return "question.request" }

const (
	maxQuestions = 8
	maxOptions   = 32
)

func (v Request) Valid() bool {
	if !v.Ref.Valid() || len(v.Questions) == 0 || len(v.Questions) > maxQuestions {
		return false
	}
	ids := map[string]bool{}
	size := 0
	for _, q := range v.Questions {
		if !identifier(q.ID) || ids[q.ID] || !text(q.Question, 8192) || q.Header != "" && !text(q.Header, 512) ||
			q.Options == nil || len(q.Options) > maxOptions || len(q.Options) == 0 && !q.AllowCustom {
			return false
		}
		ids[q.ID] = true
		size += len(q.Question) + len(q.Header)
		labels := map[string]bool{}
		for _, o := range q.Options {
			label := strings.TrimSpace(o.Label)
			if !text(o.Label, 1024) || labels[label] || o.Description != "" && !text(o.Description, 4096) {
				return false
			}
			labels[label] = true
			size += len(o.Label) + len(o.Description)
		}
	}
	return size <= 32768
}

// Selected contains zero-based indices into the host's original ordered list.
// Custom is an explicit free-text answer, never an arbitrary tool argument.
type Response struct {
	ID       string `json:"id"`
	Selected []int  `json:"selected"`
	Custom   string `json:"custom,omitempty"`
}

// A JSON null decoded into a Go int otherwise becomes option zero.
func (v *Response) UnmarshalJSON(data []byte) error {
	var raw struct {
		ID       string `json:"id"`
		Selected []*int `json:"selected"`
		Custom   string `json:"custom"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		return err
	}
	if raw.Selected == nil || len(raw.Selected) > maxOptions {
		return errors.New("invalid question selection")
	}
	*v = Response{ID: raw.ID, Custom: raw.Custom, Selected: make([]int, len(raw.Selected))}
	for i, index := range raw.Selected {
		if index == nil {
			return errors.New("missing question selection")
		}
		v.Selected[i] = *index
	}
	return nil
}

type Answer struct {
	Ref
	Answers []Response `json:"answers"`
}

func (Answer) Kind() string { return "question.answer" }
func (v Answer) Valid() bool {
	if !v.Ref.Valid() || len(v.Answers) == 0 || len(v.Answers) > maxQuestions {
		return false
	}
	ids := map[string]bool{}
	for _, a := range v.Answers {
		if !identifier(a.ID) || ids[a.ID] || a.Selected == nil || len(a.Selected) > maxOptions ||
			(len(a.Selected) == 0 && a.Custom == "") || a.Custom != "" && !text(a.Custom, 2000) {
			return false
		}
		ids[a.ID] = true
		var seen [maxOptions]bool
		for _, i := range a.Selected {
			if i < 0 || i >= len(seen) || seen[i] {
				return false
			}
			seen[i] = true
		}
	}
	return true
}

// ValidateAnswer checks against the pending host request, never client-supplied
// options. All questions are answered together or none are submitted.
func (v Request) ValidateAnswer(answer Answer) bool {
	if v.Ref != answer.Ref || len(v.Questions) != len(answer.Answers) || !v.Valid() || !answer.Valid() {
		return false
	}
	byID := make(map[string]Question, len(v.Questions))
	for _, q := range v.Questions {
		byID[q.ID] = q
	}
	for _, a := range answer.Answers {
		q, ok := byID[a.ID]
		if !ok || a.Custom != "" && !q.AllowCustom {
			return false
		}
		n := len(a.Selected)
		if a.Custom != "" {
			n++
		}
		if !q.Multiple && n != 1 {
			return false
		}
		for _, i := range a.Selected {
			if i >= len(q.Options) || a.Custom != "" && strings.TrimSpace(a.Custom) == strings.TrimSpace(q.Options[i].Label) {
				return false
			}
		}
	}
	return true
}
