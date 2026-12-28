package codex

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"unicode/utf8"

	"tapit/protocol"
)

func TestCodexStepDetailUsesOnlyVisibleCompletedOutput(t *testing.T) {
	// The event-only fixture has no App Server to refresh membership.
	// Keep this sequence within one check interval even under race instrumentation.
	synctest.Test(t, checkVisibleCompletedStepDetails)
}

func checkVisibleCompletedStepDetails(t *testing.T) {
	c, s := example(t)
	s.syncTurn(turn{ID: "t", Status: "inProgress"})
	q := protocol.StepsRead{SessionID: prefix + tid, TurnID: "t"}
	emit := func(method string, it object) {
		sendEvent(c, method, object{"threadId": tid, "turnId": "t", "item": it}, "")
	}
	last := func() protocol.TurnStep {
		t.Helper()
		p, e := c.Steps(t.Context(), q)
		if e != nil || !p.Valid() || len(p.Steps) == 0 {
			t.Fatal("invalid steps", e)
		}
		b, _ := json.Marshal(p)
		if strings.Contains(string(b), "DO_NOT_FORWARD") || strings.Contains(string(b), s.project.Dir) {
			t.Fatal("private detail in mobile frame")
		}
		return p.Steps[len(p.Steps)-1]
	}
	cmd := object{"id": "c", "type": "commandExecution", "command": "/bin/zsh -lc 'echo probe'", "status": "inProgress",
		"arguments": "DO_NOT_FORWARD", "aggregatedOutput": "DO_NOT_FORWARD"}
	emit("item/started", cmd)
	sendEvent(c, "item/commandExecution/outputDelta", object{"threadId": tid, "turnId": "t", "itemId": "c", "delta": "DO_NOT_FORWARD"}, "")
	if s := last(); s.Command != "echo probe" || s.Output != "" {
		t.Fatal("raw intermediate output exposed")
	}
	cmd["status"], cmd["aggregatedOutput"] = "completed", "probe\n"
	emit("item/completed", cmd)
	if s := last(); s.Command != "echo probe" || s.Output != "probe\n" {
		t.Fatal("missing public command detail")
	}
	for i, unsafe := range []string{"printenv", "cat .env", "cat /private/tmp/hidden", "echo $HOME", `/bin/sh -c 'bad' extra '`, `{"arguments":"hidden"}`} {
		emit("item/completed", object{"type": "commandExecution", "id": fmt.Sprint(i), "status": "completed", "command": unsafe, "aggregatedOutput": "DO_NOT_FORWARD"})
		if s := last(); s.Command != "" || s.Output != "" {
			t.Fatal("unsupported command leaked")
		}
	}
	emit("item/completed", object{"type": "commandExecution", "id": "unsafe-tail", "status": "completed", "command": "git status", "aggregatedOutput": strings.Repeat("harmless\n", 600) + "password=DO_NOT_FORWARD"})
	if s := last(); s.Command != "git status" || !strings.HasPrefix(s.Output, "harmless\n") || !s.Truncated {
		t.Fatal("lost safe lines before truncation")
	}
	emit("item/completed", object{"type": "mcpToolCall", "id": "other", "status": "completed", "command": "echo DO_NOT_FORWARD", "aggregatedOutput": "DO_NOT_FORWARD"})
	if s := last(); s.Command != "" || s.Output != "" {
		t.Fatal("non-command details exposed")
	}

	// This file never exists. The only source of text is the host result.
	path := filepath.Join(s.project.Dir, "src", "demo.go")
	read := func(id, command, file, output string) protocol.TurnStep {
		emit("item/completed", object{"id": id, "type": "commandExecution", "status": "completed", "command": command,
			"commandActions": []object{{"type": "read", "path": file}}, "aggregatedOutput": output})
		return last()
	}
	if d := read("read", `/bin/zsh -c "sed -n '3,9p' src/demo.go"`, path, "three\nfour"); d.Tool != "read" || d.Command != "" || d.Output != "three\nfour" || d.Summary != "src/demo.go:3-4" {
		t.Fatal("wrong source range")
	}
	if d := read("absolute", "cat "+path, path, "package demo\n"); d.Summary != "src/demo.go:1" || d.Output != "package demo\n" || d.Command != "" {
		t.Fatal("lost a verified project-absolute read")
	}
	if d := read("tail", "tail -n 3 src/demo.go", path, "last\n"); d.Summary != "src/demo.go" || d.Output != "last\n" {
		t.Fatal("guessed starting line")
	}
	for i, op := range []string{"cat other.go", "cat src/demo.go; echo hidden", "cat src/demo.go | printenv", "sed -n '0p' src/demo.go", "sed -n '7,2p' src/demo.go"} {
		if d := read(fmt.Sprintf("unknown%d", i), op, path, "DO_NOT_FORWARD"); d.Output != "" || d.Command != "" {
			t.Fatal("ambiguous read exposed")
		}
	}
	read("sensitive", "cat .env", ".env", "DO_NOT_FORWARD")
	read("outside", "cat public.go", "/tmp/public.go", "DO_NOT_FORWARD")
	read("secret-output", "cat src/demo.go", path, "api_key=DO_NOT_FORWARD")
}

func TestCodexStepDetailPageBudget(t *testing.T) {
	f := newSessionFixture(t)
	c := f.client
	c.bind(f.project, tid).syncTurn(turn{ID: "t", Status: "inProgress"})
	for i := range 9 {
		sendEvent(c, "item/completed", object{"threadId": tid, "turnId": "t", "item": object{"type": "commandExecution", "id": fmt.Sprint(i), "status": "completed", "command": "git status", "aggregatedOutput": strings.Repeat("片段\n", 750)}}, "")
	}
	page, e := c.Steps(t.Context(), protocol.StepsRead{SessionID: prefix + tid, TurnID: "t"})
	if e != nil || !page.Valid() || len(page.Steps) != 9 {
		t.Fatal("budgeted page invalid", e)
	}
	first, last := page.Steps[0], page.Steps[8]
	if first.Output != "" || !last.Truncated || last.Output == "" || len(last.Output) > protocol.MaxStepOutputBytes || !utf8.ValidString(last.Output) {
		t.Fatal("bad output truncation or priority")
	}
}
