package worktree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"tapit/protocol/session"
)

func fixture(t *testing.T) (string, func(string, ...string) string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	base := t.TempDir()
	root := filepath.Join(base, "local project")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	run := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Env = []string{"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.invalid", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.invalid"}
		cmd.Dir = dir
		data, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %s", args[0], data)
		}
		return strings.TrimSpace(string(data))
	}
	run(root, "init", "-q", "--initial-branch=trunk")
	if err := os.WriteFile(filepath.Join(root, "file"), []byte("initial"), 0600); err != nil {
		t.Fatal(err)
	}
	run(root, "add", "file")
	run(root, "commit", "-qm", "init")
	run(root, "branch", "feature/一")
	return root, run
}

func TestPinnedCheckout(t *testing.T) {
	ctx := t.Context()
	root, run := fixture(t)
	rev := run(root, "rev-parse", "HEAD")
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("file", "second")
	write(".gitattributes", "file filter=test\n")
	run(root, "add", ".")
	run(root, "commit", "-qm", "second")
	chosen := run(root, "rev-parse", "HEAD")
	// Editing the active directory must not affect a parallel task.
	write("file", "dirty")
	flag := filepath.Join(filepath.Dir(root), "executed")
	write(".git/hooks/post-checkout", "#!/bin/sh\ntouch '"+flag+"'\n")
	run(root, "config", "filter.test.smudge", "touch '"+flag+"'; cat")
	t.Setenv("GIT_DIR", filepath.Join(root, "nonexistent"))
	current, branches, err := Inspect(ctx, root)
	if err != nil || current != "trunk" || len(branches) != 2 || branches[0].Name != current || branches[0].Revision != chosen {
		t.Fatal(current, branches, err)
	}
	spec := session.Worktree{Base: "trunk", Revision: chosen}
	child, err := Create(ctx, root, spec)
	if err != nil {
		t.Fatal(err)
	}
	if err = VerifyDetached(ctx, root, child, spec); err != nil {
		t.Fatal(err)
	}
	if _, e := os.Stat(flag); !os.IsNotExist(e) {
		t.Fatal("hook or external smudge filter ran")
	}
	for path, expect := range map[string]string{root: "dirty", child: "second"} {
		data, e := os.ReadFile(filepath.Join(path, "file"))
		if e != nil || string(data) != expect {
			t.Fatal(path, e)
		}
	}
	if Linked(ctx, child, root) == nil || Linked(ctx, root, root) == nil || Verify(ctx, root, root, spec) == nil {
		t.Fatal("self or reversed checkout accepted")
	}
	run(root, "branch", "same", chosen)
	run(child, "-c", "core.hooksPath="+os.DevNull, "switch", "-q", "same")
	if Verify(ctx, root, child, spec) != nil || VerifyDetached(ctx, root, child, spec) == nil {
		t.Fatal("detached and named branch confused")
	}
	stale := session.Worktree{Base: "feature/一", Revision: rev}
	if Check(ctx, root, stale) != nil {
		t.Fatal("unicode ref refused")
	}
	run(root, "branch", "-f", "feature/一", chosen)
	if _, err = Create(ctx, root, stale); err == nil {
		t.Fatal("moved branch accepted")
	}
	if Verify(ctx, root, child, stale) == nil {
		t.Fatal("wrong branch revision")
	}
	if _, _, err = Inspect(ctx, child); err == nil {
		t.Fatal("nested worktree offered as a project root")
	}
	if run(root, "branch", "--show-current") != "trunk" {
		t.Fatal("original checkout changed")
	}
}

func TestRejectBadRegistration(t *testing.T) {
	root, run := fixture(t)
	ctx := t.Context()
	child := filepath.Join(filepath.Dir(root), "other")
	run(root, "worktree", "add", "--quiet", "--detach", child)
	if err := Linked(ctx, root, child); err != nil {
		t.Fatal(err)
	}
	admin := run(child, "rev-parse", "--absolute-git-dir")
	if err := os.WriteFile(filepath.Join(admin, "gitdir"), []byte(filepath.Join(root, ".git")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if Linked(ctx, root, child) == nil {
		t.Fatal("missing reciprocal link")
	}
	if err := os.Symlink(root, child+"-link"); err == nil {
		if _, _, err = Inspect(ctx, child+"-link"); err == nil {
			t.Fatal("symlink root accepted")
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := Inspect(cancelled, root); err == nil {
		t.Fatal("cancelled read returned a branch")
	}
}
