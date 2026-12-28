package codex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tapit/protocol/message"
	"tapit/protocol/session"
)

// Real local App Server with an empty, disposable Desktop profile and only
// the fixed loopback responder in newScopeLab. This never uses the user's
// Desktop process, account, projects, or history.
func TestIsolatedCodexDiscoverySessions(t *testing.T) {
	l := newScopeLabProfile(t, false, false, true)
	if l.c.serverHome != l.home {
		t.Fatal("expected disposable server home")
	}
	a := &Adapter{Home: t.TempDir(), Socket: l.c.cfg.Socket, DiscoverProjects: true, NativeCreate: true, Redact: true}
	if err := a.Install(l.ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Shutdown)
	rt, err := a.Open(l.ctx)
	if err != nil {
		t.Fatal(err)
	}
	c := rt.(*client)
	initial, err := c.List(l.ctx, session.List{Agent: "codex"})
	if err != nil || len(initial.Projects) != 2 || initial.Projects[0].ID != session.GeneralProject || !initial.Projects[0].CanCreate {
		t.Fatal("missing default projectless create action", err)
	}
	if _, err := os.Lstat(c.desktopChatRoot()); !os.IsNotExist(err) {
		t.Fatal("listing created a chat folder")
	}
	var empty struct{ Project nativeProject }
	if e := l.c.call(l.ctx, "project/create", object{"name": "No folder", "roots": []object{}, "idempotencyKey": "tapit-empty"}, &empty); e != nil || empty.Project.ID == "" {
		t.Fatal("rootless project", e)
	}
	canonical, _ := filepath.EvalSymlinks(t.TempDir())
	chat := filepath.Join(filepath.Dir(l.home), "Documents", "Codex", time.Now().Format(time.DateOnly), "sample-chat")
	if err := os.MkdirAll(chat, 0700); err != nil {
		t.Fatal(err)
	}
	create := func(dir, projectID string) string {
		t.Helper()
		params := object{"cwd": dir, "ephemeral": false, "historyMode": "paginated"}
		if projectID != "" {
			params["projectId"] = projectID
		}
		var r threadResult
		if e := l.c.call(l.ctx, "thread/start", params, &r); e != nil || r.Thread.ID == "" || r.Thread.Cwd != dir || r.Thread.ProjectID != projectID {
			t.Fatal("wrong synthetic thread", e)
		}
		if e := l.c.call(l.ctx, "turn/start", object{"threadId": r.Thread.ID, "input": []object{{"type": "text", "text": "fixture session", "text_elements": []any{}}}}, nil); e != nil {
			t.Fatal(e)
		}
		return prefix + r.Thread.ID
	}
	projectID := l.c.cfg.Projects[0].Native
	exact := create(l.dir, projectID)
	child := create(filepath.Join(l.dir, "sibling"), "")
	general := create(chat, "")
	noFolder := create(canonical, empty.Project.ID)
	unlisted := create(canonical, "")
	legacyDir := filepath.Join(filepath.Dir(l.home), "synthetic-projects", "older")
	if err := os.MkdirAll(legacyDir, 0700); err != nil {
		t.Fatal(err)
	}
	firstLegacy, secondLegacy := create(legacyDir, ""), create(legacyDir, "")
	secondChat := create(chat, "")
	waitList := func(count int) session.Snapshot {
		t.Helper()
		for until := time.Now().Add(8 * time.Second); ; time.Sleep(40 * time.Millisecond) {
			p, err := c.List(l.ctx, session.List{Agent: "codex", IncludeActivity: true})
			if err != nil || !p.Valid() {
				t.Fatal("listing", err)
			}
			settled := len(p.Sessions) == count
			for _, v := range p.Sessions {
				if v.ID == unlisted {
					t.Fatal("unassigned private working directory was shared")
				}
				settled = settled && v.Activity == session.Idle
			}
			if settled {
				return p
			}
			if time.Now().After(until) {
				t.Fatalf("got %d threads instead of %d settled", len(p.Sessions), count)
			}
		}
	}
	p := waitList(7)
	if len(p.Projects) != 4 {
		t.Fatalf("unexpected creation groups: %d", len(p.Projects))
	}
	var named, emptyID, legacyID string
	for _, v := range p.Projects {
		if v.ID == session.GeneralProject {
			continue
		}
		if v.Name == "older" && !v.CanCreate {
			legacyID = v.ID
			continue
		}
		if v.CanCreate {
			named = v.ID
		} else {
			emptyID = v.ID
		}
	}
	if named == "" || emptyID == "" || legacyID == "" {
		t.Fatal("project creation scope changed")
	}
	want := map[string]string{general: session.GeneralProject, secondChat: session.GeneralProject, noFolder: emptyID, child: named, exact: named, firstLegacy: legacyID, secondLegacy: legacyID}
	for _, v := range p.Sessions {
		if want[v.ID] != v.Project {
			t.Fatal("wrong project")
		}
		delete(want, v.ID)
	}
	raw, _ := json.Marshal(p)
	if len(want) != 0 || strings.Contains(string(raw), "/private/") || strings.Contains(string(raw), "fixture session") || strings.Contains(string(raw), "No folder") {
		t.Fatal("missing thread, path or title disclosure")
	}
	scoped, e := l.c.List(l.ctx, session.List{Agent: "codex"})
	if e != nil || len(scoped.Sessions) != 1 || scoped.Sessions[0].ID != exact {
		t.Fatal("explicit registration expanded", e)
	}
	for _, id := range []string{general, noFolder, child, firstLegacy, secondLegacy} {
		page, e := c.History(l.ctx, session.History{SessionID: id})
		if e != nil || len(page.Entries) != 2 || page.Entries[0].Text != "fixture session" || page.Entries[1].Text != "done" {
			t.Fatal("cannot read authorized thread", e)
		}
	}
	if _, e := c.History(l.ctx, session.History{SessionID: unlisted}); e == nil {
		t.Fatal("private thread became readable")
	}
	for _, id := range []string{emptyID, legacyID} {
		if _, e := c.Start(l.ctx, session.Start{Agent: "codex", Project: id, Text: "never send"}); e == nil {
			t.Fatal("created in a session-only group")
		}
	}
	filtered, e := c.List(l.ctx, session.List{Agent: "codex", Project: legacyID})
	if e != nil || len(filtered.Projects) != 1 || len(filtered.Sessions) != 2 || filtered.Sessions[0].Project != legacyID || filtered.Sessions[1].Project != legacyID {
		t.Fatal("unable to filter by an existing group", e)
	}
	for _, sessionID := range []string{general, firstLegacy} {
		if e := c.Send(l.ctx, message.Send{SessionID: sessionID, Text: "continue fixture"}); e != nil {
			t.Fatal(e)
		}
		for until := time.Now().Add(8 * time.Second); ; time.Sleep(40 * time.Millisecond) {
			page, e := c.History(l.ctx, session.History{SessionID: sessionID})
			if e != nil {
				t.Fatal(e)
			}
			if len(page.Entries) == 4 && page.Entries[2].Text == "continue fixture" && page.Entries[3].Text == "done" {
				break
			}
			if time.Now().After(until) {
				t.Fatal("follow-up did not reach same thread")
			}
		}
	}
	if e := l.c.call(l.ctx, "thread/archive", object{"threadId": nativeID(general)}, nil); e != nil {
		t.Fatal(e)
	}
	waitList(6)
	if _, e := c.History(l.ctx, session.History{SessionID: general}); e == nil {
		t.Fatal("archived history still shared")
	}
	// A new chat gets its own host-claimed directory, never the previous
	// chat's cwd or a native project assignment.
	dirs := map[string]bool{chat: true}
	for n := 0; n < 2; n++ {
		row, e := c.Start(l.ctx, session.Start{Agent: "codex", Project: session.GeneralProject, Text: "private first prompt"})
		if e != nil || !row.Created || row.Project != session.GeneralProject || strings.Contains(row.Title, "private") {
			t.Fatal("failed to start projectless thread", e)
		}
		list := waitList(7 + n)
		if len(list.Projects) != 4 {
			t.Fatal("starting a chat added a project")
		}
		project, e := c.validate(l.ctx, nativeID(row.ID))
		if e != nil || project.Native != "" || !project.general() || !project.detached || project.creatable() ||
			dirs[project.Dir] || !strings.HasPrefix(filepath.Base(project.Dir), "new-chat-") || strings.Contains(project.Dir, "private-first-prompt") {
			t.Fatal("new chat did not receive a fresh independent workspace", e)
		}
		dirs[project.Dir] = true
		for _, name := range []string{"work", "outputs"} {
			if st, e := os.Lstat(filepath.Join(project.Dir, name)); e != nil || !st.IsDir() {
				t.Fatal("missing host-created subdirectory")
			}
		}
		page, e := c.History(l.ctx, session.History{SessionID: row.ID})
		if e != nil || len(page.Entries) != 2 || page.Entries[0].Text != "private first prompt" || page.Entries[1].Text != "done" {
			t.Fatal("first send was lost or duplicated", e)
		}
	}
}
