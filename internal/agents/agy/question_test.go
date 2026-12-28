package agy

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"testing"
	"time"

	"tapit/internal/agents"
	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/question"
	"tapit/protocol/session"
)

func TestQuestionWireOptIn(t *testing.T) {
	var r reply
	if err := json.Unmarshal([]byte(`{"ok":true,"data":{"question":{
		"session_id":"s","turn_id":"3","call_id":"call","question_id":"prompt","instance_id":"worker",
		"questions":[
			{"id":"q0","question":"Which?","multiple":false,"allow_custom":true,"options":[{"label":"One"},{"label":"Two"}]},
			{"id":"q1","question":"More?","multiple":true,"allow_custom":true,"options":[]}
		]}}}`), &r); err != nil {
		t.Fatal(err)
	}
	c := &Client{sessionID: "s"}
	read := session.Read{SessionID: "s", IncludeQuestion: true}
	denied := func(q session.Read, v reply) {
		t.Helper()
		if _, err := c.readPayload(q, v); !errors.Is(err, ErrUnavailable) {
			t.Fatal("unexpected question", err)
		}
	}
	if slices.Contains(c.Capabilities(), "question.answer") {
		t.Fatal("worker without capability advertised questions")
	}
	denied(read, r)
	c.QuestionsEnabled = true
	if !slices.Contains(c.Capabilities(), "question.answer") || slices.Contains(c.Capabilities(), "approval.decision") {
		t.Fatal("questions must not grant file approvals")
	}
	denied(session.Read{SessionID: "s"}, r)
	denied(session.Read{SessionID: "another", IncludeQuestion: true}, r)
	mixed := r
	mixed.Data.Approval = &approval.Request{}
	denied(read, mixed)
	mixed = r
	mixed.Data.Delta = &message.Delta{}
	denied(read, mixed)
	got, err := c.readPayload(read, r)
	if err != nil || got != r.Data.Question || got.Kind() != "question.request" {
		t.Fatal("valid question rejected", err)
	}
	answer := question.Answer{Ref: r.Data.Question.Ref, Answers: []question.Response{
		{ID: "q1", Selected: []int{}, Custom: "text"},
		{ID: "q0", Selected: []int{1}},
	}}
	if !r.Data.Question.ValidateAnswer(answer) {
		t.Fatal("question and protocol disagree")
	}
	// Every case rejects locally before any IPC.
	for _, client := range []*Client{{sessionID: "another", QuestionsEnabled: true}, {sessionID: "s"}} {
		if err := client.Answer(t.Context(), answer); !errors.Is(err, agents.ErrQuestionUnavailable) {
			t.Fatal("unavailable target", err)
		}
	}
	answer.Answers[0].Custom = ""
	if err := c.Answer(t.Context(), answer); !errors.Is(err, agents.ErrQuestionUnavailable) {
		t.Fatal("implicit answer", err)
	}
	r.Data.Question.Questions[0].Options[1].Label = "One"
	denied(read, r)
}

func TestQuestionAnswerTransport(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("macOS plugin socket")
	}
	dir, err := os.MkdirTemp("/tmp", "tapit-ask-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	c := &Client{sessionID: "s", socket: filepath.Join(dir, "s"), QuestionsEnabled: true}
	listener, err := net.Listen("unix", c.socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	answer := question.Answer{
		Ref: question.Ref{QuestionID: "prompt", CallID: "c", SessionID: "s", TurnID: "3", InstanceID: "i"},
		Answers: []question.Response{
			{ID: "q0", Selected: []int{}, Custom: "自填"},
			{ID: "q1", Selected: []int{1}},
			{ID: "q2", Selected: []int{1, 0}, Custom: "补充"},
		},
	}
	for _, tc := range []struct {
		response string
		want     error
	}{
		{"", ErrUnavailable}, // Disconnected before acknowledgement.
		{`{"ok":false}`, ErrUnavailable},
		{`{"ok":true,"data":{"unavailable":true}}`, agents.ErrQuestionUnavailable},
		{`{"ok":true,"data":{}}`, nil},
	} {
		done := make(chan error, 1)
		go func() { done <- c.Answer(t.Context(), answer) }()
		if err := listener.(*net.UnixListener).SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
			t.Fatal(err)
		}
		peer, err := listener.Accept()
		if err != nil {
			t.Fatal(err)
		}
		var packet struct {
			Op   string
			Body question.Answer
		}
		// In particular, the plugin requires [] rather than null for a
		// custom-only answer and retains the order of selected options.
		err = json.NewDecoder(peer).Decode(&packet)
		if err != nil || packet.Op != "question.answer" || !reflect.DeepEqual(packet.Body, answer) {
			peer.Close()
			t.Fatal("question reference or selection lost", err)
		}
		if tc.response != "" {
			if _, err := peer.Write([]byte(tc.response + "\n")); err != nil {
				peer.Close()
				t.Fatal(err)
			}
		}
		peer.Close()
		if err := <-done; !errors.Is(err, tc.want) {
			t.Fatalf("got %v, want %v", err, tc.want)
		}
	}
}
