//go:build darwin || linux

package cc

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"tapit/protocol"
	"tapit/protocol/session"
)

// Two files with the same relative name deliberately differ. A sidebar
// association is insufficient, and a linked checkout must use its own Git
// index and working files for both the turn filter and the full branch.
func TestCCLinkedCheckoutChanges(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	_, b, root := discoveryFixture(t, false)
	main := filepath.Join(root, "one/repo")
	checkout := filepath.Join(root, "linked")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = main
		cmd.Env = []string{"HOME=" + root, "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
			"GIT_ALLOW_PROTOCOL=", "GIT_AUTHOR_NAME=fixture", "GIT_AUTHOR_EMAIL=test@example.invalid",
			"GIT_COMMITTER_NAME=fixture", "GIT_COMMITTER_EMAIL=test@example.invalid"}
		if msg, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("fixture git %s: %s", args[0], msg)
		}
	}
	put := func(dir, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "sample.txt"), []byte(text+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q", "--initial-branch=main")
	put(main, "base")
	git("add", "sample.txt")
	git("commit", "-q", "-m", "base")
	git("worktree", "add", "-q", "-b", "feature", checkout)
	put(main, "parent-only")
	put(checkout, "child-only")

	active := discoveryEvent(checkout)
	active.DesktopRows = []desktopCatalogRow{{ID: active.ID, CWD: checkout, WorktreePath: checkout, OriginCWD: main}}
	active.Project = catalogReport(t, b, active)[active.ID]
	active.Self = &session.Info{ID: active.ID, Project: active.Project, Title: "Synthetic"}
	active.Turn = &turn{TID: "t", State: "running"}
	active.Timeline = &timelineReport{
		Steps: []toolObservation{{Seq: 1, Tool: "edit", Status: "completed", Target: "sample.txt"}},
		Files: []string{"sample.txt"},
	}
	if b.dispatch("/poll", active) == nil {
		t.Fatal("fixture failed to bind")
	}
	for _, q := range []protocol.ChangesRead{
		{SessionID: active.ID, Scope: "turn", TurnID: "t"},
		{SessionID: active.ID, Scope: "branch"},
	} {
		page, err := b.Changes(t.Context(), q)
		if err != nil || !q.Matches(page) || page.Scope != q.Scope || page.Branch != "feature" ||
			len(page.Files) != 1 || page.Files[0].Diff == nil ||
			!strings.Contains(*page.Files[0].Diff, "+child-only") || strings.Contains(*page.Files[0].Diff, "parent-only") {
			t.Fatal("wrong branch or workspace", err, page)
		}
	}
	if err := os.Rename(checkout, checkout+".old"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Changes(t.Context(), protocol.ChangesRead{SessionID: active.ID, Scope: "workspace"}); err == nil {
		t.Fatal("checkout removal exposed the parent")
	}
}
