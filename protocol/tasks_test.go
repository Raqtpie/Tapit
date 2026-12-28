package protocol

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"tapit/protocol/device"
	"tapit/protocol/session"
)

func TestSuggestedTaskValidation(t *testing.T) {
	task := session.SuggestedTask{ID: "native-id", Title: "下一步", Prompt: "A short description.\nIncludes a second line."}
	for _, actions := range [][]string{nil, {}, {"here"}, {"start", "dismiss"}, {"dismiss", "here", "start"}} {
		task.Actions = actions
		if !task.Valid() || !(&session.Progress{Tasks: []session.SuggestedTask{task}}).Valid() {
			t.Fatalf("valid task refused: %v", actions)
		}
	}
	for _, actions := range [][]string{{"start", "start"}, {"here", "cancel"}, {"dismiss", ""}, {"start", "here", "dismiss", "start"}} {
		task.Actions = actions
		if task.Valid() {
			t.Fatalf("bad actions %v", actions)
		}
	}
	task.Actions = nil
	for _, tc := range []struct {
		field *string
		limit int
	}{{&task.ID, 256}, {&task.Title, 512}, {&task.Prompt, 16 << 10}} {
		old := *tc.field
		*tc.field = strings.Repeat("字", tc.limit/3) + strings.Repeat("a", tc.limit%3)
		if !task.Valid() {
			t.Fatal("refused boundary", tc.limit)
		}
		for _, bad := range []string{*tc.field + "a", "", " \t", "\xff", "a\u202eb", "a\x00b"} {
			*tc.field = bad
			if task.Valid() {
				t.Fatal("accepted malformed value", tc.limit)
			}
		}
		*tc.field = old
	}
	plan := session.Progress{}
	for i := 0; i < session.MaxSuggestedTasks; i++ {
		task.ID = fmt.Sprint(i)
		plan.Tasks = append(plan.Tasks, task)
	}
	if !plan.Valid() {
		t.Fatal("valid count rejected")
	}
	task.ID = "extra"
	plan.Tasks = append(plan.Tasks, task)
	if plan.Valid() {
		t.Fatal("too many tasks")
	}
	plan.Tasks = plan.Tasks[:2]
	plan.Tasks[0].ID = plan.Tasks[1].ID
	if plan.Valid() {
		t.Fatal("duplicate ID")
	}
}

func TestSuggestedTaskOnlyOnNegotiatedClaudeRoute(t *testing.T) {
	offer := HostOffer([]string{"agent.route", "session.task", "session.history"})
	public, ok := HostSnapshot(device.Snapshot{Agents: []device.Agent{
		{Name: "cc", Available: true, Capabilities: offer.Capabilities()},
		{Name: "agy", Available: true, Capabilities: offer.Capabilities()},
		{Name: "codex", Available: true, Capabilities: offer.Capabilities()},
	}}, ClientOffer())
	if !ok {
		t.Fatal("missing snapshot")
	}
	for _, a := range public.Agents {
		if a.Offer.Has("controls", "session.task") != (a.Name == "cc") {
			t.Fatal("wrong public offer", a.Name)
		}
	}
	for _, action := range []string{"here", "start", "dismiss"} {
		task := session.Task{SessionID: "s", ID: "task", Action: action}
		frame := roundTripAgent(t, "cc", task)
		for _, name := range []string{"", "agy", "codex"} {
			if _, err := (Frame{Agent: name, ID: "q", Body: task}).Encode(); err == nil {
				t.Fatal("wrong agent", name)
			}
		}
		for _, caps := range [][]string{{"agent.route"}, {"session.task"}, {"message.send", "agent.route"}} {
			if _, ok := HostRequest(frame, HostOffer(caps)); ok {
				t.Fatal("unnegotiated action")
			}
		}
		q, ok := HostRequest(frame, offer)
		if !ok || *q.(*session.Task) != task {
			t.Fatal("changed action")
		}
		for _, receipt := range []session.Result{{Accepted: true, Code: "submitted"}, {Code: "not_available"}} {
			reply, ok := HostReply(q, receipt, offer)
			if !ok {
				t.Fatal("missing host receipt")
			}
			seen, ok := ClientReply(q, reply, offer)
			if !ok || *seen.(*session.Result) != receipt {
				t.Fatal("changed receipt")
			}
		}
	}
	for _, tc := range []session.Task{
		{SessionID: "s", ID: "task", Action: "accept"},
		{SessionID: "s", ID: "task", Action: ""},
		{SessionID: "s", ID: " ", Action: "here"},
		{SessionID: "s\nq", ID: "task", Action: "here"},
		{SessionID: "s", ID: strings.Repeat("a", 257), Action: "here"},
	} {
		if tc.Valid() {
			t.Fatal("malformed task accepted")
		}
	}
	for _, raw := range []string{
		`{"v":1,"agent":"agy","type":"session.task","id":"r","body":{"session_id":"s","id":"t","action":"here"}}`,
		`{"v":1,"agent":"cc","type":"session.task","id":"r","body":{"session_id":"s","id":"t","action":"start","prompt":"other text"}}`,
		`{"v":1,"agent":"cc","type":"session.task","id":"r","body":{"session_id":"s","id":"t","action":"start","action":"dismiss"}}`,
	} {
		if _, err := Decode([]byte(raw)); err == nil {
			t.Fatal("malformed or misrouted action")
		}
	}
}

func TestSuggestedTaskHistoryIsReadOnlyWithoutActionSupport(t *testing.T) {
	plain := HostOffer([]string{"session.history", "agent.route"})
	control := HostOffer([]string{"session.history", "agent.route", "session.task"})
	q := session.History{SessionID: "s"}
	tasks := []session.SuggestedTask{
		{ID: "task", Title: "提议", Prompt: "描述", Actions: []string{"start", "dismiss"}},
		{ID: "readonly", Title: "另一个", Prompt: "只读"},
	}
	p := session.Page{SessionID: "s", Entries: []session.Entry{
		{Step: 1, Role: "user", Text: "question"},
		{Step: 2, Role: "assistant", Text: "answer", Progress: &session.Progress{Tasks: tasks, Recap: "summary"}},
	}}
	roundTrip(t, p)
	for _, fn := range []func(Payload, Payload, Offer) (Payload, bool){HostReply, ClientReply} {
		for _, offer := range []Offer{plain, control, HostOffer([]string{"session.history", "session.task"})} {
			reply, ok := fn(&q, &p, offer)
			if !ok {
				t.Fatal("lost history")
			}
			row := reply.(*session.Page).Entries[1]
			visible := offer.Has("controls", "session.task") && offer.Has("controls", "agent.route")
			if row.Progress.Recap != "summary" || len(row.Progress.Tasks) != 2 || row.Progress.Tasks[0].Prompt != "描述" || len(row.Progress.Tasks[1].Actions) != 0 ||
				(len(row.Progress.Tasks[0].Actions) != 0) != visible || !reflect.DeepEqual(row.Progress.Tasks[1], tasks[1]) {
				t.Fatal("unexpected projection")
			}
			if !slices.Equal(p.Entries[1].Progress.Tasks[0].Actions, []string{"start", "dismiss"}) {
				t.Fatal("shared task modified")
			}
		}
	}
}
