//go:build darwin && cc_offline

package cc

import (
	"context"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/permission"
	"tapit/protocol/question"
	"tapit/protocol/session"
)

// Two launches (picker + user session) use unmodified Claude Code. There
// are no Desktop MCP endpoints, login data, background agent or parent chat.
func TestStandaloneCC(t *testing.T) { runStandalone(t, false, 0, "") }
func TestStandaloneCCNative(t *testing.T) {
	var gap time.Duration
	switch os.Getenv("TAPIT_TEST_CC_STDIO_SOAK") {
	case "30m":
		gap = 30 * time.Minute
	case "2h":
		gap = 2 * time.Hour
	}
	runStandalone(t, true, gap, "")
}
func TestStandaloneCCNativeAcceptEdits(t *testing.T) { runStandalone(t, true, 0, "acceptEdits") }

func runStandalone(t *testing.T, tools bool, gap time.Duration, defaultMode string) {
	root, err := os.MkdirTemp("/private/tmp", "tapitstandalone-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	newdir := func(s string) string {
		p := filepath.Join(root, s)
		if err := os.Mkdir(p, 0700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	home, profile, project := newdir("home"), newdir("tapit"), newdir("project")
	t.Setenv("HOME", home)
	t.Setenv("TMPDIR", newdir("temp"))
	source, err := filepath.EvalSymlinks(os.Getenv("TAPIT_TEST_CC_BINARY"))
	if err != nil || !filepath.IsAbs(source) {
		t.Fatal("set TAPIT_TEST_CC_BINARY to the absolute path of a trusted Claude Code executable")
	}
	if err := exec.Command("/bin/cp", "-c", source, root+"/engine").Run(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", root+":/usr/bin:/bin")
	h := &offlineHost{project: project}
	server := httptest.NewServer(h)
	defer server.Close()
	policy := fmt.Sprintf(offlineProfile, server.Listener.Addr().(*net.TCPAddr).Port)
	if err := os.WriteFile(root+"/policy", []byte(policy), 0600); err != nil {
		t.Fatal(err)
	}
	model := "workbuddy/hy4.1-flash"
	if err := os.Mkdir(home+"/config", 0700); err != nil {
		t.Fatal(err)
	}
	picker := home + "/config/settings.json"
	configuration := fixtureObject{"modelPicker": fixtureObject{"replaceBuiltInOptions": true, "options": []any{fixtureObject{"model": model}, fixtureObject{"model": "magpie-cursor/grok4.7", "behavesAs": "claude-sonnet-5-5"}}}, "availableModels": []string{model, "magpie-cursor/grok4.7"}}
	if defaultMode != "" {
		// The isolated user's policy, never a Tapit command-line override.
		configuration["permissions"] = fixtureObject{"defaultMode": defaultMode, "deny": []string{"Edit(./protected.txt)"}}
	}
	if err := save(picker, configuration); err != nil {
		t.Fatal(err)
	}
	bin := root + "/claude"
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	a := Adapter{Home: profile, Projects: []string{project}, CLICreate: true}
	if tools {
		a.WriteRoot = project
		a.CommandRoot = project
		a.CLITools = true
	}
	cfg, err := a.prepare()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(a.root(), 0700); err != nil {
		t.Fatal(err)
	}
	if err = save(filepath.Join(a.root(), "enabled"), cfg); err != nil {
		t.Fatal(err)
	}
	wrapper := fmt.Sprintf(`#!/bin/sh
export CLAUDE_CODE_TMPDIR="$TMPDIR" CLAUDE_CONFIG_DIR=%s/config ANTHROPIC_API_KEY=LOCAL_ONLY_NOT_A_KEY ANTHROPIC_BASE_URL=%s NO_PROXY=127.0.0.1,localhost SHELL=/bin/sh USER=lab
exec /usr/bin/sandbox-exec -D LAB=%s -D SOCKET=%s -f %s/policy %s/engine "$@"
`, home, server.URL, root, cfg.Socket, root, root)
	if err = os.WriteFile(bin, []byte(wrapper), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second+gap)
	defer cancel()
	open := func() *bridge {
		b, err := a.Open(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return b.(*bridge)
	}
	b := open()
	defer a.Shutdown()
	desktop, err := b.List(ctx, session.List{Agent: "cc", IncludeStartModels: true})
	if err != nil || len(desktop.Projects) != 1 || len(b.cli.offers) != 0 {
		t.Fatal("a Desktop-only list should neither include nor launch CLI sessions")
	}
	snap, err := b.List(ctx, session.List{Agent: "cc", IncludeStartModels: true, IncludeOrigins: true})
	if len(snap.Projects) != 2 || snap.Projects[1].Origin != "cli" || len(b.cli.offers) != 0 {
		t.Fatal("unsolicited CLI launch")
	}
	chosen, e := b.List(ctx, session.List{Agent: "cc", IncludeOrigins: true, Project: snap.Projects[1].ID, IncludeStartModels: true})
	if e != nil || len(chosen.Projects) != 1 {
		t.Fatal("target missing")
	}
	snap.Projects[1] = chosen.Projects[0]
	if err != nil || len(snap.Projects) != 2 || snap.Projects[0].CanCreate || !snap.Projects[1].CanCreate || !offered(snap.Projects[1].StartModels, model, "") || len(snap.Sessions) != 0 || h.model.Load() != nil {
		t.Fatalf("catalog %+v err %v", snap, err)
	}
	if defaultMode != "" {
		checkStandalonePolicy(t, ctx, b, h, snap.Projects[1].ID, model, defaultMode)
		return
	}
	if tools {
		checkStandaloneTools(t, ctx, &a, b, h, snap.Projects[1].ID, model, gap)
		return
	}
	t.Log("empty project options", snap.Projects[1].StartModels)
	q := session.Start{Agent: "cc", Project: snap.Projects[1].ID, Model: "not-advertised", Text: "Standalone request one"}
	if _, err = b.Start(ctx, q); err == nil || h.model.Load() != nil {
		t.Fatal("accepted unadvertised model")
	}
	q.Model = model
	q.Effort = "high"
	info, err := b.Start(ctx, q)
	if err != nil || !isCLI(info.ID) || !info.Created {
		t.Fatal("start", info, err)
	}
	wait := func(id string, count int) {
		t.Helper()
		for i := 0; i < 80; i++ {
			page, err := b.History(ctx, session.History{SessionID: id, Limit: 16, Wake: true})
			if err == nil && len(page.Entries) >= count && page.Entries[len(page.Entries)-1].Text == "Ready" {
				return
			}
			if ctx.Err() != nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("history never reached %d entries, model %+v", count, h.model.Load())
	}
	wait(info.ID, 2)
	if r := h.model.Load(); r == nil || r.Model != model || r.Output.Effort != "high" || h.cliRequests.Load() != 1 || !h.cliFirst.Load() {
		t.Fatal("wrong first model", r)
	}
	t.Log("first outbound custom model without traits", h.model.Load().Model, h.model.Load().Output.Effort)
	if _, err := b.Commands(ctx, session.CommandsRead{SessionID: info.ID, Project: q.Project}); err == nil {
		t.Fatal("advertised commands on a worker with --disable-slash-commands")
	}
	value, err := b.Read(ctx, session.Read{SessionID: info.ID, Step: -1})
	completed, ok := value.(message.Delta)
	if err != nil || !ok || !completed.Final || completed.TurnID == "idle" {
		t.Fatal("missing completed CLI turn", err)
	}
	prediction, err := b.Predict(ctx, session.Predict{SessionID: info.ID, Project: q.Project, TurnID: completed.TurnID})
	if err != nil || prediction.Text != "Ready" || h.cliRequests.Load() != 2 {
		t.Fatal("isolated CLI fork", err)
	}
	if err = b.Send(ctx, message.Send{SessionID: info.ID, Text: "Follow up", Model: "magpie-cursor/grok4.7"}); err != nil {
		t.Fatal(err)
	}
	wait(info.ID, 4)
	if r := h.model.Load(); r == nil || r.Model != "magpie-cursor/grok4.7" {
		t.Fatal("wrong follow up", r)
	}
	if err = b.Send(ctx, message.Send{SessionID: info.ID, Text: "Third request", Model: model, Effort: "xhigh"}); err != nil {
		t.Fatal(err)
	}
	wait(info.ID, 6)
	if r := h.model.Load(); r == nil || r.Model != model || r.Output.Effort != "xhigh" {
		t.Fatal("custom follow up", r)
	}
	t.Log("custom follow-up", h.model.Load().Model, h.model.Load().Output.Effort)
	b.mu.Lock()
	r := b.cli.running[info.ID]
	if e := b.engines[info.ID]; e != nil {
		t.Log("worker state before shutdown", e.current.State)
	}
	b.mu.Unlock()
	a.Shutdown()
	<-r.done
	b = open()
	wait(info.ID, 6)
	t.Log("same ID resumed after daemon restart")
	h.model.Store(nil)
	q.Model = "magpie-cursor/grok4.7"
	q.Effort = "low"
	q.Text = "Independent first message two"
	child, err := b.Start(ctx, q)
	if err != nil || child.ID == info.ID {
		t.Fatal(err)
	}
	wait(child.ID, 2)
	if r := h.model.Load(); r == nil || r.Model != q.Model || r.Output.Effort != "low" {
		t.Fatalf("outbound override %+v", r)
	}
	t.Log("second outbound request", h.model.Load().Model, h.model.Load().Output.Effort)
}

// The official CLI, not a simulated hook, has to present both sides of
// the permission exchange before the bridge publishes a phone card.
func checkStandaloneTools(t *testing.T, ctx context.Context, owner *Adapter, b *bridge, h *offlineHost, projectID, model string, gap time.Duration) {
	t.Helper()
	file := filepath.Join(h.project, "proof.txt")
	h.next.Store(&fixtureObject{"name": "Write", "input": fixtureObject{"file_path": file, "content": "LABONLY"}})
	info, err := b.Start(ctx, session.Start{Agent: "cc", Project: projectID, Model: model, Text: "Standalone write"})
	if err != nil {
		t.Fatal(err)
	}
	read := session.Read{SessionID: info.ID, IncludeQuestion: true}
	next := func(name string, input fixtureObject) {
		t.Helper()
		h.next.Store(&fixtureObject{"name": name, "input": input})
		if err := b.Send(ctx, message.Send{SessionID: info.ID, Text: "Ask user about " + name}); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(desc string, test func(any) bool) {
		t.Helper()
		for i := 0; i < 100 && ctx.Err() == nil; i++ {
			v, _ := b.Read(ctx, read)
			if test(v) {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		v, _ := b.Read(ctx, read)
		t.Fatalf("%s not observed, last %.200v", desc, v)
	}
	finish := func(tid string) message.Delta {
		t.Helper()
		var d message.Delta
		wait("final", func(v any) bool { d, _ = v.(message.Delta); return d.Final && d.TurnID == tid })
		return d
	}
	pending := func() approval.Request {
		t.Helper()
		var req approval.Request
		wait("native approval", func(v any) bool { req, _ = v.(approval.Request); return req.HostManaged && req.Valid() })
		if req.ExpiresAtMS != 0 || req.Details == nil || req.Details.Negative != "decline" || req.Details.AllowSession || req.Details.Scoped() {
			t.Fatal("expected a native one-time approval")
		}
		return req
	}
	// A harmless echo is ordinarily allowed by the native engine. Use a
	// fresh, private marker as the command that actually requests approval.
	const command = "touch TAPITCC_NATIVE.txt"
	marker := filepath.Join(h.project, "TAPITCC_NATIVE.txt")
	for i, tc := range []struct{ tool, choice string }{{"Write", "deny"}, {"Write", "once"}, {"Bash", "deny"}, {"Bash", "once"}} {
		if i > 0 {
			if tc.tool == "Write" {
				next("Write", fixtureObject{"file_path": file, "content": "LABONLY"})
			} else {
				next("Bash", fixtureObject{"command": command})
			}
		}
		a := pending()
		details := a.Details
		if tc.tool == "Write" {
			if details.Operation != "create" || details.TargetKind != "file" || details.Target != filepath.Base(file) || details.Content != "LABONLY" {
				t.Fatal("wrong write details")
			}
		} else if details.Operation != "command" || details.TargetKind != "project" ||
			details.Target != filepath.Base(h.project) || details.Content != command {
			t.Fatal("wrong command details")
		}
		if i == 1 && gap > 0 {
			start := time.Now()
			t.Log("holding", start.UTC(), a.CallID)
			if err := b.Close(); err != nil {
				t.Fatal(err)
			}
			time.Sleep(gap)
			if r := pending(); a.Ref != r.Ref {
				t.Fatal("request changed")
			}
			t.Log("same reference after", time.Since(start), time.Now().UTC())
		}
		if tc.tool == "Write" {
			if _, err := os.Lstat(file); !os.IsNotExist(err) {
				t.Fatal("write before confirmation")
			}
		} else if _, err := os.Lstat(marker); !os.IsNotExist(err) {
			t.Fatal("command executed before confirmation")
		}
		d := approval.Decision{Ref: a.Ref, Choice: tc.choice}
		if err := b.Decide(ctx, d); err != nil {
			t.Fatal(err)
		}
		if err := b.Decide(ctx, d); err == nil {
			t.Fatal("duplicate accepted")
		}
		result := finish(a.TurnID)
		if tc.tool == "Write" {
			data, err := os.ReadFile(file)
			if tc.choice == "once" && string(data) != "LABONLY" || tc.choice == "deny" && !os.IsNotExist(err) {
				t.Fatalf("bad write result %.130s", result.Text)
			}
		} else if st, err := os.Lstat(marker); tc.choice == "once" && (err != nil || !st.Mode().IsRegular()) || tc.choice == "deny" && !os.IsNotExist(err) {
			t.Fatal("unexpected command result")
		}
		t.Log(tc.tool, tc.choice, "confirmed and duplicate refused")
		if i == 1 {
			next("Bash", fixtureObject{"command": "echo TAPITCC_NO_PROMPT"})
			wait("native echo without approval", func(v any) bool {
				if _, ok := v.(approval.Request); ok {
					t.Fatal("allowed echo generated a phone card")
				}
				d, ok := v.(message.Delta)
				return ok && d.Final && d.TurnID != a.TurnID && strings.Contains(d.Text, "TAPITCC_NO_PROMPT")
			})
			t.Log("native echo completed without an approval")
		}
	}
	other := filepath.Join(h.project, "cancel.txt")
	next("Write", fixtureObject{"file_path": other, "content": "cancel"})
	a := pending()
	if err := b.Stop(ctx, session.Stop{Target: session.Target{SessionID: info.ID, TurnID: a.TurnID}}); err != nil {
		t.Fatal(err)
	}
	finish(a.TurnID)
	if b.Decide(ctx, approval.Decision{Ref: a.Ref, Choice: "once"}) == nil {
		t.Fatal("stale grant")
	}
	if _, err := os.Lstat(other); !os.IsNotExist(err) {
		t.Fatal("write after cancel")
	}
	t.Log("stop withdrew original request")
	qs := []fixtureObject{
		{"question": "Which color?", "header": "Color", "multiSelect": false, "options": []fixtureObject{{"label": "Amber", "description": "warm"}, {"label": "Teal", "description": "cool"}}},
		{"question": "Which fruits?", "header": "Fruit", "multiSelect": true, "options": []fixtureObject{{"label": "Apple", "description": "red"}, {"label": "Pear", "description": "green"}}},
		{"question": "Other?", "header": "Other", "multiSelect": false, "options": []fixtureObject{{"label": "Black", "description": "dark"}, {"label": "Pink", "description": "light"}}},
	}
	next("AskUserQuestion", fixtureObject{"questions": qs})
	var q question.Request
	wait("native question", func(v any) bool { q, _ = v.(question.Request); return q.Valid() })
	reply := question.Answer{Ref: q.Ref, Answers: []question.Response{{ID: "q0", Selected: []int{1}}, {ID: "q1", Selected: []int{0, 1}}, {ID: "q2", Selected: []int{}, Custom: "PURPLE33"}}}
	if err := b.Answer(ctx, reply); err != nil {
		t.Fatal(err)
	}
	out := finish(q.TurnID)
	for _, value := range []string{"Teal", "Apple", "Pear", "PURPLE33"} {
		if !strings.Contains(out.Text, value) {
			t.Fatalf("missing %s, got %.200s", value, out.Text)
		}
	}
	if b.Answer(ctx, reply) == nil {
		t.Fatal("duplicate answer")
	}
	t.Log("independent CLI question returned selected, multiple and custom answers")

	// A worker that disappears during a native pending write has no surviving
	// pipe. Opening its history must not ask the model or replay the decision.
	former := filepath.Join(h.project, "unconfirmed.txt")
	next("Write", fixtureObject{"file_path": former, "content": "never"})
	stale := pending()
	before := h.cliRequests.Load()
	owner.Shutdown()
	opened, err := owner.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	b = opened.(*bridge)
	if _, err = b.History(ctx, session.History{SessionID: info.ID, Wake: true, Limit: 5}); err != nil {
		t.Fatal(err)
	}
	var interrupted message.Delta
	wait("interrupted", func(v any) bool {
		interrupted, _ = v.(message.Delta)
		return interrupted.Final && interrupted.State == "cancelled"
	})
	if h.cliRequests.Load() != before || b.Decide(ctx, approval.Decision{Ref: stale.Ref, Choice: "once"}) == nil {
		t.Fatal("stale request replay")
	}
	current := filepath.Join(h.project, "again.txt")
	h.next.Store(&fixtureObject{"name": "Write", "input": fixtureObject{"file_path": current, "content": "fresh"}})
	resume := session.Continue{Target: session.Target{SessionID: info.ID, TurnID: interrupted.TurnID}}
	if err = b.Continue(ctx, resume); err != nil {
		t.Fatal("explicit continuation", err)
	}
	if b.Continue(ctx, resume) == nil {
		t.Fatal("accepted duplicate continuation")
	}
	fresh := pending()
	if h.cliRequests.Load() != before+1 || fresh.CallID == stale.CallID || fresh.TurnID == stale.TurnID ||
		fresh.Details.Operation != "create" || fresh.Details.Target != filepath.Base(current) || fresh.Details.Content != "fresh" {
		t.Fatal("missing new request")
	}
	if err = b.Decide(ctx, approval.Decision{Ref: fresh.Ref, Choice: "once"}); err != nil {
		t.Fatal(err)
	}
	finish(fresh.TurnID)
	if _, err = os.Lstat(former); !os.IsNotExist(err) {
		t.Fatal("old file written")
	}
	if data, err := os.ReadFile(current); err != nil || string(data) != "fresh" {
		t.Fatal("fresh write missing")
	}
	if mark, err := b.cliMarker(info.ID, false); err != nil || mark != nil {
		t.Fatal("marker retained")
	}
	t.Log("worker restart: no replay, explicit continuation, fresh one-time write")

}

// Native automatic edits, explicit host denials and Tapit's independent
// tool boundary should all finish without an interactive authorization.
func checkStandalonePolicy(t *testing.T, ctx context.Context, b *bridge, h *offlineHost, projectID, model, mode string) {
	t.Helper()
	var id, last string
	for _, name := range []string{"allowed.txt", "protected.txt", "outside.go"} {
		path := filepath.Join(h.project, name)
		h.next.Store(&fixtureObject{"name": "Write", "input": fixtureObject{"file_path": path, "content": "LOCAL_ONLY"}})
		if id == "" {
			info, err := b.Start(ctx, session.Start{Agent: "cc", Project: projectID, Model: model, Text: "Local write"})
			if err != nil {
				t.Fatal(err)
			}
			id = info.ID
		} else if err := b.Send(ctx, message.Send{SessionID: id, Text: "Next local write"}); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(30 * time.Millisecond) {
			v, _ := b.Read(ctx, session.Read{SessionID: id, Step: -1})
			if _, pending := v.(approval.Request); pending {
				t.Fatal("unexpected phone approval for", name)
			}
			if d, ok := v.(message.Delta); ok && d.Final && d.TurnID != "" && d.TurnID != "idle" && d.TurnID != last {
				last = d.TurnID
				break
			}
			if time.Now().After(deadline) || ctx.Err() != nil {
				t.Fatal("missing terminal turn", name)
			}
		}
		policy, err := b.Permissions(ctx, permission.Read{SessionID: id})
		if err != nil || policy.Mode != mode {
			t.Fatalf("host mode changed: got %q want %q (%v)", policy.Mode, mode, err)
		}
		raw, err := os.ReadFile(path)
		if name == "allowed.txt" && string(raw) != "LOCAL_ONLY" || name != "allowed.txt" && !os.IsNotExist(err) {
			t.Fatalf("unexpected tool effect under %s for %s", mode, name)
		}
		t.Log(mode, name, "expected file effect without a phone approval")
	}
}
