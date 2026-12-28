package codex

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tapit/internal/agents"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

func TestLocalImagesOnlyOnSelectedTurn(t *testing.T) {
	f := newSessionFixture(t)
	c := f.client
	c.cfg.Create = true
	path := filepath.Join(f.project.Dir, "synthetic.png")
	if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	q := session.Start{Agent: "codex", Project: f.project.ID, Text: "one reference", LocalImages: []string{path}}
	done := make(chan error, 1)
	go func() { _, err := c.Start(t.Context(), q); done <- err }()
	f.next("project/list").reply(object{"data": []object{{"id": f.project.Native, "roots": []object{{"path": f.project.Dir}}}}})
	start := f.next("thread/start")
	if bytes.Contains(start.Params, []byte(path)) || bytes.Contains(start.Params, []byte(q.Text)) {
		t.Fatal("content passed before project verification")
	}
	start.reply(object{"thread": f.row(tid)})
	check := func(id, text string, images int) {
		t.Helper()
		call := f.next("turn/start")
		var params struct {
			ThreadID string
			Input    []struct{ Type, Text, Path string }
		}
		if json.Unmarshal(call.Params, &params) != nil || params.ThreadID != id || len(params.Input) != images+1 ||
			params.Input[0].Type != "text" || params.Input[0].Text != text {
			t.Fatal("wrong text or target")
		}
		if images == 1 && (params.Input[1].Type != "localImage" || params.Input[1].Path != path) {
			t.Fatal("missing native image")
		}
		call.reply(object{"turn": turn{ID: "sample", Status: "completed"}})
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	check(tid, q.Text, 1)
	c.bind(f.project, foreign)
	plain := message.Send{SessionID: prefix + foreign, Text: "example: " + path}
	go func() { done <- c.Send(t.Context(), plain) }()
	check(foreign, plain.Text, 0)
	if len(f.calls) != 0 {
		t.Fatal("duplicate host calls")
	}
}

func TestLocalImagesRejectInvalidInputs(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample")
	if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "empty")
	if err := os.WriteFile(empty, nil, 0600); err != nil {
		t.Fatal(err)
	}
	bad := [][]string{{""}, {"file://" + path}, {"photo.png"}, {dir}, {empty}, {path, path},
		{filepath.Join(dir, "absent")}, {path + "\x00"}, {dir + "/./sample"}, {path + "\xff"}}
	link := filepath.Join(dir, "symlink")
	if os.Symlink(path, link) == nil {
		bad = append(bad, []string{link})
	}
	for _, paths := range bad {
		if input, err := turnInput("send", paths); err == nil || input != nil {
			t.Fatal("accepted invalid local images")
		}
	}
	c := &client{cfg: settings{Create: true}}
	if _, err := c.Start(t.Context(), session.Start{Agent: "codex", Project: "p", Text: "send", LocalImages: []string{"invalid"}}); !errors.Is(err, agents.ErrStartNotDispatched) {
		t.Fatal(err)
	}
	// Opaque references still present at the adapter were never resolved.
	refs := []string{strings.Repeat("a", 32)}
	if _, e := c.Start(t.Context(), session.Start{Agent: "codex", Project: "p", Text: "send", Attachments: refs}); e == nil {
		t.Fatal("unresolved first upload")
	}
	if e := c.Send(t.Context(), message.Send{SessionID: prefix + tid, Text: "send", Attachments: refs}); e == nil {
		t.Fatal("unresolved follow-up upload")
	}
}

func TestLocalImageHistoryNoExtraBubble(t *testing.T) {
	const fixture = `{"id":"turn","status":"completed","items":[
		{"type":"userMessage","content":[{"type":"localImage","path":"hidden.png"}]},
		{"type":"userMessage","content":[{"type":"text","text":"visible prompt"},{"type":"localImage","path":"hidden.jpg"},{"type":"image","url":"hidden.webp"}]},
		{"type":"agentMessage","phase":"final_answer","text":"done"}]}`
	var v turn
	if e := json.Unmarshal([]byte(fixture), &v); e != nil {
		t.Fatal(e)
	}
	items := v.appendHistory(nil, selection{})
	if len(items) != 2 || items[1].Role != "user" || items[1].Text != "visible prompt" || items[0].Text != "done" {
		t.Fatal("extra or lost message")
	}
	raw, _ := json.Marshal(v)
	if bytes.Contains(raw, []byte("hidden")) {
		t.Fatal("retained local or inline image source")
	}
}
