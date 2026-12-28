package question_test

import (
	"reflect"
	"strings"
	"testing"

	"tapit/protocol"
	"tapit/protocol/question"
)

func sample() (question.Request, question.Answer) {
	ref := question.Ref{InstanceID: "plugin", SessionID: "session", CallID: "call", TurnID: "turn", QuestionID: "card"}
	req := question.Request{Ref: ref, Questions: []question.Question{
		{ID: "one", Question: "Format?", Options: []question.Option{{Label: "Text"}, {Label: "HTML"}}},
		{ID: "many", Question: "Include?", Options: []question.Option{{Label: "Maps"}, {Label: "Tables"}}, Multiple: true, AllowCustom: true},
		{ID: "free", Question: "Title?", Options: []question.Option{}, AllowCustom: true},
	}}
	ans := question.Answer{Ref: ref, Answers: []question.Response{
		{ID: "many", Selected: []int{1, 0}, Custom: "Notes"}, {ID: "free", Selected: []int{}, Custom: "周报 🐳"}, {ID: "one", Selected: []int{0}},
	}}
	return req, ans
}
func TestRoundTrip(t *testing.T) {
	req, ans := sample()
	if !req.ValidateAnswer(ans) {
		t.Fatal("valid multi-answer rejected")
	}
	for _, body := range []protocol.Payload{&protocol.ReadResult{Question: &req}, &ans} {
		wire, err := (protocol.Frame{ID: "frame", Body: body}).Encode()
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := protocol.Decode(wire)
		if err != nil || !reflect.DeepEqual(body, decoded.Body) {
			t.Fatal(err, string(wire))
		}
	}
}
func TestBindSelectionToHost(t *testing.T) {
	for label, change := range map[string]func(*question.Answer){
		"other call":    func(a *question.Answer) { a.CallID = "different" },
		"other turn":    func(a *question.Answer) { a.TurnID = "different" },
		"other plugin":  func(a *question.Answer) { a.InstanceID = "different" },
		"other session": func(a *question.Answer) { a.SessionID = "different" },
		"stale":         func(a *question.Answer) { a.QuestionID = "closed" },
		"unknown id":    func(a *question.Answer) { a.Answers[0].ID = "other" },
		"repeated id":   func(a *question.Answer) { a.Answers[0].ID = "one" },
		"missing":       func(a *question.Answer) { a.Answers = a.Answers[:2] },
		"not multiple":  func(a *question.Answer) { a.Answers[2].Selected = []int{0, 1} },
		"extra text": func(a *question.Answer) {
			a.Answers[2] = question.Response{ID: "one", Selected: []int{}, Custom: "other"}
		},
		"empty":       func(a *question.Answer) { a.Answers[1].Custom = "  " },
		"too long":    func(a *question.Answer) { a.Answers[1].Custom = strings.Repeat("字", 667) },
		"control":     func(a *question.Answer) { a.Answers[1].Custom = "\x00a" },
		"bounds":      func(a *question.Answer) { a.Answers[0].Selected = []int{2} },
		"repeated":    func(a *question.Answer) { a.Answers[0].Selected = []int{0, 0} },
		"same custom": func(a *question.Answer) { a.Answers[0].Custom = " Tables " },
		"negative":    func(a *question.Answer) { a.Answers[0].Selected = []int{-1} },
	} {
		r, a := sample()
		change(&a)
		if r.ValidateAnswer(a) {
			t.Error(label)
		}
	}
	req, _ := sample()
	req.Questions[0].Options[1].Label = " Text "
	if req.Valid() {
		t.Fatal("ambiguous label")
	}
}

func TestNoImplicitSelectionOrGrant(t *testing.T) {
	_, a := sample()
	wire, _ := (protocol.Frame{ID: "write", Body: &a}).Encode()
	for _, bad := range []string{`"selected":[null]`, `"selected":null`, `"selected":[0],"choice":"once"`, `"selected":[0],"options":[]`} {
		candidate := strings.Replace(string(wire), `"selected":[0]`, bad, 1)
		if _, err := protocol.Decode([]byte(candidate)); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}
