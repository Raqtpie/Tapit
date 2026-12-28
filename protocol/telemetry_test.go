package protocol

import (
	"reflect"
	"strings"
	"testing"

	"tapit/protocol/message"
	"tapit/protocol/session"
)

func TestTelemetryIsNegotiatedPerReader(t *testing.T) {
	step := TurnStep{SessionID: "s", TurnID: "t", StepID: "one", Sequence: 1, Type: "tool", Tool: "read", Status: "running"}
	n := int64(12)
	zero := 0
	for _, tc := range []struct {
		feature     string
		read, reply Payload
	}{
		{"step", StepsRead{SessionID: "s", TurnID: "t"}, SessionSteps{SessionID: "s", TurnID: "t", Steps: []TurnStep{step}}},
		{"step", StepsRead{SessionID: "s", TurnID: "t"}, SessionSteps{SessionID: "s", TurnID: "t", Steps: []TurnStep{}}},
		{"context", ContextRead{SessionID: "s"}, SessionContext{SessionID: "s", UsedTokens: &n}},
		{"changes", ChangesRead{SessionID: "s", Scope: "turn", TurnID: "t"}, SessionChanges{
			SessionID: "s", Scope: "turn", TurnID: "t", Files: []ChangedFile{{Path: "dir/示例.go", Kind: "add", Del: &zero}}, Next: "next",
		}},
		{"changes", ChangesRead{SessionID: "s", Scope: "branch", Cursor: "next"}, SessionChanges{
			SessionID: "s", Scope: "branch", Branch: "feature/name", Files: []ChangedFile{},
		}},
		{"changes", ChangesRead{SessionID: "s", Scope: "branch"}, SessionChanges{SessionID: "s", Scope: "workspace", Files: []ChangedFile{}}},
		{"changes", ChangesRead{SessionID: "s"}, SessionChanges{SessionID: "s", Scope: "workspace", Files: []ChangedFile{}}},
	} {
		capability := "session." + tc.feature
		o := Negotiate(ClientOffer(), HostOffer([]string{capability}))
		if !o.Has("telemetry", tc.feature) || !reflect.DeepEqual(o.Capabilities(), []string{capability}) ||
			!o.SupportsExtension(tc.read) || !o.SupportsExtension(tc.reply) {
			t.Fatal("lost feature", capability)
		}
		q, ok := HostRequest(roundTrip(t, tc.read), o)
		if !ok || !reflect.DeepEqual(q, pointer(tc.read)) {
			t.Fatalf("changed request %T", tc.read)
		}
		out, ok := HostReply(q, tc.reply, o)
		if !ok {
			t.Fatalf("missing response %T", tc.reply)
		}
		got, ok := ClientReply(q, roundTrip(t, out), o)
		if !ok || !reflect.DeepEqual(got, pointer(tc.reply)) {
			t.Fatalf("altered response %T", tc.reply)
		}
		if _, ok := HostRequest(tc.reply, o); ok {
			t.Fatal("a reply was accepted as a command")
		}
		older := HostOffer([]string{"session.read", "session.timing", "approval.changes"})
		if _, ok := HostRequest(tc.read, older); ok {
			t.Fatal("unnegotiated request accepted")
		}
		for _, check := range []func(Payload, Payload, Offer) (Payload, bool){HostReply, ClientReply} {
			if _, ok := check(q, tc.reply, older); ok {
				t.Fatal("unnegotiated data accepted")
			}
			if _, ok := check(q, session.Result{Code: "not_available"}, o); !ok {
				t.Fatal("missing-data receipt rejected")
			}
		}
	}
}

func TestTelemetryRepliesStayInScope(t *testing.T) {
	tokens := int64(1)
	steps := StepsRead{SessionID: "s", TurnID: "t"}
	turn := ChangesRead{SessionID: "s", Scope: "turn", TurnID: "t"}
	workspace := SessionChanges{SessionID: "s", Scope: "workspace", Files: []ChangedFile{}}
	for _, tc := range []struct{ request, reply Payload }{
		{steps, SessionSteps{SessionID: "x", TurnID: "t", Steps: []TurnStep{}}},
		{steps, SessionSteps{SessionID: "s", TurnID: "x", Steps: []TurnStep{}}},
		{steps, SessionContext{SessionID: "s", UsedTokens: &tokens}},
		{ContextRead{SessionID: "s"}, SessionContext{SessionID: "x", UsedTokens: &tokens}},
		{turn, SessionChanges{SessionID: "s", Scope: "turn", TurnID: "another", Files: []ChangedFile{}}},
		{turn, workspace},
		{ChangesRead{SessionID: "x", Scope: "workspace"}, workspace},
		{ChangesRead{SessionID: "s", Scope: "branch", Cursor: "next"}, workspace},
		{ChangesRead{SessionID: "s", Scope: "workspace"}, SessionChanges{SessionID: "s", Scope: "branch", Files: []ChangedFile{}}},
		{ChangesRead{SessionID: "s", Scope: "workspace", Cursor: "stale"}, SessionChanges{
			SessionID: "s", Scope: "workspace", Next: "stale", Files: []ChangedFile{{Path: "demo", Kind: "add"}},
		}},
	} {
		q, r := roundTrip(t, tc.request), roundTrip(t, tc.reply)
		if _, ok := HostReply(q, r, ClientOffer()); ok {
			t.Fatalf("host accepted a mismatched %T", r)
		}
		if _, ok := ClientReply(q, r, ClientOffer()); ok {
			t.Fatalf("client accepted a mismatched %T", r)
		}
	}
}

func TestTelemetryRejectsMalformedSnapshots(t *testing.T) {
	step := TurnStep{SessionID: "s", TurnID: "t", StepID: "id", Sequence: 1, Type: "tool", Tool: "read", Status: "running"}
	for _, tool := range []string{"read", "write", "edit", "search", "command", "web", "agent", "other"} {
		step.Tool = tool
		roundTrip(t, step)
	}
	page := func(items ...TurnStep) SessionSteps {
		return SessionSteps{SessionID: "s", TurnID: "t", Steps: items}
	}
	change := func(fn func(*TurnStep)) TurnStep {
		s := step
		fn(&s)
		return s
	}
	other := change(func(s *TurnStep) { s.StepID, s.Sequence = "other", 2 })
	tooMany := make([]TurnStep, MaxTurnSteps+1)
	for i := range tooMany {
		tooMany[i] = step
		tooMany[i].StepID, tooMany[i].Sequence = string(rune('一'+i)), int64(i+1)
	}
	roundTrip(t, page(tooMany[:MaxTurnSteps]...))
	negative, unsafe := -1, int64(maxTelemetryInteger+1)
	bad := []Payload{
		StepsRead{SessionID: "s"}, StepsRead{SessionID: "s", TurnID: "idle"}, page(), page(tooMany...),
		page(step, change(func(s *TurnStep) { s.Sequence = 2 })), page(other, step),
		page(step, change(func(s *TurnStep) { s.StepID = "other" })),
		page(change(func(s *TurnStep) { s.TurnID = "another" })),
		page(change(func(s *TurnStep) { s.SessionID = "other" })),
		change(func(s *TurnStep) { s.Summary = strings.Repeat("字", MaxStepSummaryBytes/3+1) }),
		change(func(s *TurnStep) { s.Summary = "unsafe\u202e" }),
		change(func(s *TurnStep) { s.Type, s.Tool, s.Summary = "summary", "", " " }),
		change(func(s *TurnStep) { s.Tool = "raw_host_tool" }),
		change(func(s *TurnStep) { s.Status = "unknown" }),
		change(func(s *TurnStep) { s.Sequence = unsafe }),
		change(func(s *TurnStep) { s.DurationMS = &unsafe }),
		SessionContext{SessionID: "s", UsedTokens: &unsafe},
		ChangesRead{SessionID: "s", Scope: "turn"}, ChangesRead{SessionID: "s", Scope: "turn", TurnID: "idle"},
		ChangesRead{SessionID: "s", Scope: "branch", TurnID: "t"}, ChangesRead{SessionID: "s", Scope: "all"},
		SessionChanges{SessionID: "s", Scope: "workspace", TurnID: "t", Files: []ChangedFile{}},
		SessionChanges{SessionID: "s", Scope: "branch", Branch: "/root/private", Files: []ChangedFile{}},
		SessionChanges{SessionID: "s", Files: []ChangedFile{{Path: "a", Kind: "add", Add: &negative}}},
		SessionChanges{SessionID: "s", Files: []ChangedFile{{Path: "a", Kind: "add", Del: &negative}}},
	}
	for _, path := range []string{".", "..", "dir/..", "dir/./file", "a//b", "/etc/example", "C:/Users/file", "..\\file", "a\nfile"} {
		bad = append(bad, SessionChanges{SessionID: "s", Files: []ChangedFile{{Path: path, Kind: "update"}}})
	}
	for i, p := range bad {
		if p.Valid() {
			t.Fatalf("invalid payload accepted at %d (%T)", i, p)
		}
	}
}

func TestSteerIsSeparateFromSend(t *testing.T) {
	m := message.Steer{SessionID: "s", TurnID: "t", Text: "Use this hint"}
	o := HostOffer([]string{"message.steer"})
	q, ok := HostRequest(roundTrip(t, m), o)
	if !ok || !reflect.DeepEqual(q, &m) {
		t.Fatal("incorrect steer command")
	}
	if _, ok := HostRequest(m, HostOffer([]string{"message.send"})); ok {
		t.Fatal("send alone allowed steering")
	}
	if _, ok := HostRequest(message.Send{SessionID: "s", Text: m.Text}, o); ok {
		t.Fatal("steer alone allowed sending a new turn")
	}
	for _, field := range []string{"model", "effort", "path", "tool_input", "approval"} {
		data := []byte(`{"v":1,"id":"q","agent":"demo","type":"message.steer","body":{"session_id":"s","turn_id":"t","text":"test","` + field + `":"unexpected"}}`)
		if _, err := Decode(data); err == nil {
			t.Fatalf("accepted unexpected %s", field)
		}
	}
}
