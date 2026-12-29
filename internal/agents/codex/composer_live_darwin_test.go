package codex

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"tapit/protocol/session"
)

// Exercise the bundled server against a loopback model, a temporary project
// and a second, unsubscribed connection. No real session or model is used.
func TestIsolatedCodexComposer(t *testing.T) {
	model := &historyModel{}
	mock := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/responses" {
			var body struct {
				Input json.RawMessage
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil {
				t.Error("missing model request")
			}
			has := func(text string) bool { return bytes.Contains(body.Input, []byte(text)) }
			if model.seq.Load() == 1 {
				if !has("fixture-skill-instruction") || !has("mobile argument") {
					t.Error("native skill input did not resolve")
				}
			}
		}
		model.ServeHTTP(w, r)
	})
	ctx, desktop := isolatedTurnServer(t, "TAPIT_CODEX_COMPOSER_CLI", ":workspace", mock)
	p := desktop.cfg.Projects[0]
	dir := filepath.Join(p.Dir, ".agents", "skills", "layout-check")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	skill := "---\nname: layout-check\ndescription: Check layout\n---\n\nfixture-skill-instruction\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(skill), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := desktop.Start(ctx, session.Start{Agent: "codex", Project: p.ID, Text: "Adjust the layout"})
	if err != nil {
		t.Fatal(err)
	}
	phone, err := dial(ctx, desktop.cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer phone.shutdown()
	id := nativeID(info.ID)
	await := func(last string) turn {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(25 * time.Millisecond) {
			page, err := desktop.turns(ctx, id, 1, "")
			if err == nil && len(page.Data) == 1 && page.Data[0].ID != last && page.Data[0].Status == "completed" {
				return page.Data[0]
			}
		}
		t.Fatal("no completed turn")
		return turn{}
	}
	original := await("")
	last := original.ID
	for _, name := range []string{"layout-check", "review", "compact"} {
		list, err := phone.Commands(ctx, session.CommandsRead{SessionID: info.ID, Project: p.ID})
		if err != nil || !list.Valid() {
			t.Fatal("command list", err)
		}
		command := session.RunCommand{SessionID: info.ID, Project: p.ID, Confirmed: true}
		for _, cmd := range list.Items {
			if cmd.Name == name {
				command.ID = cmd.ID
			}
		}
		if name == "layout-check" {
			command.Args = "mobile argument"
		}
		if result, err := phone.RunCommand(ctx, command); err != nil || !result.Started {
			t.Fatal("command did not start", name, err)
		}
		last = await(last).ID
		if _, err := phone.RunCommand(ctx, command); err == nil {
			t.Fatal("accepted an obsolete command handle")
		}
	}
	if model.seq.Load() != 4 {
		t.Fatal("unexpected model request count", model.seq.Load())
	}
}
