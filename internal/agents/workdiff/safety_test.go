package workdiff

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"tapit/internal/display"
	"tapit/protocol"
)

func TestDisplaySafety(t *testing.T) {
	for _, s := range []string{"", "/private/data", "../outside", "a/../../b", "a//b", "dir/./x", "C:/file.txt", `dir\file.txt`,
		"conf/.env.production", "secrets.json", ".ssh/id_ed25519", "pem/domain.pem", "A.PFX", "auth/token.json", ".git/config",
		"dir/credentials.toml", "access-key.txt", "export.db", ".codex/config.toml", ".aws/config", ".docker/config.json", "用户\u202e.go", "control\nfile"} {
		if SafePath(s) {
			t.Errorf("unsafe filename %q", s)
		}
	}
	for _, s := range []string{"README.md", "internal/agents/codex/git.go", "src/项目 文件.ts", "test/a*[2].txt", "docs/---foo", "lib/tokenizer.c"} {
		if !SafePath(s) {
			t.Errorf("rejected path %q", s)
		}
	}
	for _, s := range []string{"token = 'fixture'", "const apiKey='example'", "authorization: Bearer synthetic", "user:password@example.com\npassword=fixture",
		"-----BEGIN OPENSSH PRIVATE KEY-----", "https://fake:example@example.invalid", "ghp_EXAMPLEonly12345",
		"file:///root/name", `\\nas\folder\doc.txt`, "name /root/absolute.txt", "\n/Users/test/foo", "x\x00y", "a\u2066b", "x\x80"} {
		if display.SafeText(s) {
			t.Errorf("unsafe content %q", s)
		}
	}
	for _, s := range []string{"https://example.invalid/docs", `C:\test\example`, "// comment", "读取 2 个文件", "a\r\nb\n", "text\tmarkdown"} {
		if !display.SafeText(s) {
			t.Errorf("rejected public content %q", s)
		}
	}
}

func TestSensitiveContentAndLinks(t *testing.T) {
	f := projectFixture(t)
	f.put("before.txt", "password=fixture-one\n")
	f.put("binary.dat", "hi\x00bye")
	f.put(".env", "hidden=example")
	f.commit()
	f.put("before.txt", "safe now\n")
	f.put("binary.dat", "different\x00binary")
	f.put("after.txt", "const apiKey='fixture-two'\n")
	f.put(".env", "hidden=example2")
	f.put("sample.key", "hidden")
	f.put("large.txt", strings.Repeat("z", maxInput+1))
	f.put("unsafe.txt", "\u202e")
	f.put("home.txt", filepath.Join(f.root, "sample.md"))
	if runtime.GOOS != "windows" {
		d := t.TempDir()
		outside := filepath.Join(d, "outside.txt")
		if err := os.WriteFile(outside, []byte("external"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(f.root, "symlink.txt")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(d, filepath.Join(f.root, "external-dir")); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(outside, filepath.Join(f.root, "link.txt")); err != nil {
			t.Fatal(err)
		}
	}
	got := f.read(protocol.ChangesRead{SessionID: "s"})
	if paths(got) != "after.txt,before.txt,binary.dat,home.txt,large.txt,unsafe.txt" {
		t.Fatal(got)
	}
	for _, file := range got.Files {
		if file.Path == "before.txt" {
			checkPatch(t, file, "update", 1, 1, "-[redacted]\n+safe now\n")
			continue
		}
		if file.Diff != nil || file.Truncated {
			t.Fatal(file)
		}
	}
	if got.Files[2].Add != nil || got.Files[2].Del != nil {
		t.Fatal("invented binary counts")
	}
}

func TestNative(t *testing.T) {
	root := t.TempDir()
	q := protocol.ChangesRead{Scope: "turn", SessionID: "s", TurnID: "t"}
	if _, err := Native(t.Context(), root, q, nil); err == nil {
		t.Fatal("unobserved")
	}
	if page, err := Native(t.Context(), root, q, []protocol.ChangedFile{}); err != nil || page.Files == nil || len(page.Files) != 0 {
		t.Fatal(page, err)
	}
	diff := "--- " + filepath.Join(root, "old.txt") + "\n+++ " + filepath.Join(root, "src/a.txt") + "\n@@ -1 +1 @@\n---a\n+++a\n@@ -5,0 +6,2 @@\n+line\n+last\n"
	unsafe := "@@ -0,0 +1 @@\n+secret = 'fixture'\n"
	partial := "@@ -1,2 +1,2 @@\n-old\n+new\n"
	files := []protocol.ChangedFile{
		{Path: filepath.Join(root, "src", "a.txt"), Kind: "update", Diff: &diff},
		{Path: "redacted.md", Kind: "add", Diff: &unsafe},
		{Path: "truncated.txt", Kind: "update", Diff: &partial, Truncated: true},
		{Path: "metadata.txt", Kind: "delete"},
		{Path: "../../outside.txt", Kind: "update", Diff: &diff},
		{Path: filepath.Join(root+"-different", "foo"), Kind: "update", Diff: &diff},
		{Path: ".env", Kind: "delete", Diff: &diff},
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(t.TempDir(), filepath.Join(root, "link")); err != nil {
			t.Fatal(err)
		}
		files = append(files, protocol.ChangedFile{Path: "link/file.txt", Kind: "update", Diff: &diff})
	}
	got, err := Native(t.Context(), root, q, files)
	if err != nil || paths(got) != "metadata.txt,redacted.md,src/a.txt,truncated.txt" {
		t.Fatal(got, err)
	}
	if got.Files[0].Diff != nil || got.Files[1].Diff != nil || got.Files[3].Add != nil || !got.Files[3].Truncated {
		t.Fatal(got)
	}
	checkPatch(t, got.Files[2], "update", 3, 1, "+++a")
	data, _ := json.Marshal(got)
	if strings.Contains(string(data), "fixture") || strings.Contains(string(data), root) {
		t.Fatal("unsafe output")
	}
	if _, err := Native(t.Context(), root, q, append(files, files[0])); err == nil {
		t.Fatal("duplicate path")
	}
	q.Scope = "branch"
	if _, err := Native(t.Context(), root, q, files); err == nil {
		t.Fatal("turn treated as branch")
	}
}

func TestBindingAndLinkedWorktree(t *testing.T) {
	parent := projectFixture(t)
	parent.put("example.txt", "baseline\n")
	parent.commit()
	linked := fixture{t, filepath.Join(t.TempDir(), "linked")}
	parent.git("worktree", "add", "--quiet", "-b", "feature", linked.root)
	linked.put("example.txt", "linked\n")
	got := linked.read(protocol.ChangesRead{SessionID: "s", Scope: "branch"})
	if got.Branch != "feature" || got.Scope != "branch" || paths(got) != "example.txt" {
		t.Fatal(got)
	}
	checkPatch(t, got.Files[0], "update", 1, 1, "+linked")
	root := t.TempDir()
	report := func(name string) {
		t.Helper()
		if _, err := Read(t.Context(), name, protocol.ChangesRead{SessionID: "s"}, nil); err == nil || strings.Contains(err.Error(), name) {
			t.Fatal("unbound root", err)
		}
	}
	report(root)
	report(".")
	if err := os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: "+filepath.Join(parent.root, ".git")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	report(root)
	if runtime.GOOS != "windows" {
		alias := filepath.Join(t.TempDir(), "alias")
		if err := os.Symlink(linked.root, alias); err != nil {
			t.Fatal(err)
		}
		report(alias)
	}
}

func TestMaskChangedLinesWithoutBreakingHunks(t *testing.T) {
	f := projectFixture(t)
	hash := strings.Repeat("abc012de", 5)
	f.put("src/auth/token.go", "package auth\npassword=syntheticOld\nkeep\n")
	f.commit()
	f.put("src/auth/token.go", "package auth\npassword=syntheticNew\nkeep\n"+hash+"\n")
	f.put("build.txt", "start\nAuthorization: Bearer syntheticNew\nend\n")
	page := f.read(protocol.ChangesRead{SessionID: "s"})
	if paths(page) != "build.txt,src/auth/token.go" {
		t.Fatal("lost changed source")
	}
	checkPatch(t, page.Files[0], "add", 3, 0, "+start\n+[redacted]\n+end")
	checkPatch(t, page.Files[1], "update", 2, 1, "-[redacted]\n+[redacted]\n keep\n+"+hash)
	hunks := "@@ -1 +1 @@ password=syntheticHeader\n-synthetic=old\n+token=" + hash + "\n@@ -7,2 +7,2 @@\n secret=syntheticContext\n-old\n+new\n"
	d := protocol.ChangedFile{Kind: "update", Path: "a.go"}
	setPatch(&d, hunks, false)
	checkPatch(t, d, "update", 2, 2, "@@ -1 +1 @@ [redacted]\n-synthetic=old\n+[redacted]\n@@ -7,2 +7,2 @@\n [redacted]\n-old\n+new")
	if _, _, ok := countLines(*d.Diff, false); !ok {
		t.Fatal("redaction broke unified diff grammar")
	}
	buf, _ := json.Marshal([]any{page, d})
	for _, private := range []string{"syntheticOld", "syntheticNew", "syntheticHeader", "syntheticContext"} {
		if strings.Contains(string(buf), private) {
			t.Fatal("credential escaped redaction")
		}
	}
}
