package codex

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"tapit/protocol/session"
)

func TestGenerationHistory(t *testing.T) {
	data, url := testInlinePNG(t)
	raw := strings.Split(url, ",")[1]
	var turn turn
	err := json.Unmarshal([]byte(`{"status":"completed","items":[{"type":"userMessage","content":[{"type":"text","text":"draw"}]},{"type":"agentMessage","phase":"commentary","text":"drawing"},{"type":"imageGeneration","status":"completed","result":"`+raw+`"},{"type":"agentMessage","phase":"final_answer","text":"look"}]}`), &turn)
	if err != nil {
		t.Fatal(err)
	}
	h := historyImages{left: maxHistoryImages}
	h.load(t.Context(), turn)
	rows := turn.appendHistory(nil, selection{})
	if len(rows) != 3 || len(rows[0].Outputs) != 1 || !bytes.Equal(rows[0].Outputs[0].Data, data) || rows[0].Intermediate || len(rows[1].Outputs) != 0 || len(rows[2].Outputs) != 0 {
		t.Fatal("output not bound to final reply")
	}
	encoded, _ := json.Marshal(rows)
	if bytes.Contains(encoded, []byte(raw)) {
		t.Fatal("sent image in history JSON")
	}
	turn.Items = turn.Items[:3]
	rows = turn.appendHistory(nil, selection{})
	if len(rows) != 3 || rows[0].Role != "assistant" || rows[0].Text != "" || len(rows[0].Outputs) != 1 {
		t.Fatal("lost image-only turn")
	}
	for _, sample := range []string{
		`{"type":"imageGeneration","status":"failed","result":"` + raw + `"}`,
		`{"type":"imageGeneration","status":"completed","failure":"oops","result":"` + raw + `"}`,
		`{"type":"imageGeneration","status":"completed","result":{}}`,
		`{"type":"dynamicToolCall","status":"completed","result":"` + raw + `"}`,
	} {
		var i item
		if json.Unmarshal([]byte(sample), &i) != nil || i.generated != nil {
			t.Fatal("unrelated tool result treated as image")
		}
	}
}

func TestGeneratedBytesBoundToThread(t *testing.T) {
	data, url := testInlinePNG(t)
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := historyImages{threadID: uuid.NewString(), client: &client{serverHome: home}}
	dir := filepath.Join(h.client.serverHome, "generated_images", h.threadID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "item.png")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	v := generatedImage{SavedPath: path}
	if !bytes.Equal(h.generatedBytes("item", v, len(data)), data) || h.generatedBytes("other", v, len(data)) != nil || h.generatedBytes("item", v, len(data)-1) != nil {
		t.Fatal("wrong output binding")
	}
	h.threadID = uuid.NewString()
	if h.generatedBytes("item", v, len(data)) != nil || h.generatedBytes("item", generatedImage{Result: url}, len(data)-1) != nil {
		t.Fatal("thread or size check")
	}
}

func TestChatVisualization(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := project{ID: session.GeneralProject, Dir: dir, detached: true}
	path := filepath.Join(p.Dir, "visualizations", "city.html")
	k := permissionKey{sandbox: "dangerFullAccess", profile: fullProfile}
	if !chatVisualization(p, "id", path, k) {
		t.Fatal("native output missing")
	}
	for _, bad := range []string{filepath.Join(p.Dir, "city.html"), filepath.Join(p.Dir, "visualizations", "secret.txt"), filepath.Join(t.TempDir(), "visualizations", "city.html")} {
		if chatVisualization(p, "id", bad, k) {
			t.Fatal("unrelated file allowed")
		}
	}
	k.modified = true
	if chatVisualization(p, "id", path, k) {
		t.Fatal("custom policy must stay authoritative")
	}
}
