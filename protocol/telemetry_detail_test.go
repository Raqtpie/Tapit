package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestStepDetailWireSchema(t *testing.T) {
	base := TurnStep{SessionID: "s", TurnID: "t", StepID: "one", Sequence: 1, Type: "tool", Tool: "command", Status: "completed"}
	for _, tc := range []struct {
		tool, summary, command, output string
		truncated                      bool
	}{
		{"command", "", "echo probe", "probe\n", false},
		{"command", "", "git status", "", false},
		{"command", "", "", "public result", true},
		{"read", "src/demo.go:4-5", "", "\t<&>\n引号 \"示例\"\n", true},
		{"read", "README.md", "", "line 1", false},
		{"read", "src/示例.go:1", "", "原文", false},
	} {
		p := base
		p.Tool, p.Summary = tc.tool, tc.summary
		before, _ := json.Marshal(p)
		p.Command, p.Output, p.Truncated = tc.command, tc.output, tc.truncated
		after, _ := json.Marshal(p)
		if len(after)-len(before) != p.DetailBytes() {
			t.Fatal("wrong encoded detail size", tc.tool)
		}
		roundTrip(t, SessionSteps{SessionID: "s", TurnID: "t", Steps: []TurnStep{p}})
	}
	bad := []func(*TurnStep){
		func(s *TurnStep) { s.Truncated = true },
		func(s *TurnStep) { s.Type, s.Tool, s.Summary, s.Command = "summary", "", "note", "echo probe" },
		func(s *TurnStep) { s.Tool, s.Output = "other", "extra" },
		func(s *TurnStep) { s.Tool, s.Summary, s.Command = "read", "demo.go", "echo probe" },
		func(s *TurnStep) { s.Command = strings.Repeat("a", MaxStepCommandBytes+1) },
		func(s *TurnStep) { s.Output = strings.Repeat("测", MaxStepOutputBytes/3+1) },
		func(s *TurnStep) { s.Output = "x\x00" },
		func(s *TurnStep) { s.Output = "\t  " },
		func(s *TurnStep) { s.Command = "\n " },
	}
	for i, change := range bad {
		s := base
		change(&s)
		if s.Valid() {
			t.Fatalf("accepted invalid detail %d", i)
		}
	}
	for _, summary := range []string{"", "/private/test", "../file", "src/./test", "dir//test", "file:1-0", "file:2-1", "file:", "file:0", "file:2:3", "C:\\folder\\file", "~/tmp", "./bad", "foo\nbar"} {
		s := base
		s.Tool, s.Summary, s.Output = "read", summary, "result"
		if s.Valid() {
			t.Errorf("accepted invalid read label %q", summary)
		}
	}
}

func TestStepSnapshotChecksEncodedDetailBudget(t *testing.T) {
	s := TurnStep{SessionID: "s", TurnID: "t", StepID: "one", Sequence: 1, Type: "tool", Tool: "command", Status: "completed",
		Command: "echo demo", Output: strings.Repeat("&", MaxStepOutputBytes)}
	if !s.Valid() || s.DetailBytes() <= MaxStepDetailBytes {
		t.Fatal("expected escaped bytes to exceed budget")
	}
	page := SessionSteps{SessionID: "s", TurnID: "t", Steps: []TurnStep{s}}
	if page.Valid() {
		t.Fatal("accepted over-budget details")
	}
	page.Steps[0].Output = strings.Repeat("x", MaxStepOutputBytes)
	roundTrip(t, page)
}
