//go:build darwin

package cc

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"tapit/protocol/approval"
	"tapit/protocol/session"
)

func TestCLIGrants(t *testing.T) {
	b, p := stubCLI(t)
	b.cfg.CommandRoot = p.Path
	b.cfg.WriteRoot = p.Path
	for _, tc := range []struct {
		enabled, probe, other bool
		tools                 string
	}{
		{false, false, false, "AskUserQuestion"},
		{true, true, false, "AskUserQuestion"},
		{true, false, true, "AskUserQuestion"},
		{true, false, false, "AskUserQuestion,Write,Bash"},
	} {
		b.cfg.CLITools = tc.enabled
		target := p
		if tc.other {
			target.Path += "other"
		}
		opt := settings{Launch: &launchSpec{Probe: tc.probe}}
		tools := b.cliTools(target, &opt)
		if tools != tc.tools || (opt.WriteRoot == p.Path) != strings.Contains(tools, "Write") ||
			(opt.CommandRoot == p.Path) != strings.Contains(tools, "Bash") {
			t.Fatal("grant mismatch", tools)
		}
	}
}

func TestCLINativeInput(t *testing.T) {
	checked := event{Command: true, Call: "call", Content: "echo lab", CLIInput: json.RawMessage(`{"command":"echo lab","timeout":1500}`)}
	p := cliPrompt{Kind: "can_use_tool", Tool: "Bash", Call: "call", Input: json.RawMessage(`{"timeout":1500,"command":"echo lab"}`)}
	if !p.matches(checked) {
		t.Fatal("original request")
	}
	for _, bad := range []string{`{"command":"echo lab"}`, `{"command":"echo lab","timeout":2000}`, `{"command":"echo lab","run_in_background":true}`, `{"command":"echo lab","dangerouslyDisableSandbox":true}`, `{"command":"echo lab","TIMEOUT":1500,"other":true}`} {
		changed := p
		changed.Input = json.RawMessage(bad)
		if changed.matches(checked) {
			t.Fatal(bad)
		}
		changedCheck := checked
		changedCheck.CLIInput = changed.Input
		if strings.Contains(bad, "true") && changed.matches(changedCheck) {
			t.Fatal("invalid field", bad)
		}
	}
	for _, change := range []func(*cliPrompt){
		func(p *cliPrompt) { p.Policy = true }, func(p *cliPrompt) { p.Agent = "other" }, func(p *cliPrompt) { p.Rule = "policySettings" },
		func(p *cliPrompt) { p.Call = "reused" }, func(p *cliPrompt) { p.Kind = "other" }, func(p *cliPrompt) { p.Rule = "unknown" }, func(p *cliPrompt) { p.Tool = "Write" },
	} {
		bad := p
		change(&bad)
		if bad.matches(checked) {
			t.Fatal("changed origin")
		}
	}
}

type cliSink chan []byte

func (c cliSink) Write(p []byte) (int, error) { c <- bytes.Clone(p); return len(p), nil }
func (c cliSink) Close() error                { return nil }

func TestCLICardLifecycle(t *testing.T) {
	for _, tc := range []string{"confirm", "reject", "changed", "mode", "cancel", "turn", "lost", "expired", "overlap", "missing-check"} {
		t.Run(tc, func(t *testing.T) {
			b, p := stubCLI(t)
			b.cfg.CLITools = true
			b.cfg.WriteRoot = p.Path
			sink := make(cliSink, 3)
			id := "cli_" + uuid.NewString()
			_, cancel := context.WithCancel(t.Context())
			defer cancel()
			r := &cliRun{spec: launchSpec{Session: id[4:], Instance: uuid.NewString()}, project: p.ID, cancel: cancel, input: sink, done: make(chan struct{})}
			b.cli.running[id] = r
			defer func() { b.mu.Lock(); delete(b.cli.running, id); close(r.done); b.mu.Unlock() }()
			info := session.Info{ID: id, Project: p.ID}
			if err := b.remember(info); err != nil {
				t.Fatal(err)
			}
			b.cli.saved[id] = info
			version := uint64(3)
			mode := modeReport{Value: "default", Version: &version}
			ev := event{ID: id, SID: id[4:], Launch: r.spec.Instance, Project: p.ID, Self: &info, Turn: &turn{TID: "tid", State: "running"}, Mode: &mode}
			if b.handle("/poll", ev) == nil {
				t.Fatal("initial poll")
			}
			path := filepath.Join(p.Path, "check.txt")
			original, _ := json.Marshal(map[string]string{"file_path": path, "content": "one"})
			checked := event{ID: id, SID: id[4:], Launch: r.spec.Instance, Project: p.ID, TID: "tid", Mode: &mode, Call: "call", Path: path, Content: "one", CLIInput: original}
			wrong := checked
			wrong.Launch = "previous"
			if b.handle("/cli-check", wrong) != nil || b.challenge(checked) != nil {
				t.Fatal("stale Mod check")
			}
			if tc != "missing-check" && b.handle("/cli-check", checked) == nil {
				t.Fatal("no native check")
			}
			if b.engines[id].ask != nil {
				t.Fatal("premature card")
			}
			s := &cliStream{b: b, id: id, r: r}
			request := cliEnvelope{Type: "control_request", RequestID: uuid.NewString(), Request: cliPrompt{Kind: "can_use_tool", Tool: "Write", Input: original, Call: "call"}}
			buf, _ := json.Marshal(request)
			s.Write([]byte("{\"type\":\"assistant\",\"text\":\"control_request\"}\n"))
			s.Write(buf[:40])
			s.Write(append(buf[40:], '\n'))
			e := b.engines[id]
			if tc != "missing-check" {
				if e.ask == nil || !e.ask.open() || e.ask.req.ExpiresAtMS != 0 {
					t.Fatal("no native card")
				}
				decision := approval.Decision{Ref: e.ask.req.Ref, Choice: "once"}
				b.mu.Lock()
				switch tc {
				case "reject":
					decision.Choice = "deny"
				case "changed":
					if err := os.WriteFile(path, []byte("external"), 0600); err != nil {
						b.mu.Unlock()
						t.Fatal(err)
					}
				case "mode":
					other := uint64(4)
					ev.Mode = &modeReport{Value: "default", Version: &other}
					b.handle("/poll", ev)
				case "turn":
					e.update(turn{TID: "after", State: "running"})
				case "lost":
					e.seen = time.Now().Add(-2 * engineTTL)
					b.handle("/poll", ev)
				case "expired":
					e.ask.lease = time.Now().Add(-time.Second)
					b.handle("/poll", ev)
				case "overlap":
					if b.handle("/cli-check", checked) != nil {
						b.mu.Unlock()
						t.Fatal("parallel check")
					}
				}
				b.mu.Unlock()
				if tc == "cancel" {
					s.handle(cliEnvelope{RequestID: request.RequestID, Type: "control_cancel_request"})
				}
				want := tc == "confirm" || tc == "reject" || tc == "overlap"
				if err := b.Decide(t.Context(), decision); (err == nil) != want {
					t.Fatal("unexpected delivery", err)
				}
				if b.Decide(t.Context(), decision) == nil {
					t.Fatal("duplicate")
				}
			}
			select {
			case raw := <-sink:
				allowed := tc == "confirm" || tc == "overlap"
				if bytes.Contains(raw, []byte(`"behavior":"allow"`)) != allowed ||
					bytes.Contains(raw, []byte("updatedInput")) != allowed || !bytes.Contains(raw, []byte(request.RequestID)) || bytes.Contains(raw, []byte("updatedPermissions")) {
					t.Fatal("wrong decision")
				}
			case <-time.After(time.Second):
				t.Fatal("missing response")
			}
		})
	}
}

// Run the actual launcher against a synthetic executable. It only records
// argv in this fixture's project and then exits.
func TestCLIWorkerDoesNotInjectPolicy(t *testing.T) {
	b, p := stubCLI(t)
	root := filepath.Dir(p.Path)
	t.Setenv("HOME", root)
	t.Setenv("TMPDIR", root)
	b.cfg.WriteRoot, b.cfg.CommandRoot, b.cfg.CLITools = p.Path, p.Path, true
	if err := os.WriteFile(b.cfg.CLIPath, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > ./arguments\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, probe := range []bool{false, true} {
		info := session.Info{ID: "cli_" + uuid.NewString(), Project: p.ID}
		r, err := b.launch(t.Context(), p, info, probe, false)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-r.done:
		case <-time.After(3 * time.Second):
			t.Fatal("worker did not exit")
		}
		args, err := os.ReadFile(filepath.Join(p.Path, "arguments"))
		if err != nil {
			t.Fatal(err)
		}
		for _, flag := range []string{"--settings\n", "--permission-mode", "--allowedTools", "--dangerously-skip-permissions", "--allow-dangerously-skip-permissions"} {
			if strings.Contains(string(args), flag) {
				t.Fatalf("injected %s", flag)
			}
		}
		if !strings.Contains(string(args), "--setting-sources\nuser\n") || !strings.Contains(string(args), "--strict-mcp-config\n") ||
			strings.Contains(string(args), "--permission-prompt-tool\nstdio\n") == probe ||
			strings.Contains(string(args), "--tools\nAskUserQuestion,Write,Bash\n") == probe ||
			strings.Contains(string(args), "--tools\nAskUserQuestion\n") != probe {
			t.Fatal("wrong CLI tool or control scope")
		}
	}
}

func TestCLINativeScopeDoesNotArmPrompt(t *testing.T) {
	for _, mode := range []string{"default", "acceptEdits", "auto", "plan", "bypassPermissions", "dontAsk"} {
		t.Run(mode, func(t *testing.T) {
			b, p := stubCLI(t)
			b.cfg.CLITools, b.cfg.WriteRoot, b.cfg.CommandRoot = true, p.Path, p.Path
			id := "cli_" + uuid.NewString()
			info := session.Info{ID: id, Project: p.ID}
			if err := b.remember(info); err != nil {
				t.Fatal(err)
			}
			sink := make(cliSink, 4)
			r := &cliRun{spec: launchSpec{Session: id[4:], Instance: uuid.NewString()}, project: p.ID, cancel: func() {}, input: sink, done: make(chan struct{})}
			b.cli.saved[id], b.cli.running[id] = info, r
			defer func() { b.mu.Lock(); delete(b.cli.running, id); close(r.done); b.mu.Unlock() }()
			ver := uint64(0)
			ev := event{ID: id, SID: r.spec.Session, Launch: r.spec.Instance, Project: p.ID, Self: &info, Turn: &turn{TID: "turn", State: "running"}, Mode: &modeReport{Value: mode, Version: &ver}}
			if b.dispatch("/poll", ev) == nil {
				t.Fatal("unbound worker")
			}
			ev.Key, ev.TID, ev.Call, ev.Command, ev.Path, ev.Content = "scope", "turn", "tool", true, p.Path, "echo demo"
			ev.CLIInput = json.RawMessage(`{"command":"echo demo"}`)
			if got, ok := b.dispatch("/cli-check", ev).(map[string]any); !ok || got["scope"] != true || got["call"] != ev.Call ||
				b.engines[id].ask != nil || r.control.check != nil || r.control.pending != nil {
				t.Fatal("scope-only validation armed an approval or lost host mode")
			}
			for _, bad := range []string{`{"command":"echo wrong"}`, `{"command":"echo demo","dangerouslyDisableSandbox":true}`, `{"command":"echo demo","run_in_background":true}`, `{"command":"echo demo","extraPermission":true}`} {
				v := ev
				v.CLIInput = json.RawMessage(bad)
				if b.dispatch("/cli-check", v) != nil {
					t.Fatal("accepted invalid scope input")
				}
			}
			for _, name := range []string{"linked.txt", "outside.go", "outside/sub.txt", "../outside.txt", "good.md"} {
				v := ev
				v.Path, v.Command, v.Content = filepath.Join(p.Path, name), false, "sample"
				if name == "linked.txt" {
					if err := os.Symlink(filepath.Join(p.Path, "other"), v.Path); err != nil {
						t.Fatal(err)
					}
				}
				v.CLIInput, _ = json.Marshal(map[string]string{"file_path": v.Path, "content": v.Content})
				if ok := b.dispatch("/cli-check", v) != nil; ok != (name == "good.md") {
					t.Fatalf("wrong scope for %s", name)
				}
			}
			stream := &cliStream{b: b, id: id, r: r}
			frame := cliEnvelope{Type: "control_request", RequestID: uuid.NewString(), Request: cliPrompt{Kind: "can_use_tool", Tool: "Bash", Call: ev.Call, Input: ev.CLIInput}}
			stream.handle(frame)
			select {
			case reply := <-sink:
				if !bytes.Contains(reply, []byte(`"behavior":"deny"`)) {
					t.Fatal("scope became a grant")
				}
			case <-time.After(time.Second):
				t.Fatal("unarmed prompt was not declined")
			}
			if b.engines[id].ask != nil || r.control.pending != nil {
				t.Fatal("unarmed request was displayed")
			}
			ev.Key = ""
			expected := mode != "bypassPermissions" && mode != "dontAsk"
			if ok := b.dispatch("/cli-check", ev) != nil; ok != expected || b.engines[id].ask != nil {
				t.Fatal("check alone must not display a card")
			}
			if !expected {
				return
			}
			frame.RequestID = uuid.NewString()
			stream.handle(frame)
			b.mu.Lock()
			e := b.engines[id]
			if e.ask == nil || !e.ask.open() {
				b.mu.Unlock()
				t.Fatal("missing real prompt")
			}
			card := e.ask.req
			b.mu.Unlock()
			if err := b.Decide(t.Context(), approval.Decision{Ref: card.Ref, Choice: "deny"}); err != nil {
				t.Fatal(err)
			}
			if reply := <-sink; !bytes.Contains(reply, []byte(`"behavior":"deny"`)) {
				t.Fatal("wrong response")
			}
		})
	}
}
