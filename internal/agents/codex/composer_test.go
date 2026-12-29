package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tapit/protocol/session"
)

type composerFixture struct {
	*sessionFixture
	row  thread
	last turn
}

func newComposerFixture(t *testing.T) *composerFixture {
	f := newSessionFixtureWithCatalog(t, true)
	f.client.management = true
	f.client.cfg.Commands = false // Shell approvals are unrelated to slash commands.
	row := f.row(tid)
	row.CanAcceptDirectInput = new(true)
	row.Source = json.RawMessage(`"vscode"`)
	return &composerFixture{sessionFixture: f, row: row, last: turn{ID: "latest", Status: "completed"}}
}

type composerResult[T any] struct {
	out T
	err error
}

func composerRPC[T any](fn func() (T, error)) <-chan composerResult[T] {
	ch := make(chan composerResult[T], 1)
	go func() { out, err := fn(); ch <- composerResult[T]{out, err} }()
	return ch
}

func composerDone[T any](f *composerFixture, ch <-chan composerResult[T], success bool) T {
	f.t.Helper()
	select {
	case r := <-ch:
		if success != (r.err == nil) {
			f.t.Fatalf("success=%v, error=%v", success, r.err)
		}
		return r.out
	case extra := <-f.calls:
		f.t.Fatal("unexpected call", extra.Method)
	case <-time.After(2 * time.Second):
		f.t.Fatal("no result")
	}
	var zero T
	return zero
}

func (f *composerFixture) readTarget() {
	f.t.Helper()
	list := f.next("thread/list")
	var q struct {
		CurrentAccountOnly bool
		IncludedThreadIDs  []string
	}
	if json.Unmarshal(list.Params, &q) != nil || !q.CurrentAccountOnly || len(q.IncludedThreadIDs) != 1 || q.IncludedThreadIDs[0] != tid {
		f.t.Fatal("wrong catalog selection")
	}
	// The index can omit direct-input support. Only thread/read supplies it.
	row := f.sessionFixture.row(tid)
	row.Source = f.row.Source
	list.reply(object{"data": []thread{row}})
	read := f.next("thread/read")
	var fields object
	if json.Unmarshal(read.Params, &fields) != nil || fields["threadId"] != tid || fields["includeTurns"] != false {
		f.t.Fatal("unsafe thread read")
	}
	read.reply(object{"thread": f.row})
}

func (f *composerFixture) idle() {
	f.t.Helper()
	f.readTarget()
	f.next("thread/queue/list").reply(object{"data": []object{}})
	last := f.next("thread/turns/list")
	var fields object
	if json.Unmarshal(last.Params, &fields) != nil || fields["threadId"] != tid || fields["itemsView"] != "notLoaded" || fields["sortDirection"] != "desc" || fields["limit"] != float64(1) {
		f.t.Fatal("not a metadata-only latest turn read")
	}
	last.reply(object{"data": []turn{f.last}})
}

func (f *composerFixture) skill() slashSkill {
	f.t.Helper()
	path := filepath.Join(f.project.Dir, "SKILL.md")
	if err := os.WriteFile(path, []byte("private fixture content"), 0600); err != nil {
		f.t.Fatal(err)
	}
	return slashSkill{Name: "check-layout", Scope: "repo", Path: path, Description: "Check layout", Enabled: true}
}

func (f *composerFixture) menu(reload bool, skills ...slashSkill) {
	f.t.Helper()
	f.idle()
	call := f.next("skills/list")
	var params struct {
		Cwds        []string
		ForceReload bool
	}
	if json.Unmarshal(call.Params, &params) != nil || len(params.Cwds) != 1 || params.Cwds[0] != f.project.Dir || params.ForceReload != reload {
		f.t.Fatal("skill scope or cache mismatch")
	}
	call.reply(object{"data": []object{{"cwd": f.project.Dir, "skills": skills, "errors": []object{}}}})
	f.idle()
}

func (f *composerFixture) commands(skills ...slashSkill) session.Commands {
	f.t.Helper()
	q := session.CommandsRead{SessionID: prefix + tid, Project: f.project.ID}
	ch := composerRPC(func() (session.Commands, error) { return f.client.Commands(f.t.Context(), q) })
	f.menu(false, skills...)
	r := composerDone(f, ch, true)
	if !r.Valid() || r.SessionID != q.SessionID || r.Project != q.Project {
		f.t.Fatal("invalid command menu")
	}
	return r
}

func TestCodexStructuredCommands(t *testing.T) {
	for _, tc := range []struct{ name, args, method string }{
		{"compact", "", "thread/compact/start"},
		{"review", "", "review/start"},
		{"review", "Check for regressions", "review/start"},
		{"check-layout", "on mobile", "turn/start"},
	} {
		t.Run(tc.name+tc.args, func(t *testing.T) {
			f := newComposerFixture(t)
			skill := f.skill()
			list := f.commands(skill)
			if len(list.Items) != 3 || list.Incomplete {
				t.Fatal("missing commands", list)
			}
			buf, _ := json.Marshal(list)
			if bytes.Contains(buf, []byte(f.project.Dir)) || bytes.Contains(buf, []byte("private fixture")) {
				t.Fatal("skill path or contents leaked")
			}
			q := session.RunCommand{SessionID: list.SessionID, Project: list.Project, Confirmed: true, Args: tc.args}
			for _, cmd := range list.Items {
				if cmd.Name == tc.name {
					q.ID = cmd.ID
				}
			}
			ch := composerRPC(func() (session.CommandResult, error) { return f.client.RunCommand(t.Context(), q) })
			f.menu(true, skill)
			req := f.next(tc.method)
			var fields object
			if json.Unmarshal(req.Params, &fields) != nil || fields["threadId"] != tid {
				t.Fatal("wrong target")
			}
			started := turn{ID: "next", Status: "inProgress"}
			switch tc.method {
			case "review/start":
				target := fields["target"].(map[string]any)
				if len(fields) != 3 || fields["delivery"] != "inline" || tc.args == "" && target["type"] != "uncommittedChanges" ||
					tc.args != "" && (target["type"] != "custom" || target["instructions"] != tc.args) {
					t.Fatal("wrong review target")
				}
				req.reply(object{"reviewThreadId": tid, "turn": started})
			case "thread/compact/start":
				if len(fields) != 1 {
					t.Fatal("unexpected compaction overrides")
				}
				req.reply(object{})
			case "turn/start":
				var v struct {
					Input []struct{ Type, Name, Path, Text string }
				}
				if len(fields) != 2 || json.Unmarshal(req.Params, &v) != nil || len(v.Input) != 2 || v.Input[0].Type != "text" ||
					v.Input[0].Text != "$check-layout on mobile" || v.Input[1].Type != "skill" || v.Input[1].Path != skill.Path || v.Input[1].Name != skill.Name {
					t.Fatal("not a native skill request")
				}
				req.reply(object{"turn": started})
			}
			out := composerDone(f, ch, true)
			if !out.Valid() || !out.Started || out.ID != q.ID || out.Project != q.Project || out.SessionID != q.SessionID {
				t.Fatal("wrong command receipt")
			}
		})
	}
}

func TestCodexCommandAllowlistRechecked(t *testing.T) {
	for _, reason := range []string{"unconfirmed", "unknown", "changed", "disabled", "ambiguous", "scope", "outside", "new-turn", "compact-args", "wrong-review-target", "lost-receipt"} {
		t.Run(reason, func(t *testing.T) {
			f := newComposerFixture(t)
			skill := f.skill()
			list := f.commands(skill)
			q := session.RunCommand{SessionID: list.SessionID, Project: list.Project, ID: list.Items[2].ID, Confirmed: true}
			current := []slashSkill{skill}
			switch reason {
			case "unconfirmed":
				q.Confirmed = false
			case "unknown":
				q.ID = "shell"
			case "changed":
				current[0].Description = "Changed"
			case "disabled":
				current[0].Enabled = false
			case "ambiguous":
				current = append(current, skill)
			case "scope":
				current[0].Scope = "user"
			case "outside":
				current[0].Path = filepath.Join(t.TempDir(), "SKILL.md")
			case "new-turn":
				f.last.ID = "new"
			case "compact-args":
				q.ID = list.Items[0].ID
				q.Args = "invalid"
			case "wrong-review-target":
				q.ID = list.Items[1].ID
			}
			ch := composerRPC(func() (session.CommandResult, error) { return f.client.RunCommand(t.Context(), q) })
			if q.Confirmed {
				f.menu(true, current...)
			}
			switch reason {
			case "wrong-review-target":
				f.next("review/start").reply(object{"reviewThreadId": foreign, "turn": turn{ID: "new", Status: "inProgress"}})
			case "lost-receipt":
				f.next("turn/start").reply(nil)
			}
			if out := composerDone(f, ch, false); out.Started {
				t.Fatal("reported a rejected command as started")
			}
			if reason == "lost-receipt" {
				retry := composerRPC(func() (session.CommandResult, error) { return f.client.RunCommand(t.Context(), q) })
				f.idle()
				composerDone(f, retry, false)
				if next := f.commands(skill); next.Items[2].ID == q.ID {
					t.Fatal("reissued a consumed handle")
				}
			}
		})
	}
}

func TestCodexCommandNamesAndMetadata(t *testing.T) {
	f := newComposerFixture(t)
	skill := f.skill()
	for _, name := range []string{"review", "MODEL", "login", "shell", "archive", "approval", "!test", ".hidden", "two words"} {
		blocked := skill
		blocked.Name = name
		if _, ok := blocked.projectSkill(f.project); ok {
			t.Fatal("unsafe skill name", name)
		}
	}
	skill.Description = "See " + skill.Path
	list := f.commands(skill)
	if len(list.Items) != 3 || list.Items[2].Description != "" {
		t.Fatal("project path escaped in description")
	}
}

func (f *composerFixture) predict(ctx context.Context) <-chan composerResult[session.Prediction] {
	q := session.Predict{SessionID: prefix + tid, Project: f.project.ID, TurnID: "latest"}
	return composerRPC(func() (session.Prediction, error) { return f.client.Predict(ctx, q) })
}

func TestCodexPredictionIsBoundToCompletedTurn(t *testing.T) {
	for _, tc := range []struct {
		name string
		text any
		want string
	}{
		{"plain", "Add a test", "Add a test"}, {"no-text", nil, ""}, {"multiple-lines", "one\ntwo", ""},
		{"long", strings.Repeat("a", 513), ""}, {"slash", "/compact", ""}, {"fullwidth", "／review", ""},
		{"no-candidate", "NONE", ""}, {"shell", "!pwd", ""}, {"unsafe", "access_token=synthetic", ""},
		{"wrong-source", "discard", ""}, {"new-turn", "discard", ""}, {"revoked", "discard", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newComposerFixture(t)
			ch := f.predict(t.Context())
			f.idle()
			req := f.next("thread/sample")
			var p object
			if json.Unmarshal(req.Params, &p) != nil || p["threadId"] != tid || p["expectedTurnId"] != "latest" || p["stream"] != false ||
				p["allowInProgressTurn"] != false || p["disableMcp"] != true || p["interruptOnCancel"] != true || p["prompt"] != predictionPrompt {
				t.Fatal("unsafe sample parameters")
			}
			reply := object{"sourceTurnId": "latest", "text": tc.text}
			if tc.name == "wrong-source" {
				reply["sourceTurnId"] = "wrong"
			}
			req.reply(reply)
			switch tc.name {
			case "wrong-source":
			case "revoked":
				f.next("thread/list").reply(object{"data": []thread{}})
			case "new-turn":
				f.last.ID = "new"
				f.idle()
			default:
				f.idle()
			}
			ok := tc.name != "wrong-source" && tc.name != "revoked" && tc.name != "new-turn"
			got := composerDone(f, ch, ok)
			if got.Text != tc.want || ok && (!got.Valid() || got.SessionID != prefix+tid || got.Project != f.project.ID || got.TurnID != "latest") {
				t.Fatal("invalid suggestion", got)
			}
		})
	}
}

func TestCodexComposerRefusesUnsafeTargets(t *testing.T) {
	for _, reason := range []string{"unsupported", "other-project", "unloaded", "read-only", "unknown", "busy", "queued", "pending", "stale", "interrupted", "failed", "conflicting-status"} {
		t.Run(reason, func(t *testing.T) {
			f := newComposerFixture(t)
			switch reason {
			case "unsupported":
				f.client.management = false
			case "unloaded":
				f.row.Status.Type = "notLoaded"
			case "read-only":
				f.row.CanAcceptDirectInput = new(false)
			case "unknown":
				f.row.CanAcceptDirectInput = nil
			case "busy":
				f.row.Status.Type = "active"
			case "pending":
				s := f.client.bind(f.project, tid)
				s.syncTurn(f.last)
				s.pending = []*request{{}}
			case "conflicting-status":
				f.client.bind(f.project, tid).syncTurn(turn{ID: f.last.ID, Status: "failed"})
			case "stale":
				f.last.ID = "other"
			case "interrupted", "failed":
				f.last.Status = reason
			}
			ch := f.predict(t.Context())
			switch reason {
			case "unsupported":
			case "other-project":
				f.row.ProjectID = "other"
				f.next("thread/list").reply(object{"data": []thread{f.row}})
			case "unloaded", "read-only", "unknown", "busy":
				f.readTarget()
			case "queued":
				f.readTarget()
				f.next("thread/queue/list").reply(object{"data": []object{{}}})
			default:
				f.idle()
			}
			composerDone(f, ch, false)
		})
	}
}

func TestCodexPredictionCancelDoesNotInterruptTurn(t *testing.T) {
	f := newComposerFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ch := f.predict(ctx)
	f.idle()
	sample := f.next("thread/sample")
	// A paired sender must be free to take the same session lock.
	short, done := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer done()
	unlock, err := f.client.sessions.acquire(short, tid)
	if err != nil {
		t.Fatal("prediction stalled the session")
	}
	unlock()
	cancel()
	stop := f.next("thread/sample/cancel")
	var p struct{ RequestID json.RawMessage }
	if json.Unmarshal(stop.Params, &p) != nil || !bytes.Equal(p.RequestID, sample.ID) {
		t.Fatal("wrong sample cancelled")
	}
	stop.reply(object{})
	composerDone(f, ch, false)
	f.client.mu.Lock()
	defer f.client.mu.Unlock()
	if len(f.client.requests) != 0 || len(f.client.states) != 0 {
		t.Fatal("leaked call or resumed history")
	}
}
