package codex

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"tapit/protocol/message"
	"tapit/protocol/session"
)

// Disposable App Server, empty HOME/CODEX_HOME and loopback model only.
// Both --project and live Desktop discovery must preserve the project ID
// when a freshly created checkout is outside the original directory.
func TestIsolatedCodexWorktree(t *testing.T) {
	l := newScopeLabProfile(t, false, false, true)
	base := checkoutRepo(t, l.dir)
	for _, discover := range []bool{false, true} {
		a := l.a
		if discover {
			a = &Adapter{Home: t.TempDir(), Socket: l.c.cfg.Socket, DiscoverProjects: true, NativeCreate: true}
			if err := a.Install(l.ctx); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(a.Shutdown)
		}
		connect := func() *client {
			a.Shutdown()
			rt, err := a.Open(l.ctx)
			if err != nil {
				t.Fatal(err)
			}
			return rt.(*client)
		}
		c := connect()
		scope, err := c.projectScope(l.ctx)
		if err != nil || len(scope) != 1 {
			t.Fatal("temporary project", err)
		}
		project := scope[0].ID
		picker, err := c.Workspace(l.ctx, session.WorkspaceRead{Agent: "codex", Project: project})
		if err != nil || picker.Current != "main" || len(picker.Branches) != 2 {
			t.Fatal("branch picker", err)
		}
		row, err := c.Start(l.ctx, session.Start{Agent: "codex", Project: project, Worktree: &base, Text: "initial worktree message"})
		if err != nil || row.Project != project || !row.Created {
			t.Fatal("worktree thread/start", err)
		}
		p, err := c.validate(l.ctx, nativeID(row.ID))
		if err != nil || !p.detached || p.worktreeRoot != l.dir || p.Dir == l.dir || p.ID != project ||
			checkoutGit(t, p.Dir, "rev-parse", "HEAD") != base.Revision || checkoutGit(t, p.Dir, "branch", "--show-current") != "" {
			t.Fatal("worktree index", err)
		}
		if _, err := os.Stat(filepath.Join(p.Dir, "unsaved")); !os.IsNotExist(err) {
			t.Fatal("shared working files")
		}
		wait := func(turns int) {
			t.Helper()
			for until := time.Now().Add(8 * time.Second); ; time.Sleep(40 * time.Millisecond) {
				result, err := c.History(l.ctx, session.History{SessionID: row.ID})
				if err != nil {
					t.Fatal("worktree history", err)
				}
				if len(result.Entries) == turns*2 && result.Entries[0].Text == "initial worktree message" && result.Entries[len(result.Entries)-1].Text == "done" {
					return
				}
				if time.Now().After(until) {
					t.Fatal("invalid worktree turns", len(result.Entries))
				}
			}
		}
		wait(1)
		c = connect()
		wait(1)
		if err := c.Send(l.ctx, message.Send{SessionID: row.ID, Text: "worktree follow up"}); err != nil {
			t.Fatal("worktree follow up", err)
		}
		wait(2)
		var read threadResult
		if err := c.call(l.ctx, "thread/read", object{"threadId": nativeID(row.ID), "includeTurns": false}, &read); err != nil ||
			!p.matches(read.Thread) || checkoutGit(t, l.dir, "branch", "--show-current") != "main" {
			t.Fatal("worktree changed after reconnect", err)
		}
	}
}
