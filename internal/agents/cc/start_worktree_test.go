//go:build darwin || linux

package cc

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"tapit/internal/agents"
	"tapit/protocol/session"
)

// Use the same Mod messages as the real start, against a private Git repo
// and a second checkout whose HEAD differs from the selected base.
func worktreeFixture(t *testing.T) (*bridge, event, session.Start, func(...string)) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git not installed")
	}
	_, b, base := discoveryRegistration(t, false, true)
	root := filepath.Join(base, "one/repo")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = root
		cmd.Env = []string{"HOME=" + base, "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_ALLOW_PROTOCOL=",
			"GIT_AUTHOR_NAME=fixture", "GIT_AUTHOR_EMAIL=test@example.invalid", "GIT_COMMITTER_NAME=fixture", "GIT_COMMITTER_EMAIL=test@example.invalid"}
		if msg, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("fixture git %s: %s", args[0], msg)
		}
	}
	git("init", "-q", "--initial-branch=main")
	git("commit", "-q", "--allow-empty", "-m", "base")
	git("branch", "release/base")
	git("commit", "-q", "--allow-empty", "-m", "main")
	src := discoveryEvent(root)
	src.DesktopRows = []desktopCatalogRow{{ID: src.ID, CWD: src.Path}}
	src.Project = catalogReport(t, b, src)[src.ID]
	src.Self = &session.Info{ID: src.ID, Project: src.Project, Title: "Parent"}
	src.Models = []session.Model{{ID: "claude-sonnet-4-6", Efforts: []string{"high"}}}
	src.StartModels = src.Models
	src.ModelState = &modelReport{Model: src.Models[0].ID, FirstGate: true, Worktree: true}
	src.CreateTargets = &[]string{src.Project}
	if b.dispatch("/poll", src) == nil {
		t.Fatal("could not bind source")
	}
	r, err := b.Workspace(t.Context(), session.WorkspaceRead{Agent: "cc", Project: src.Project})
	if err != nil || r.Current != "main" || len(r.Branches) != 2 || r.Branches[1].Name != "release/base" {
		t.Fatalf("workspace %+v: %v", r, err)
	}
	q := session.Start{Agent: "cc", Project: src.Project, Text: "only after verification", Model: src.Models[0].ID, Effort: "high",
		Worktree: &session.Worktree{Base: r.Branches[1].Name, Revision: r.Branches[1].Revision}}
	pickerForStart(t, b, q)
	return b, src, q, git
}

func TestWorktreeRequiresCurrentNativeOffer(t *testing.T) {
	b, src, q, git := worktreeFixture(t)
	for _, req := range []session.WorkspaceRead{{Agent: "codex", Project: src.Project}, {Agent: "cc", Project: "unknown"}, {Agent: "cc", Project: session.GeneralProject}} {
		if _, err := b.Workspace(t.Context(), req); err == nil {
			t.Fatal("unauthorized project advertised")
		}
	}
	src.ModelState.Worktree = false
	b.dispatch("/poll", src)
	if _, err := b.Workspace(t.Context(), session.WorkspaceRead{Agent: "cc", Project: src.Project}); err == nil {
		t.Fatal("legacy Mod advertised worktrees")
	}
	if _, err := b.Start(t.Context(), q); !errors.Is(err, agents.ErrStartNotDispatched) {
		t.Fatal("legacy fallback", err)
	}
	src.ModelState.Worktree = true
	b.dispatch("/poll", src)
	_, done := queueStart(t, b, q, src.ID)
	git("branch", "-f", "release/base", "main")
	if _, ok := b.dispatch("/poll", src).(command); ok {
		t.Fatal("stale reservation dispatched")
	}
	if err := <-done; !errors.Is(err, agents.ErrStartNotDispatched) {
		t.Fatal(err)
	}
	if _, err := b.Start(t.Context(), q); !errors.Is(err, agents.ErrStartNotDispatched) {
		t.Fatal("stale picker", err)
	}
}

func TestDesktopWorktreeFirstMessage(t *testing.T) {
	for _, scenario := range []string{"bound", "base-moved", "head-changed"} {
		t.Run(scenario, func(t *testing.T) {
			b, src, q, git := worktreeFixture(t)
			cancel, done := queueStart(t, b, q, src.ID)
			defer cancel()
			job, ok := b.dispatch("/poll", src).(command)
			if !ok || !job.FirstGate || job.Text != "" || job.FirstTitle != "" || job.Worktree == nil || *job.Worktree != *q.Worktree {
				t.Fatal("workspace dispatch was not gated")
			}
			path := filepath.Join(filepath.Dir(src.Path), "isolated")
			child := discoveryEvent(path)
			child.Project, child.Key = src.Project, job.Key
			row := desktopCatalogRow{ID: child.ID, CWD: path, WorktreePath: path, OriginCWD: src.Path}
			src.Key, src.CreatedCheckout, src.CheckoutSID = job.Key, &row, child.SID
			child.DesktopRows = []desktopCatalogRow{row}
			src.OK = true
			src.Created = &session.Info{ID: child.ID, Project: src.Project, Title: "Synthetic"}
			if b.dispatch("/ack", src) != nil {
				t.Fatal("ack without verification")
			}
			fake := row
			fake.WorktreePath, fake.CWD = src.Path, src.Path
			src.CreatedCheckout = &fake
			if b.dispatch("/first/worktree", src) != nil {
				t.Fatal("accepted fallback to parent directory")
			}
			src.CreatedCheckout = &row
			git("worktree", "add", "-q", "-b", "child", path, "main")
			if b.dispatch("/first/worktree", src) != nil {
				t.Fatal("accepted unrelated commit")
			}
			git("-C", path, "checkout", "-q", "-b", "selected", q.Worktree.Base)
			// Desktop must not repurpose a checkout already owned by a sibling.
			sibling := discoveryEvent(path)
			b.mu.Lock()
			b.discovered.checkouts[sibling.ID] = desktopCheckoutBinding{desktopLocation: desktopLocation{path: path}}
			b.mu.Unlock()
			if b.dispatch("/first/worktree", src) != nil {
				t.Fatal("accepted another session's checkout")
			}
			b.mu.Lock()
			delete(b.discovered.checkouts, sibling.ID)
			b.mu.Unlock()
			if b.dispatch("/first/worktree", src) == nil || b.dispatch("/ack", src) == nil {
				t.Fatal("verified checkout refused")
			}
			if b.dispatch("/first/claim", child) != nil {
				t.Fatal("parent row alone bound a child")
			}
			if catalogReport(t, b, child)[child.ID] != src.Project {
				t.Fatal("checkout escaped the project")
			}
			wrong := child
			wrong.Path = src.Path
			if b.dispatch("/first/claim", wrong) != nil {
				t.Fatal("wrong path took first turn")
			}
			pick, ok := b.dispatch("/first/claim", child).(map[string]string)
			if !ok || pick["worktree"] != "true" || pick["text"] != "" {
				t.Fatal("checkout claim missing or leaked text")
			}
			child.ModelState = &modelReport{Model: q.Model, Effort: q.Effort}
			if scenario == "base-moved" {
				git("branch", "-f", "release/base", "main")
				if b.dispatch("/first/release", child) != nil {
					t.Fatal("released stale base")
				}
				cancel()
				<-done
				return
			}
			released, ok := b.dispatch("/first/release", child).(map[string]string)
			if !ok || released["text"] != q.Text {
				t.Fatal("no prompt for verified checkout")
			}
			child.TID = "child-turn"
			child.Turn = &turn{State: "running", TID: child.TID}
			if b.dispatch("/turn", child) == nil {
				t.Fatal("child turn missing")
			}
			if scenario == "head-changed" {
				git("-C", path, "commit", "-q", "--allow-empty", "-m", "changed")
				if b.dispatch("/first/step", child) != nil {
					t.Fatal("stepped on changed checkout")
				}
				cancel()
				<-done
				return
			}
			if b.dispatch("/first/step", child) == nil {
				t.Fatal("step rejected")
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if catalogReport(t, b, child)[child.ID] != q.Project {
				t.Fatal("lost binding after creation")
			}
			if dir, ok := b.desktopRoot(child.ID, q.Project); !ok || dir != path {
				t.Fatal("child uses wrong root", dir)
			}
			b.mu.Lock()
			delete(b.engines, child.ID)
			b.replace([]session.Info{*src.Self})
			b.mu.Unlock()
			if !b.desktopCheckout(child.ID) || b.matchDesktopPoll(wrong) {
				t.Fatal("temporary sidebar omission allowed fallback to primary checkout")
			}
			if catalogReport(t, b, child)[child.ID] != q.Project {
				t.Fatal("lost binding after sidebar omission")
			}
		})
	}
}
