package codex

import (
	"bytes"
	"context"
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
	pending, stopped := make(chan struct{}, 1), make(chan struct{}, 1)
	mock := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/responses" {
			var body struct {
				Input json.RawMessage
				Tools []json.RawMessage
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil {
				t.Error("missing model request")
			}
			has := func(text string) bool { return bytes.Contains(body.Input, []byte(text)) }
			switch model.seq.Load() {
			case 1:
				if len(body.Tools) != 0 || !has(predictionPrompt) || !has("Adjust the layout") || !has("R001") {
					t.Error("sample used tools or lost conversation context")
				}
			case 2:
				if has(predictionPrompt) {
					pending <- struct{}{}
					select {
					case <-r.Context().Done():
						stopped <- struct{}{}
					case <-time.After(4 * time.Second):
					}
					return
				}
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
	q := session.Predict{SessionID: info.ID, Project: p.ID, TurnID: original.ID}
	suggestion, err := phone.Predict(ctx, q)
	if err != nil || suggestion.Text != "R002" || suggestion.TurnID != original.ID {
		t.Fatal("missing prediction", err)
	}
	short, cancel := context.WithCancel(ctx)
	defer cancel()
	inflight := composerRPC(func() (session.Prediction, error) { return phone.Predict(short, q) })
	select {
	case <-pending:
		cancel()
	case <-time.After(4 * time.Second):
		t.Fatal("sample did not reach loopback model")
	}
	if res := <-inflight; res.err == nil || res.out.Text != "" {
		t.Fatal("cancelled prediction returned a candidate")
	}
	select {
	case <-stopped:
	case <-time.After(4 * time.Second):
		t.Fatal("sample cancellation did not reach loopback model")
	}
	page, err := desktop.turns(ctx, id, 5, "")
	if err != nil || len(page.Data) != 1 || page.Data[0].ID != original.ID || len(page.Data[0].Items) != len(original.Items) {
		t.Fatal("sampling changed chat history")
	}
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
	if _, err := phone.Predict(ctx, q); err == nil || model.seq.Load() != 5 {
		t.Fatal("stale sample or extra model request")
	}
}
