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
			if model.seq.Load() == 2 && (!has("personal-skill-instruction") || !has("another argument")) {
				t.Error("native user skill input did not resolve")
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
	userDir := filepath.Join(desktop.serverHome, "skills", "personal-check")
	if err := os.MkdirAll(userDir, 0700); err != nil {
		t.Fatal(err)
	}
	userSkill := "---\nname: personal-check\ndescription: Check a draft\n---\n\npersonal-skill-instruction\n"
	if err := os.WriteFile(filepath.Join(userDir, "SKILL.md"), []byte(userSkill), 0600); err != nil {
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
	if _, err := phone.attach(ctx, id); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"plan", "plan", "layout-check", "personal-check", "review", "compact"} {
		list, err := phone.Commands(ctx, session.CommandsRead{SessionID: info.ID, Project: p.ID})
		if err != nil || !list.Valid() {
			t.Fatal("command list", name, err)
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
		if name == "personal-check" {
			command.Args = "another argument"
		}
		if name == "plan" {
			res, err := phone.RunCommand(ctx, command)
			if err != nil || res.Text == "" || res.Started || model.seq.Load() != 1 {
				t.Fatal("expected a verified mode change without sending a turn", err, res.Text)
			}
			continue
		}
		if result, err := phone.RunCommand(ctx, command); err != nil || !result.Started {
			t.Fatal("command did not start", name, err)
		}
		last = await(last).ID
		if _, err := phone.RunCommand(ctx, command); err == nil {
			t.Fatal("accepted an obsolete command handle")
		}
	}
	if model.seq.Load() != 5 {
		t.Fatal("unexpected model request count", model.seq.Load())
	}
}

// Hold the original model response open. Only the new attached thread
// should get the question and consume the second loopback request.
func TestIsolatedCodexBtw(t *testing.T) {
	first := &historyModel{pause: make(chan struct{}), resume: make(chan struct{})}
	side := &historyModel{}
	mock := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if first.seq.Load() == 0 {
			first.ServeHTTP(w, r)
			return
		}
		side.ServeHTTP(w, r)
	})
	ctx, desktop := isolatedTurnServer(t, "TAPIT_CODEX_COMPOSER_CLI", readOnlyProfile, mock)
	defer close(first.resume)
	p := desktop.cfg.Projects[0]
	root, err := desktop.Start(ctx, session.Start{Agent: "codex", Project: p.ID, Text: "seed"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-first.pause:
	case <-ctx.Done():
		t.Fatal("no running parent")
	}
	phone, err := dial(ctx, desktop.cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer phone.shutdown()
	menu, err := phone.Commands(ctx, session.CommandsRead{SessionID: root.ID, Project: p.ID, IncludeSideChat: true})
	if err != nil || len(menu.Items) != 1 || menu.Items[0].Name != "btw" {
		row, _ := phone.relationRead(ctx, p, nativeID(root.ID))
		t.Fatal("side menu", err, menu.Items, row.HistoryMode, row.Status, row.CanAcceptDirectInput != nil, phone.cfg.Create)
	}
	cmd := session.RunCommand{SessionID: root.ID, Project: p.ID, ID: menu.Items[0].ID, Args: "separate question", SideChat: true, Confirmed: true}
	res, err := phone.RunCommand(ctx, cmd)
	if err != nil || !res.Valid() || res.SideSessionID == "" || res.Started || res.SessionID != root.ID {
		t.Fatal("side receipt", res, err)
	}
	if _, err := phone.RunCommand(ctx, cmd); err == nil {
		t.Fatal("duplicate side chat")
	}
	for until := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		page, e := phone.History(ctx, session.History{SessionID: res.SideSessionID, Reader: "test"})
		if n := len(page.Entries); e == nil && n >= 2 && page.Entries[n-2].Text == cmd.Args && page.Entries[n-1].Text == "R001" {
			break
		}
		if time.Now().After(until) {
			t.Fatal("side history", e, len(page.Entries), side.seq.Load())
		}
	}
	turns, err := desktop.turns(ctx, nativeID(root.ID), 1, "")
	if err != nil || len(turns.Data) != 1 || turns.Data[0].Status != "inProgress" || side.seq.Load() != 1 {
		t.Fatal("changed parent or repeated question", err)
	}
	if _, e := phone.validateRoot(ctx, nativeID(res.SideSessionID)); e == nil {
		t.Fatal("side became a root chat")
	}
}
