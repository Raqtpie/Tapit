package codex

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"tapit/internal/agents"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

func checkoutGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("requires git")
	}
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid", "GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid"}
	raw, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("fixture git %s: %v %s", args[0], err, raw)
	}
	return strings.TrimSpace(string(raw))
}

func checkoutRepo(t *testing.T, dir string) session.Worktree {
	t.Helper()
	checkoutGit(t, dir, "init", "-q", "-b", "main")
	checkoutGit(t, dir, "commit", "-qm", "release", "--allow-empty")
	checkoutGit(t, dir, "branch", "release")
	revision := checkoutGit(t, dir, "rev-parse", "HEAD")
	checkoutGit(t, dir, "commit", "-qm", "later", "--allow-empty")
	if err := os.WriteFile(filepath.Join(dir, "unsaved"), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	return session.Worktree{Base: "release", Revision: revision}
}

func checkoutFixture(t *testing.T) (*sessionFixture, session.Start) {
	t.Helper()
	f := newSessionFixtureWithCatalog(t, true)
	// Keep the original and every checkout under this test's private root.
	f.project.Dir = filepath.Join(f.project.Dir, "fixture")
	if err := os.Mkdir(f.project.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	w := checkoutRepo(t, f.project.Dir)
	s := &f.client.cfg
	s.Create, s.PermissionSwitch, s.Generation = true, false, "test"
	s.worktreeDir = filepath.Join(t.TempDir(), "pins")
	s.Projects = []project{f.project}
	return f, session.Start{Agent: "codex", Project: f.project.ID, Worktree: &w, Text: "private text"}
}

func checkoutCatalog(f *sessionFixture) {
	f.t.Helper()
	f.next("project/list").reply(page[nativeProject]{Data: []nativeProject{discoveryRow(f.project.Native, f.project.Dir)}})
}

func TestCodexWorkspaceRequiresUniqueNativeProject(t *testing.T) {
	f, start := checkoutFixture(t)
	c := f.client
	q := session.WorkspaceRead{Agent: start.Agent, Project: start.Project}
	type result struct {
		ws  session.Workspace
		err error
	}
	request := func(rows ...nativeProject) result {
		t.Helper()
		ch := make(chan result, 1)
		go func() { ws, err := c.Workspace(t.Context(), q); ch <- result{ws, err} }()
		f.next("project/list").reply(page[nativeProject]{Data: rows})
		return <-ch
	}
	p := f.project
	owner := discoveryRow(p.Native, p.Dir)
	if _, err := c.Workspace(t.Context(), session.WorkspaceRead{Agent: "codex", Project: "unregistered"}); err == nil || len(f.calls) != 0 {
		t.Fatal("tried to look up an unauthorized directory")
	}
	for _, rows := range [][]nativeProject{
		nil, {discoveryRow("other", p.Dir)}, {discoveryRow(p.Native)}, {discoveryRow(p.Native, p.Dir, t.TempDir())},
		{owner, discoveryRow("other", p.Dir)}, {owner, discoveryRow(p.Native, t.TempDir())},
	} {
		if request(rows...).err == nil {
			t.Fatal("unverified native assignment")
		}
	}
	check := func() {
		t.Helper()
		got := request(owner)
		if got.err != nil || !got.ws.Valid() || got.ws.Project != q.Project || got.ws.Current != "main" ||
			!slices.Contains(got.ws.Branches, session.Branch{Name: start.Worktree.Base, Revision: start.Worktree.Revision}) {
			t.Fatal("missing selectable local branch", got.err)
		}
		if raw, _ := json.Marshal(got.ws); bytes.Contains(raw, []byte(p.Dir)) {
			t.Fatal("workspace exposed host directory")
		}
	}
	check()
	c.cfg.DiscoverProjects, c.cfg.Projects = true, nil
	q.Project = discoveredScope(c.cfg, []nativeProject{owner})[0].ID
	check()
	if request(discoveryRow(p.Native, p.Dir, t.TempDir())).err == nil {
		t.Fatal("project roots changed")
	}
	for _, invalid := range []session.WorkspaceRead{{Agent: "cc", Project: q.Project}, {Agent: "codex", Project: session.GeneralProject}} {
		if _, err := c.Workspace(t.Context(), invalid); err == nil {
			t.Fatal("unexpected project selection")
		}
	}
	c.cfg.Create = false
	if _, err := c.Workspace(t.Context(), q); err == nil {
		t.Fatal("disclosed branches without creation permission")
	}
	if _, err := os.Lstat(c.cfg.worktreeDir); !os.IsNotExist(err) || len(f.calls) != 0 ||
		strings.Count(checkoutGit(t, p.Dir, "worktree", "list", "--porcelain"), "worktree ") != 1 {
		t.Fatal("the picker created a checkout or touched the registry")
	}
}

func checkoutStart(f *sessionFixture, q session.Start) <-chan error {
	f.t.Helper()
	result := make(chan error, 1)
	go func() {
		info, err := f.client.Start(f.t.Context(), q)
		if err == nil && (info.ID != prefix+tid || !info.Created || info.Project != q.Project) {
			err = errors.New("new thread lost its parent's project ID")
		}
		result <- err
	}()
	checkoutCatalog(f)
	return result
}

func checkoutRPC(f *sessionFixture, method string) fixtureCall {
	f.t.Helper()
	// Creating the checkout may involve several Git subprocesses before
	// the first host RPC. Match Create's deadline on loaded CI machines.
	select {
	case call := <-f.calls:
		if call.Method != method {
			f.t.Fatal("unexpected host call", call.Method, "want", method)
		}
		return call
	case <-time.After(21 * time.Second):
		f.t.Fatal(method, "after checkout timed out")
		return fixtureCall{}
	}
}

func checkoutTarget(f *sessionFixture, q session.Start) (fixtureCall, thread) {
	f.t.Helper()
	call := checkoutRPC(f, "thread/start")
	var params struct {
		Cwd, ProjectID        string
		RuntimeWorkspaceRoots []string
		Environments          []threadEnvironment
	}
	if json.Unmarshal(call.Params, &params) != nil || params.Cwd == f.project.Dir || params.ProjectID != f.project.Native ||
		!slices.Equal(params.RuntimeWorkspaceRoots, []string{params.Cwd}) || bytes.Contains(call.Params, []byte(q.Text)) ||
		len(params.Environments) != 1 || params.Environments[0].EnvironmentID != "local" || params.Environments[0].Cwd != params.Cwd ||
		!slices.Equal(params.Environments[0].RuntimeWorkspaceRoots, params.RuntimeWorkspaceRoots) ||
		checkoutGit(f.t, params.Cwd, "rev-parse", "HEAD") != q.Worktree.Revision {
		f.t.Fatal("checkout not pinned or prompt disclosed before verification")
	}
	row := f.row(tid)
	row.Cwd = params.Cwd
	row.Environments = params.Environments
	return call, row
}

func checkoutReply(row thread) object {
	return object{"thread": row, "cwd": row.Cwd, "runtimeWorkspaceRoots": []string{row.Cwd}}
}

func TestCodexWorktreeNeverFallsBack(t *testing.T) {
	for _, reason := range []string{"stale", "host cwd", "primary", "remote", "environment", "roots", "reassigned", "base moved", "attached", "unlinked", "registry"} {
		t.Run(reason, func(t *testing.T) {
			f, q := checkoutFixture(t)
			if reason == "stale" {
				checkoutGit(t, f.project.Dir, "branch", "-f", q.Worktree.Base, "main")
			}
			done := checkoutStart(f, q)
			if reason != "stale" {
				call, row := checkoutTarget(f, q)
				response := checkoutReply(row)
				switch reason {
				case "host cwd":
					response["cwd"] = f.project.Dir
				case "primary":
					response["thread"] = f.row(tid)
				case "remote":
					row.Environments = []threadEnvironment{{EnvironmentID: "remote", Cwd: row.Cwd, RuntimeWorkspaceRoots: []string{row.Cwd}}}
					response["thread"] = row
				case "environment":
					row.Environments[0].RuntimeWorkspaceRoots = []string{f.project.Dir}
				case "roots":
					response["runtimeWorkspaceRoots"] = []string{row.Cwd, f.project.Dir}
				case "base moved":
					checkoutGit(t, f.project.Dir, "branch", "-f", q.Worktree.Base, "main")
				case "attached":
					checkoutGit(t, row.Cwd, "switch", q.Worktree.Base)
				case "unlinked":
					if err := os.Remove(filepath.Join(row.Cwd, ".git")); err != nil {
						t.Fatal(err)
					}
				case "registry":
					if err := os.Symlink(t.TempDir(), f.client.cfg.worktreeDir); err != nil {
						t.Fatal(err)
					}
				}
				call.reply(response)
				switch reason {
				case "reassigned":
					f.next("project/list").reply(page[nativeProject]{Data: []nativeProject{}})
				case "base moved", "attached", "unlinked", "registry":
					checkoutCatalog(f)
				}
			}
			select {
			case err := <-done:
				if !errors.Is(err, agents.ErrStartNotDispatched) {
					t.Fatal(err)
				}
			case extra := <-f.calls:
				t.Fatal("unexpected host call", extra.Method)
			case <-time.After(3 * time.Second):
				t.Fatal("no result")
			}
			if len(f.client.worktrees) != 0 || len(f.calls) != 0 || checkoutGit(t, f.project.Dir, "branch", "--show-current") != "main" {
				t.Fatal("failure granted access or changed original branch")
			}
		})
	}
}

func TestCodexWorktreePinnedThroughReconnect(t *testing.T) {
	f, q := checkoutFixture(t)
	done := checkoutStart(f, q)
	call, row := checkoutTarget(f, q)
	call.reply(checkoutReply(row))
	checkoutCatalog(f)
	turnCall := func(text string) {
		t.Helper()
		req := checkoutRPC(f, "turn/start")
		var params struct {
			ThreadID, Cwd         string
			Input                 []struct{ Text string }
			RuntimeWorkspaceRoots []string
		}
		if json.Unmarshal(req.Params, &params) != nil || params.ThreadID != tid || params.Cwd != row.Cwd ||
			!slices.Equal(params.RuntimeWorkspaceRoots, []string{row.Cwd}) || len(params.Input) != 1 || params.Input[0].Text != text {
			t.Fatal("turn not dispatched to the verified checkout")
		}
		req.reply(object{"turn": turn{ID: "synthetic", Status: "completed"}})
	}
	turnCall(q.Text)
	checkoutCatalog(f)
	f.next("thread/list").reply(page[thread]{Data: []thread{row}})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if checkoutGit(t, row.Cwd, "branch", "--show-current") != "" || checkoutGit(t, f.project.Dir, "branch", "--show-current") != "main" {
		t.Fatal("worktree did not start detached")
	}
	if data, err := os.ReadFile(filepath.Join(f.project.Dir, "unsaved")); err != nil || string(data) != "original" {
		t.Fatal("touched original working files")
	}
	if _, err := os.Stat(filepath.Join(row.Cwd, "unsaved")); !os.IsNotExist(err) {
		t.Fatal("copied untracked file into new checkout")
	}
	// Commits and branch changes after the first turn must not invalidate
	// the binding. Replacing the registered checkout or thread must.
	checkoutGit(t, row.Cwd, "commit", "-qm", "actual work", "--allow-empty")
	f.client.shutdown()
	c, err := dial(t.Context(), f.client.cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.shutdown)
	if len(c.worktrees) != 1 {
		t.Fatal("private binding was not persisted")
	}
	other := row
	other.ID = foreign
	list := make(chan error, 1)
	go func() {
		snapshot, err := c.List(t.Context(), session.List{Agent: "codex"})
		if err == nil && (len(snapshot.Projects) != 1 || len(snapshot.Sessions) != 1 || snapshot.Sessions[0].ID != prefix+tid ||
			snapshot.Sessions[0].Project != q.Project) {
			err = errors.New("worktree granted access to a sibling or became a separate project")
		}
		list <- err
	}()
	f.next("model/list").reply(object{"data": []object{}})
	checkoutCatalog(f)
	req := f.next("thread/list")
	var params struct{ Cwd []string }
	if json.Unmarshal(req.Params, &params) != nil || !slices.Equal(params.Cwd, []string{f.project.Dir, row.Cwd}) {
		t.Fatal("native cwd filter was broadened or excluded the pinned thread")
	}
	req.reply(page[thread]{Data: []thread{row, other}})
	if err := <-list; err != nil {
		t.Fatal(err)
	}
	go func() { list <- c.Send(t.Context(), message.Send{SessionID: prefix + tid, Text: "follow up"}) }()
	checkoutCatalog(f)
	f.next("thread/list").reply(page[thread]{Data: []thread{row}})
	f.next("thread/resume").reply(threadResult{Thread: row})
	f.next("thread/turns/list").reply(page[turn]{Data: []turn{{ID: "first", Status: "completed"}}})
	turnCall("follow up")
	if err := <-list; err != nil {
		t.Fatal(err)
	}
	p := c.states[tid].project
	if p.creatable() || !p.detached || p.worktreeRoot != f.project.Dir || !p.requireID || p.Dir != row.Cwd {
		t.Fatal("checkout inherited registered project grants")
	}
	command := notification{ThreadID: tid, TurnID: "active", ItemID: "cmd", Cwd: row.Cwd, Command: "pwd"}
	if c.approval(p, item{}, packet{Method: "item/commandExecution/requestApproval"}, command) != nil {
		t.Fatal("checkout inherited command approval")
	}
	for _, change := range []string{"primary", "unassigned", "other project", "source removed", "unlinked during lookup"} {
		bad := row
		bad.Environments = nil // Unloaded rows still require the exact pinned project and cwd.
		switch change {
		case "primary":
			bad.Cwd = f.project.Dir
		case "unassigned":
			bad.ProjectID = ""
		case "other project":
			bad.ProjectID = "another"
		}
		go func() { list <- c.Send(t.Context(), message.Send{SessionID: prefix + tid, Text: "never send"}) }()
		if change == "source removed" {
			f.next("project/list").reply(page[nativeProject]{Data: []nativeProject{}})
		} else {
			checkoutCatalog(f)
		}
		query := f.next("thread/list")
		if change == "unlinked during lookup" {
			if err := os.Remove(filepath.Join(row.Cwd, ".git")); err != nil {
				t.Fatal(err)
			}
		}
		query.reply(page[thread]{Data: []thread{bad}})
		select {
		case err := <-list:
			if err == nil {
				t.Fatal("changed checkout accepted", change)
			}
		case extra := <-f.calls:
			t.Fatal("stale target was used", change, extra.Method)
		}
	}
}
