package codex

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"tapit/protocol"
)

func TestProcessHistoryViewsAndAnswers(t *testing.T) {
	data, url := testInlinePNG(t)
	var tr turn
	if err := json.Unmarshal([]byte(`{"id":"turn","status":"completed","items":[
 {"type":"agentMessage","phase":"commentary","text":"Checking"},
 {"type":"commandExecution","id":"shell","command":"not a path","status":"completed"},
 {"type":"dynamicToolCall","id":"view","status":"completed","success":true,"contentItems":[{"type":"inputImage","imageUrl":"`+url+`"},{"type":"inputImage","imageUrl":"https://invalid.invalid/never"}]},
 {"type":"mcpToolCall","id":"mcp","status":"completed","result":{"content":[{"type":"image","mimeType":"image/png","data":"`+strings.Split(url, ",")[1]+`"}]}},
 {"type":"agentMessage","phase":"partial_answer","text":"stable"},
 {"type":"agentMessage","phase":"commentary","delivery":"async","text":"question"},
 {"type":"agentMessage","phase":"final_answer","text":"done"}
 ]}`), &tr); err != nil {
		t.Fatal(err)
	}
	if plain := tr.appendHistory(nil, selection{}); len(plain) != 4 || plain[0].Process != nil {
		t.Fatal("legacy projection")
	}
	h := historyImages{left: maxHistoryImages}
	h.processTurn(t.Context(), tr)
	rows := tr.appendHistory(nil, selection{})
	if len(rows) != 6 || rows[0].Process.Kind != "answer" || rows[0].Intermediate || rows[1].Process != nil || rows[2].Process != nil || rows[5].Process.Kind != "note" {
		t.Fatal("lost final, question, stable partial or note")
	}
	for i, e := range rows[3:5] {
		if e.Process.Kind != "view" || !e.Intermediate || e.Process.Turn != rows[0].Process.Turn || e.Process.Viewed != 1 || len(e.Outputs) != 1 || !bytes.Equal(e.Outputs[0].Data, data) || e.Process.After != stepKey([]string{"mcp", "view"}[i]) {
			t.Fatal("wrong view or ordering")
		}
	}
	if h.left != maxHistoryImages-2*len(data) {
		t.Fatal("image budget")
	}
}

func TestOutsideCommandSummaryExcludesArguments(t *testing.T) {
	p := project{Dir: t.TempDir()}
	it := item{stepFields: stepFields{Cwd: t.TempDir(), Command: "/bin/zsh -lc 'umask 077; export PATH=\"$HOME/bin\";go test ./...'", AggregatedOutput: "private output"}}
	step := p.commandDetail(protocol.TurnStep{Type: "tool", Tool: "command", Status: "completed"}, it)
	if step.Summary != "go test" || step.Output != "" || step.Command != "" {
		t.Fatal("outside root only the action is public")
	}
}

func TestViewSourcesAreTypedAndLocal(t *testing.T) {
	if viewPath("file:///tmp/my%20image.png") == "" {
		t.Fatal("local file url")
	}
	for _, path := range []string{"https://example.org/image.png", "file://host/x.png", "file:///tmp/x.png?q=x", "file:///tmp/a/%2e%2e/x.png", "../x.png"} {
		if viewPath(path) != "" {
			t.Errorf("accepted %q", path)
		}
	}
	for _, sample := range []string{
		`{"type":"dynamicToolCall","id":"d","success":false,"status":"completed","contentItems":[{"type":"inputImage","imageUrl":"data:image/png;base64,a"}]}`,
		`{"type":"mcpToolCall","id":"m","status":"failed","result":{"content":[{"type":"image","data":"a","mimeType":"image/png"}]}}`,
		`{"type":"imageView","id":"x","path":"https://example.org/image.png"}`,
		`{"type":"agentMessage","text":"file:///tmp/s.png","id":"text"}`,
	} {
		var it item
		if json.Unmarshal([]byte(sample), &it) != nil || len(it.views) != 0 {
			t.Error("unconfirmed view")
		}
	}

}
