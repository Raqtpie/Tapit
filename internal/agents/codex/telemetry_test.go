package codex

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"tapit/protocol"
)

func TestTelemetryVisibleItemsOnly(t *testing.T) {
	c, s := example(t)
	s.syncTurn(turn{ID: "now", Status: "inProgress"})
	for _, capability := range []string{"session.step", "session.context", "session.changes", "message.steer"} {
		if !slices.Contains(c.Capabilities(), capability) {
			t.Fatal("missing capability", capability)
		}
	}
	q := protocol.StepsRead{SessionID: prefix + tid, TurnID: "now"}
	read := func() []protocol.TurnStep {
		t.Helper()
		page, err := c.Steps(t.Context(), q)
		if err != nil || !page.Valid() {
			t.Fatal("invalid steps", err)
		}
		raw, err := (protocol.Frame{ID: "s", Body: page}).Encode()
		if err != nil || strings.Contains(string(raw), "PRIVATE") || strings.Contains(string(raw), s.project.Dir) {
			t.Fatal("unsafe step frame", err)
		}
		return page.Steps
	}
	emit := func(method string, it object) {
		sendEvent(c, method, object{"threadId": tid, "turnId": "now", "item": it}, "")
	}
	for _, turnID := range []string{"", "other"} {
		sendEvent(c, "item/completed", object{"threadId": tid, "turnId": turnID, "item": object{"id": "late", "type": "webSearch"}}, "")
	}
	sendEvent(c, "item/started", object{"threadId": foreign, "turnId": "now", "item": object{"id": "other", "type": "webSearch"}}, "")
	for _, method := range []string{"item/reasoning/textDelta", "item/commandExecution/outputDelta", "item/fileChange/outputDelta", "rawResponseItem/completed", "item/mcpToolCall/progress"} {
		sendEvent(c, method, object{"threadId": tid, "turnId": "now", "itemId": "hidden", "delta": "PRIVATE"}, "")
	}
	emit("item/completed", object{"type": "reasoning", "id": "hidden", "content": []string{"PRIVATE"}})
	emit("item/completed", object{"type": "functionCallOutput", "id": "output", "output": "PRIVATE"})
	emit("item/completed", object{"type": "plan", "id": "plan", "text": "PRIVATE"})
	it := object{"type": "reasoning", "id": "note", "content": []string{"PRIVATE"}}
	emit("item/started", it)
	sendEvent(c, "item/reasoning/summaryTextDelta", object{"threadId": tid, "turnId": "now", "itemId": "note", "delta": "Checking files.", "summaryIndex": 0}, "")
	if steps := read(); len(steps) != 0 {
		t.Fatal("unverified or private fragments exposed")
	}
	emit("item/completed", it)
	emit("item/completed", object{"type": "reasoning", "id": "final", "summary": []string{"**Public title**"}, "content": []string{"PRIVATE"}})
	steps := read()
	if len(steps) != 2 || steps[0].Summary != "Checking files." || steps[1].Summary != "Public title" || steps[0].Tool != "" || steps[0].DurationMS != nil {
		t.Fatal("bad summary")
	}
	it = object{"type": "commandExecution", "id": "PRIVATE/call", "command": "PRIVATE", "aggregatedOutput": "PRIVATE", "status": "inProgress",
		"commandActions": []object{{"type": "read", "command": "PRIVATE", "path": filepath.Join(s.project.Dir, "src", "Chat.tsx")}}}
	emit("item/started", it)
	steps = read()
	if len(steps) != 3 || steps[2].Tool != "read" || steps[2].Summary != "Chat.tsx" || steps[2].Status != "running" || steps[2].DurationMS != nil {
		t.Fatal("bad command action")
	}
	id := steps[2].StepID
	it["status"], it["durationMs"] = "completed", 42
	emit("item/completed", it)
	it["status"] = "inProgress"
	emit("item/started", it)
	emit("item/completed", object{"type": "commandExecution", "id": "search", "commandActions": []object{{"type": "search", "query": "PRIVATE"}}, "status": "failed"})
	emit("item/completed", object{"type": "commandExecution", "id": "command", "command": "PRIVATE", "status": "declined"})
	emit("item/completed", object{"type": "webSearch", "id": "web", "query": "PRIVATE"})
	emit("item/completed", object{"type": "collabAgentToolCall", "id": "agent", "prompt": "PRIVATE", "status": "interrupted"})
	emit("item/completed", object{"type": "mcpToolCall", "id": "mcp", "tool": "PRIVATE", "arguments": object{"x": "PRIVATE"}, "result": "PRIVATE", "status": "completed"})
	emit("item/completed", object{"type": "fileChange", "id": "file", "changes": []object{{"path": "new.go", "kind": object{"type": "add"}, "diff": "PRIVATE"}}, "status": "completed"})
	emit("item/completed", object{"type": "commandExecution", "id": "outside", "status": "completed", "commandActions": []object{{"type": "read", "path": "/outside/PRIVATE"}}})
	steps = read()
	if len(steps) != 10 || steps[2].StepID != id || steps[2].Sequence != 3 || steps[2].Status != "completed" || steps[2].DurationMS == nil || *steps[2].DurationMS != 42 ||
		steps[3].Status != "failed" || steps[4].Status != "cancelled" || steps[6].Status != "cancelled" || steps[8].Summary != "new.go" || steps[9].Summary != "" {
		t.Fatal("invalid lifecycle")
	}
	for i, want := range []string{"read", "search", "command", "web", "agent", "other", "write", "read"} {
		if steps[i+2].Tool != want {
			t.Fatal("wrong normalized tool", i)
		}
	}
	*steps[2].DurationMS = 7
	sendEvent(c, "turn/completed", object{"threadId": tid, "turn": turn{ID: "now", Status: "completed", ItemsView: "summary"}}, "")
	if steps = read(); len(steps) != 10 || *steps[2].DurationMS != 42 {
		t.Fatal("summary completion lost steps or borrowed output mutated the cache")
	}
	s.syncTurn(turn{ID: "later", Status: "inProgress"})
	if _, e := c.Steps(t.Context(), q); !errors.Is(e, errUnavailable) {
		t.Fatal("old turn exposed")
	}
	q.TurnID = "later"
	if len(read()) != 0 {
		t.Fatal("carried steps into next turn")
	}
}

func TestTelemetrySummaryPrivacyAndBounds(t *testing.T) {
	for _, unsafe := range []string{"/private/tmp/demo", `C:\Users\test`, "authToken = demo", "credential = demo", "key: sk-fixture012345", "Checking .env", "forged\u202e text", "Checking \u200b secrets", strings.Repeat("文本", 110) + " password = test"} {
		if publicSummary([]string{unsafe}) != "" {
			t.Fatal("private summary accepted")
		}
	}
	for _, public := range []string{"Inspecting src/auth/token.go", "Checking credential handling", "Verifying " + strings.Repeat("abc123de", 5)} {
		if publicSummary([]string{public}) != public {
			t.Fatal("lost a public diagnostic")
		}
	}
	summary := publicSummary([]string{strings.Repeat("检查代码", 80)})
	if !strings.HasSuffix(summary, "…") || !utf8.ValidString(summary) || len(summary) > protocol.MaxStepSummaryBytes {
		t.Fatal("bad summary limit")
	}
	c, s := example(t)
	s.syncTurn(turn{ID: "t", Status: "inProgress"})
	sendEvent(c, "item/started", object{"threadId": tid, "turnId": "t", "item": object{"type": "reasoning", "id": "note"}}, "")
	for _, d := range []string{"Checking pass", "word = test"} {
		sendEvent(c, "item/reasoning/summaryTextDelta", object{"threadId": tid, "turnId": "t", "itemId": "note", "delta": d}, "")
	}
	sendEvent(c, "item/completed", object{"threadId": tid, "turnId": "t", "item": object{"type": "reasoning", "id": "note"}}, "")
	for i := 0; i < protocol.MaxTurnSteps+3; i++ {
		sendEvent(c, "item/completed", object{"threadId": tid, "turnId": "t", "item": object{"type": "webSearch", "id": fmt.Sprint(i)}}, "")
	}
	page, e := c.Steps(t.Context(), protocol.StepsRead{SessionID: prefix + tid, TurnID: "t"})
	if e != nil || !page.Valid() || len(page.Steps) != protocol.MaxTurnSteps || page.Steps[0].Sequence != 4 {
		t.Fatal("step bound or split-secret check failed", e)
	}
}

func TestTelemetryContextOnlyCurrentObservation(t *testing.T) {
	c, s := example(t)
	s.syncTurn(turn{ID: "t", Status: "inProgress"})
	q := protocol.ContextRead{SessionID: prefix + tid}
	update := func(id, turnID string, last object, limit any) {
		sendEvent(c, "thread/tokenUsage/updated", object{"threadId": id, "turnId": turnID, "tokenUsage": object{"total": object{"totalTokens": 9999}, "last": last, "modelContextWindow": limit}}, "")
	}
	missing := func() {
		t.Helper()
		if _, e := c.Context(t.Context(), q); !errors.Is(e, errUnavailable) {
			t.Fatal("invented context")
		}
	}
	missing()
	for _, x := range []object{nil, {"inputTokens": 30}, {"totalTokens": -1}} {
		update(tid, "t", x, 1024)
		missing()
	}
	update(tid, "t", object{"totalTokens": 120, "inputTokens": 100, "cachedInputTokens": 80, "outputTokens": 20, "reasoningOutputTokens": 10}, 1024)
	update(tid, "yesterday", object{"totalTokens": 1}, 5)
	update(foreign, "t", object{"totalTokens": 1}, 5)
	usage, err := c.Context(t.Context(), q)
	if err != nil || !usage.Valid() || *usage.UsedTokens != 120 || usage.LimitTokens == nil || *usage.LimitTokens != 1024 {
		t.Fatal("wrong context", err)
	}
	*usage.UsedTokens = 5
	second, err := c.Context(t.Context(), q)
	if err != nil || *second.UsedTokens != 120 {
		t.Fatal("context was not copied")
	}
	for _, limit := range []any{nil, 0, -1} {
		update(tid, "t", object{"totalTokens": 0}, limit)
		usage, err = c.Context(t.Context(), q)
		if err != nil || *usage.UsedTokens != 0 || usage.LimitTokens != nil {
			t.Fatal("fabricated limit or omitted explicit zero", err)
		}
	}
	s.syncTurn(turn{ID: "next", Status: "inProgress"})
	missing()
}

func TestTelemetryNativeChangesOnlyCompletedBoundFiles(t *testing.T) {
	f := newSessionFixture(t)
	c := f.client
	s := c.bind(f.project, tid)
	s.syncTurn(turn{ID: "t", Status: "inProgress"})
	q := protocol.ChangesRead{SessionID: prefix + tid, Scope: "turn", TurnID: "t"}
	read := func() []protocol.ChangedFile {
		t.Helper()
		page, err := c.Changes(t.Context(), q)
		if err != nil || !page.Valid() || !q.Matches(page) {
			t.Fatal("invalid page", err)
		}
		raw, _ := json.Marshal(page)
		if strings.Contains(string(raw), "PRIVATE") || strings.Contains(string(raw), f.project.Dir) {
			t.Fatal("leaked hidden file or content")
		}
		return page.Files
	}
	file := func(name, kind, text string) object {
		return object{"path": name, "kind": object{"type": kind}, "diff": text}
	}
	emit := func(key, status string, files ...object) {
		method := "item/completed"
		if status == "inProgress" {
			method = "item/started"
		}
		sendEvent(c, method, object{"threadId": tid, "turnId": "t", "item": object{"id": key, "type": "fileChange", "status": status, "changes": files}}, "")
	}
	for _, status := range []string{"declined", "inProgress", "failed", ""} {
		emit(status+"test", status, file("skipped.go", "add", "PRIVATE"))
	}
	if len(read()) != 0 {
		t.Fatal("unapplied edit observed")
	}
	if err := os.Symlink(f.project.Dir, filepath.Join(f.project.Dir, "link")); err != nil {
		t.Fatal(err)
	}
	hunk := "@@ -1 +1 @@\n-old\n+new\n"
	moved := file("oldname.go", "update", hunk)
	moved["kind"] = object{"type": "update", "move_path": "newname.go"}
	emit("done", "completed", file(filepath.Join(f.project.Dir, "a.go"), "update", hunk),
		file("b.go", "add", "one\ntwo\n"), file("c.go", "delete", "last"), file("d.go", "update", "@@ -1 +1 @@\n-safe\n+password=PRIVATE\n"), moved,
		file("../escape", "add", "PRIVATE"), file("link/out", "add", "PRIVATE"), file(".env", "add", "PRIVATE"), file("/outside/PRIVATE", "add", "PRIVATE"))
	files := read()
	if len(files) != 5 || files[0].Path != "a.go" || files[0].Add == nil || *files[0].Add != 1 || *files[0].Del != 1 ||
		files[1].Add == nil || *files[1].Add != 2 || *files[1].Del != 0 ||
		files[2].Del == nil || *files[2].Del != 1 || !strings.Contains(*files[2].Diff, "No newline") ||
		files[3].Diff == nil || *files[3].Diff != "@@ -1 +1 @@\n-safe\n+[redacted]\n" || files[3].Add == nil || *files[3].Add != 1 ||
		files[4].Kind != "rename" || files[4].Path != "newname.go" {
		t.Fatal("incorrect native changes")
	}
	emit("again", "completed", file("a.go", "update", "@@ -1 +1 @@\n-new\n+newer\n"), file("b.go", "delete", "one\ntwo\n"))
	if files = read(); len(files) != 4 || files[0].Diff != nil || files[0].Add != nil {
		t.Fatal("presented a partial patch as whole-turn change")
	}
	net := "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-old\n+newer\n" +
		"diff --git a/extra.go b/extra.go\n--- a/extra.go\n+++ b/extra.go\n@@ -1 +1 @@\n-before\n+PRIVATE\n"
	sendEvent(c, "turn/diff/updated", object{"threadId": tid, "turnId": "old", "diff": net}, "")
	if files = read(); files[0].Diff != nil {
		t.Fatal("stale aggregate accepted")
	}
	sendEvent(c, "turn/diff/updated", object{"threadId": tid, "turnId": "t", "diff": net}, "")
	if files = read(); len(files) != 4 || files[0].Diff == nil || !strings.Contains(*files[0].Diff, "-old\n+newer") || *files[0].Add != 1 {
		t.Fatal("missing native net update")
	}
	sendEvent(c, "turn/started", object{"threadId": tid, "turn": turn{ID: "later", Status: "inProgress"}}, "")
	if _, e := c.Changes(t.Context(), q); !errors.Is(e, errUnavailable) {
		t.Fatal("old turn exposed")
	}
	for _, p := range []project{{ID: "@general", Dir: f.project.Dir}, {ID: "d", Dir: f.project.Dir, detached: true}} {
		if p.changeName("file.go") != "" {
			t.Fatal("unregistered directory accepted")
		}
	}
}

func TestTelemetryResumeKeepsLiveRevisionAndHistoryOrder(t *testing.T) {
	f := newSessionFixture(t)
	c := f.client
	q := protocol.StepsRead{SessionID: prefix + tid, TurnID: "current"}
	type reply struct {
		page protocol.SessionSteps
		err  error
	}
	result := make(chan reply, 1)
	go func() { page, err := c.Steps(t.Context(), q); result <- reply{page, err} }()
	resume := f.next("thread/resume")
	// The usage notification must not create a running turn of its own.
	resume.send(object{"method": "thread/tokenUsage/updated", "params": object{"threadId": tid, "turnId": "current", "tokenUsage": object{"last": object{"totalTokens": 22}}}})
	resume.reply(threadResult{Thread: f.row(tid)})
	history := f.next("thread/turns/list")
	history.send(object{"method": "item/completed", "params": object{"threadId": tid, "turnId": "current", "item": object{"type": "commandExecution", "id": "b", "status": "failed", "durationMs": 17}}})
	history.send(object{"method": "turn/completed", "params": object{"threadId": tid, "turn": turn{ID: "current", Status: "completed", ItemsView: "summary"}}})
	history.reply(object{"data": []object{{"id": "current", "status": "inProgress", "itemsView": "full", "items": []object{
		{"type": "reasoning", "id": "a", "summary": []string{"Confirmed."}, "content": []string{"PRIVATE"}, "startedAtMs": 1700000000000, "completedAtMs": 1700000000011},
		{"type": "commandExecution", "id": "b", "status": "inProgress"},
	}}}})
	r := <-result
	if r.err != nil || !r.page.Valid() || len(r.page.Steps) != 2 {
		t.Fatal("bad resumed steps", r.err)
	}
	steps := r.page.Steps
	if steps[0].Type != "summary" || steps[0].Summary != "Confirmed." || steps[0].DurationMS == nil || *steps[0].DurationMS != 11 ||
		steps[1].Status != "failed" || steps[1].DurationMS == nil || *steps[1].DurationMS != 17 {
		t.Fatal("restored stale or out-of-order metadata")
	}
	usage, err := c.Context(t.Context(), protocol.ContextRead{SessionID: q.SessionID})
	if err != nil || *usage.UsedTokens != 22 {
		t.Fatal("matching early context missing", err)
	}
}

func TestTelemetryResumePreviewIsRunningOnly(t *testing.T) {
	c, s := example(t)
	s.replaying = true
	s.syncTurn(turn{ID: "current", Status: "inProgress", ItemsView: "full"})
	preview := func(id string) turn {
		pending := item{ID: id, Type: "fileChange", stepFields: stepFields{Status: "inProgress"}, Changes: []fileChange{{Path: "sample.go", Diff: "PRIVATE"}}}
		return turn{ID: id, Status: "inProgress", Items: []item{pending}}
	}
	if work := c.finishReplay(s, page[turn]{Data: []turn{preview("stale"), preview("current")}}); work != nil {
		work()
	}
	page, err := c.Steps(t.Context(), protocol.StepsRead{SessionID: prefix + tid, TurnID: "current"})
	if err != nil || len(page.Steps) != 1 || page.Steps[0].Status != "running" || page.Steps[0].Summary != "sample.go" || len(s.telemetry.changes.files) != 0 || len(s.pending) != 0 {
		t.Fatal("wrong replayed preview", err)
	}
}
