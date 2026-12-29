package codex

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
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
		if name, _ := blocked.menuName("", f.project); name != "" {
			t.Fatal("unsafe skill name", name)
		}
	}
	skill.Description = "See " + skill.Path
	list := f.commands(skill)
	if len(list.Items) != 3 || list.Items[2].Description != "" {
		t.Fatal("project path escaped in description")
	}
}

func TestInstalledCodexSkillsKeepNativeIdentity(t *testing.T) {
	f := newComposerFixture(t)
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.client.serverHome = home
	skill := func(name, scope, plugin, dir string) slashSkill {
		t.Helper()
		path := filepath.Join(home, dir, "SKILL.md")
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("internal fixture"), 0600); err != nil {
			t.Fatal(err)
		}
		return slashSkill{Name: name, Path: path, Scope: scope, Enabled: true, PluginID: plugin}
	}
	const app = "app-123456789012345678901234567890ab"
	plugin := skill(app+":mobile", "user", app+"@market", "plugins/cache/market/"+app+"/1/skills/mobile")
	user := skill("notes", "user", "", "skills/notes")
	system := skill("imagegen", "system", "", "skills/.system/imagegen")
	suite := skill("pages:write-page", "user", "pages@market", "plugins/cache/market/pages/1/skills/write-page")
	catalog := []slashSkill{plugin, user, system, suite}
	list := f.commands(catalog...)
	if len(list.Items) != 6 || list.Items[2].Name != "mobile" || list.Items[2].Source != "plugin" ||
		list.Items[3].Source != "user" || list.Items[4].Source != "skill" || list.Items[5].Name != suite.Name || list.Incomplete {
		t.Fatal("installed skill missing", list)
	}
	wire, _ := json.Marshal(list)
	for _, private := range []string{home, app, "SKILL.md", "internal fixture"} {
		if bytes.Contains(wire, []byte(private)) {
			t.Fatal("leaked local skill metadata")
		}
	}
	q := session.RunCommand{SessionID: list.SessionID, Project: list.Project, ID: list.Items[2].ID, Args: "example", Confirmed: true}
	ch := composerRPC(func() (session.CommandResult, error) { return f.client.RunCommand(t.Context(), q) })
	f.menu(true, catalog...)
	call := f.next("turn/start")
	var params struct {
		Input []struct{ Type, Name, Path, Text string }
	}
	if json.Unmarshal(call.Params, &params) != nil || len(params.Input) != 2 ||
		params.Input[0].Text != "$"+plugin.Name+" example" || params.Input[1].Type != "skill" ||
		params.Input[1].Name != plugin.Name || params.Input[1].Path != plugin.Path {
		t.Fatal("plugin did not receive its original host name and path")
	}
	call.reply(object{"turn": turn{ID: "started", Status: "inProgress"}})
	composerDone(f, ch, true)
	ambiguous := user
	ambiguous.Name = "mobile"
	if result := f.commands(ambiguous, plugin); len(result.Items) != 2 || !result.Incomplete {
		t.Fatal("ambiguous alias allowed")
	}
	state := f.client.bind(f.project, tid)
	state.syncTurn(f.last)
	state.policy.commands.DisabledPluginIDs = []string{plugin.PluginID}
	if result := f.commands(plugin); len(result.Items) != 2 {
		t.Fatal("thread-disabled plugin allowed")
	}
	for _, bad := range []slashSkill{
		{Name: "notes", Scope: "user", Path: plugin.Path, Enabled: true},
		{Name: "mobile", Scope: "repo", Path: user.Path, Enabled: true},
		{Name: "pages:wrong", Scope: "user", PluginID: suite.PluginID, Path: plugin.Path, Enabled: true},
		{Name: "plan", Scope: "user", Path: user.Path, Enabled: true},
		{Name: "other", Scope: "system", Path: user.Path, Enabled: true},
	} {
		if result := f.commands(bad); len(result.Items) != 2 {
			t.Fatal("accepted wrong scope or reserved name", bad.Name)
		}
	}
}

func TestInlineReviewUsesOnlyCorroboratedTurn(t *testing.T) {
	for _, tc := range []string{"inline", "unrelated", "newer", "no-marker"} {
		t.Run(tc, func(t *testing.T) {
			c, s := example(t)
			s.syncTurn(turn{ID: "prior", Status: "completed"})
			start := func(id string) {
				sendEvent(c, "turn/started", object{"threadId": tid, "turn": turn{ID: id, Status: "inProgress"}}, "")
			}
			item := func(id, kind string) {
				sendEvent(c, "item/started", object{"threadId": tid, "turnId": id, "item": object{"type": kind, "id": "i"}}, "")
			}
			if tc != "no-marker" {
				item("review", "enteredReviewMode")
			}
			start("temporary")
			if tc == "newer" {
				start("newer")
			}
			if tc == "unrelated" {
				item("temporary", "userMessage")
			}
			item("review", "userMessage")
			sendEvent(c, "turn/completed", object{"threadId": tid, "turn": turn{ID: "review", Status: "completed"}}, "")
			if tc == "inline" {
				if s.turnID != "review" || s.status != "completed" {
					t.Fatal("review stuck running")
				}
			} else if s.status != "running" || s.turnID == "review" {
				t.Fatal("stale review crossed a turn boundary")
			}
		})
	}
}

func TestCodexComposerRefusesUnsafeTargets(t *testing.T) {
	for _, reason := range []string{"unsupported", "other-project", "unloaded", "read-only", "unknown", "busy", "queued", "pending", "stale", "conflicting-status"} {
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
				f.client.bind(f.project, tid).syncTurn(f.last)
				f.last.ID = "other"
			}
			q := session.CommandsRead{SessionID: prefix + tid, Project: f.project.ID}
			ch := composerRPC(func() (session.Commands, error) { return f.client.Commands(t.Context(), q) })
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
