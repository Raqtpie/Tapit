package workdiff

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"

	"tapit/protocol"
)

type fixture struct {
	*testing.T
	root string
}

func projectFixture(t *testing.T) fixture {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git CLI not installed")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := fixture{t, root}
	f.git("init", "-q", "--initial-branch=main")
	return f
}

func (f fixture) git(args ...string) string {
	f.Helper()
	cmd := exec.CommandContext(f.Context(), "git", args...)
	cmd.Dir = f.root
	cmd.Env = []string{"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_ATTR_NOSYSTEM=1", "GIT_ALLOW_PROTOCOL=",
		"GIT_AUTHOR_NAME=fixture", "GIT_AUTHOR_EMAIL=test@example.invalid", "GIT_COMMITTER_NAME=fixture", "GIT_COMMITTER_EMAIL=test@example.invalid"}
	buf, err := cmd.CombinedOutput()
	if err != nil {
		f.Fatalf("fixture %q: %v: %s", args, err, buf)
	}
	return strings.TrimSpace(string(buf))
}

func (f fixture) put(name, text string) string {
	f.Helper()
	path := filepath.Join(f.root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		f.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		f.Fatal(err)
	}
	return path
}

func (f fixture) commit() {
	f.Helper()
	f.git("add", "--all")
	f.git("commit", "-q", "-m", "fixture")
}

func (f fixture) read(q protocol.ChangesRead, paths ...string) protocol.SessionChanges {
	f.Helper()
	result, err := Read(f.Context(), f.root, q, paths)
	if err != nil || !result.Valid() || !q.Matches(result) {
		f.Fatal(err, result)
	}
	if _, err := (protocol.Frame{ID: "reply", Body: result}).Encode(); err != nil {
		f.Fatal(err)
	}
	return result
}

func paths(result protocol.SessionChanges) string {
	var names []string
	for _, f := range result.Files {
		names = append(names, f.Path)
	}
	return strings.Join(names, ",")
}

func checkPatch(t *testing.T, file protocol.ChangedFile, kind string, add, del int, contains string) {
	t.Helper()
	if file.Kind != kind || file.Add == nil || *file.Add != add || file.Del == nil || *file.Del != del ||
		file.Diff == nil || !strings.Contains(*file.Diff, contains) {
		b, _ := json.Marshal(file)
		t.Fatalf("invalid patch: %.300s", b)
	}
}

func TestChanges(t *testing.T) {
	f := projectFixture(t)
	f.put("common.go", "unchanged\n")
	f.put("remove.md", "old\n")
	changed := f.put("src/你好 demo.ts", "hello\nsecond\n")
	f.commit()
	q := protocol.ChangesRead{SessionID: "session", Scope: "branch"}
	if got := f.read(q); got.Scope != "workspace" || got.Branch != "main" || len(got.Files) != 0 {
		t.Fatal(got)
	}
	f.git("switch", "-q", "-c", "feature/test")
	f.put("committed.md", "first\n")
	f.commit()
	f.put("src/你好 demo.ts", "staged\nsecond\n")
	f.git("add", "src/你好 demo.ts")
	f.put("src/你好 demo.ts", "after\nsecond\n")
	f.put("new.md", "新行\nlast")
	f.git("rm", "-q", "remove.md")
	got := f.read(q)
	if paths(got) != "committed.md,new.md,remove.md,src/你好 demo.ts" || got.Scope != "branch" || got.Branch != "feature/test" {
		t.Fatal(got)
	}
	checkPatch(t, got.Files[0], "add", 1, 0, "+first")
	checkPatch(t, got.Files[1], "add", 2, 0, "+last\n\\ No newline")
	checkPatch(t, got.Files[2], "delete", 0, 1, "-old")
	checkPatch(t, got.Files[3], "update", 1, 1, "-hello\n+after")
	q.Scope = ""
	if got := f.read(q); got.Scope != "workspace" || paths(got) != "new.md,remove.md,src/你好 demo.ts" {
		t.Fatal(got)
	}
	q.Scope, q.TurnID = "turn", "turn"
	if _, err := Read(t.Context(), f.root, q, nil); err == nil {
		t.Fatal("invented turn")
	}
	if got := f.read(q, []string{}...); len(got.Files) != 0 {
		t.Fatal(got)
	}
	got = f.read(q, changed, "remove.md", "common.go", "committed.md", "../new.md", "src/../new.md", "/new.md")
	if got.Scope != "turn" || got.TurnID != "turn" || paths(got) != "remove.md,src/你好 demo.ts" {
		t.Fatal(got)
	}
}

func TestUnbornDetachedAndScopedRoot(t *testing.T) {
	f := projectFixture(t)
	f.put("outside.txt", "outside\n")
	f.put("sub/example.txt", "first\n")
	f.git("add", "sub/example.txt")
	q := protocol.ChangesRead{SessionID: "s", Scope: "branch"}
	got := f.read(q)
	if got.Scope != "workspace" || paths(got) != "outside.txt,sub/example.txt" {
		t.Fatal(got)
	}
	f.commit()
	f.git("switch", "--detach", "-q")
	f.put("outside.txt", "changed\n")
	f.put("sub/example.txt", "second\n")
	f.put("sub/--name", "flag\n")
	f.root = filepath.Join(f.root, "sub")
	got = f.read(q)
	if got.Branch != "" || got.Scope != "workspace" || paths(got) != "--name,example.txt" {
		t.Fatal(got)
	}
	checkPatch(t, got.Files[1], "update", 1, 1, "+second")
}

func TestNoExternalGitPrograms(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell fixture")
	}
	f := projectFixture(t)
	f.put("src/example.txt", "before\n")
	f.put(".gitattributes", "*.txt diff=fixture filter=fixture\n")
	f.put(".gitignore", "ignored\n")
	f.commit()
	f.put("src/example.txt", "after\n")
	f.put("ignored", "ignored")
	f.put(".git/info/exclude", "locally-ignored\n")
	f.put("locally-ignored", "ignored")
	for _, key := range []string{"core.fsmonitor", "diff.external", "diff.fixture.textconv", "diff.fixture.command", "filter.fixture.clean", "filter.fixture.process"} {
		f.git("config", key, "touch external-program-was-run")
	}
	t.Setenv("GIT_DIR", "/invalid")
	t.Setenv("GIT_WORK_TREE", "/invalid")
	t.Setenv("GIT_EXTERNAL_DIFF", "touch external-program-was-run")
	index := filepath.Join(f.root, ".git", "index")
	before, err := os.Stat(index)
	if err != nil {
		t.Fatal(err)
	}
	got := f.read(protocol.ChangesRead{SessionID: "s"})
	if paths(got) != "src/example.txt" {
		t.Fatal(got)
	}
	checkPatch(t, got.Files[0], "update", 1, 1, "+after")
	if _, err := os.Lstat(filepath.Join(f.root, "external-program-was-run")); !os.IsNotExist(err) {
		t.Fatal("external program executed")
	}
	after, err := os.Stat(index)
	if err != nil || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("index changed")
	}
}

func TestPage(t *testing.T) {
	f := projectFixture(t)
	q := protocol.ChangesRead{SessionID: "s", Scope: "workspace"}
	for i := 0; i < maxFiles+3; i++ {
		f.put(fmt.Sprintf("file-%02d.txt", i), "x")
	}
	first := f.read(q)
	if len(first.Files) != maxFiles || first.Next == "" || f.read(q).Next != first.Next {
		t.Fatal(first)
	}
	q.Cursor = first.Next
	next := f.read(q)
	if paths(next) != "file-24.txt,file-25.txt,file-26.txt" || next.Next != "" {
		t.Fatal(next)
	}
	q.Cursor = strings.TrimSuffix(first.Next, ".24") + ".25"
	if _, err := Read(t.Context(), f.root, q, nil); err == nil {
		t.Fatal("altered offset")
	}
	q.Cursor = first.Next
	q.SessionID = "other"
	if _, err := Read(t.Context(), f.root, q, nil); err == nil {
		t.Fatal("cursor crossed sessions")
	}
	q.SessionID = "s"
	f.put("file-24.txt", "updated")
	if _, err := Read(t.Context(), f.root, q, nil); err == nil {
		t.Fatal("stale cursor")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Read(ctx, f.root, q, nil); err == nil {
		t.Fatal("cancelled context")
	}
}

func TestTruncationAndEscapedPage(t *testing.T) {
	f := projectFixture(t)
	q := protocol.ChangesRead{SessionID: "s", Scope: "workspace"}
	for i := 0; i < 4; i++ {
		f.put(fmt.Sprintf("big%d.txt", i), strings.Repeat("<", maxDiff*2))
	}
	f.put("unicode.txt", strings.Repeat("测", maxDiff))
	total := 0
	for {
		got := f.read(q)
		total += len(got.Files)
		if len(got.Files) == 0 || len(got.Files) > 2 {
			t.Fatal("page budget")
		}
		for _, file := range got.Files {
			if !file.Truncated || file.Diff == nil || len(*file.Diff) > maxDiff || !utf8.ValidString(*file.Diff) || file.Add == nil || *file.Add != 1 {
				t.Fatal(file)
			}
		}
		if got.Next == "" {
			break
		}
		q.Cursor = got.Next
	}
	if total != 5 {
		t.Fatal(total)
	}
}

func TestRecreatedPathsAndUnchangedWrites(t *testing.T) {
	f := projectFixture(t)
	f.put("same.md", "same\n")
	f.put("recreated.md", "identical\n")
	f.put("changed.md", "first\n")
	f.commit()
	f.git("rm", "--cached", "-q", "recreated.md", "changed.md")
	f.put("same.md", "same\n")
	f.put("changed.md", "second\n")
	q := protocol.ChangesRead{Scope: "turn", SessionID: "s", TurnID: "t"}
	got := f.read(q, "same.md", "recreated.md", "changed.md")
	if paths(got) != "changed.md" || got.Files[0].Kind != "update" {
		t.Fatal(got)
	}
}

func TestLocalForkPoint(t *testing.T) {
	f := projectFixture(t)
	f.put("base.md", "baseline\n")
	f.commit()
	f.git("branch", "-m", "trunk")
	f.git("switch", "-q", "-c", "topic")
	f.put("in-topic.md", "topic\n")
	f.commit()
	f.put("local.md", "worktree\n")
	q := protocol.ChangesRead{Scope: "branch", SessionID: "s"}
	if got := f.read(q); got.Scope != "workspace" || paths(got) != "local.md" {
		t.Fatal(got)
	}
	f.git("switch", "-q", "trunk")
	f.put("in-trunk.md", "trunk\n")
	f.git("add", "in-trunk.md")
	f.git("commit", "-q", "-m", "diverging default branch")
	f.git("update-ref", "refs/remotes/origin/trunk", "HEAD")
	f.git("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/trunk")
	f.git("switch", "-q", "topic")
	got := f.read(q)
	if got.Scope != "branch" || got.Branch != "topic" || paths(got) != "in-topic.md,local.md" {
		t.Fatal(got)
	}
}
