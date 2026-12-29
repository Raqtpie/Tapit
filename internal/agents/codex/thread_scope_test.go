package codex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"tapit/protocol/session"
)

func TestDiscoveryMatchesLocalThreadsAndNoAdditionalRoots(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	mkdir := func(path string) string {
		dir := filepath.Join(home, path)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	root, child := mkdir("main"), mkdir("main/sub")
	inner, nested := mkdir("main/sub/nested"), mkdir("main/sub/nested/work")
	sibling := mkdir("main-other")
	chat := mkdir("Documents/Codex/2026-12-23/new-chat-2")
	c := &client{cfg: settings{Generation: "synthetic", Create: true, DiscoverProjects: true}, serverHome: mkdir(".codex")}
	rows := []nativeProject{discoveryRow("root", root), discoveryRow("inner", inner), discoveryRow("empty"), discoveryRow("away", filepath.Join(home, "missing"))}
	scope := discoveredScope(c.cfg, rows)
	if len(scope) != 4 || scope[2].creatable() || scope[3].creatable() {
		t.Fatal("lost empty project or allowed an unregistered create target")
	}
	index := c.threadIndex(scope)
	for _, tc := range []struct {
		cwd, owner, want string
	}{
		{root, "root", "root"}, {root, "", "root"}, {child, "", "root"}, {child, "root", "root"},
		{nested, "", "inner"}, {nested, "root", "root"}, {sibling, "empty", "empty"},
		{chat, "", session.GeneralProject}, {chat, "empty", "empty"},
		{mkdir("Documents/Codex/2026-12-23/Review V2.0_中文"), "", session.GeneralProject},
		{mkdir("Documents/Codex/2026-12-23/--Test"), "", session.GeneralProject},
	} {
		t.Run(tc.want+"/"+filepath.Base(tc.cwd)+"/"+tc.owner, func(t *testing.T) {
			v := thread{ID: tid, Cwd: tc.cwd, ProjectID: tc.owner, Source: json.RawMessage(`"vscode"`)}
			p, ok := index.resolve(v)
			if !ok || !p.matches(v) || p.Dir != v.Cwd || p.Native != tc.want && !(tc.want == session.GeneralProject && p.general()) {
				t.Fatal("wrong thread owner")
			}
			if tc.cwd != root && (!p.detached || p.creatable()) {
				t.Fatal("thread cwd became a new project root")
			}
			if tc.owner != "" && p.detached {
				v.ProjectID = ""
				if p.matches(v) {
					t.Fatal("lost the only native proof of ownership")
				}
			}
		})
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(sibling, link); err != nil {
		t.Fatal(err)
	}
	for _, v := range []thread{
		{ID: tid, Cwd: root, ProjectID: "other"}, {ID: tid, Cwd: chat, ProjectID: "other"},
		{ID: tid, Cwd: sibling}, {ID: tid, Cwd: link}, {ID: tid, Cwd: link, ProjectID: "root"},
		{ID: tid, Cwd: filepath.Join(root, "missing")}, {ID: tid, Cwd: root + "/../main/sub"},
		{ID: tid, Cwd: child, Archived: true}, {ID: tid, Cwd: child, Ephemeral: true},
		{ID: tid, Cwd: chat, AttachedToThreadID: foreign}, {ID: tid, Cwd: chat, ParentThreadID: foreign},
		{ID: tid, Cwd: child, Source: json.RawMessage(`{"subAgent":"other"}`)},
		{ID: tid, Cwd: root, Environments: []threadEnvironment{{EnvironmentID: "remote", Cwd: root}}},
		{ID: tid, Cwd: root, Environments: []threadEnvironment{{EnvironmentID: "local", Cwd: sibling}}},
		{ID: tid, Cwd: mkdir("Documents/Codex/2026-12-23/.private")}, {ID: tid, Cwd: filepath.Dir(chat)}, {ID: tid, Cwd: mkdir("Documents/Codex/2026-02-30/new-chat")},
		{ID: tid, Cwd: mkdir("Documents/Codex/2026-12-23/new-chat/work")},
		{ID: tid, Cwd: mkdir("other/Documents/Codex/2026-12-23/new-chat")},
	} {
		if _, ok := index.resolve(v); ok {
			t.Fatalf("out of scope thread admitted: %+v", v)
		}
	}
	// The project filter must not reinterpret an ambiguous nested session.
	ambiguous := c.threadIndex(discoveredScope(c.cfg, append(rows, discoveryRow("dup", inner))))
	if _, ok := ambiguous.resolve(thread{ID: tid, Cwd: nested}); ok {
		t.Fatal("a tie fell back to a broader ancestor")
	}
	c.cfg.DiscoverProjects = false
	index = c.threadIndex(scope[:1])
	for _, dir := range []string{chat, sibling, child, nested} {
		if _, ok := index.resolve(thread{ID: tid, Cwd: dir, ProjectID: "root"}); ok {
			t.Fatal("explicit scope expanded")
		}
	}
	if _, ok := index.resolve(thread{ID: tid, Cwd: root, ProjectID: "root"}); !ok {
		t.Fatal("lost an exact explicitly registered thread")
	}
}

func TestDiscoveredThreadCannotAcquireFileApprovals(t *testing.T) {
	c, s := example(t)
	p := s.project
	p.detached = true
	c.cfg.DynamicDirectories = true
	c.cfg.CommandFileRoot, c.cfg.EditRoot = p.Dir, p.Dir
	write := item{Type: "fileChange", ID: "write", Changes: []fileChange{{Path: "test.txt", Diff: "new"}}}
	write.Changes[0].Kind.Type = "add"
	q := notification{ThreadID: tid, TurnID: "active", ItemID: "write", Cwd: p.Dir}
	raw := packet{Method: "item/fileChange/requestApproval", ID: json.RawMessage("15")}
	if c.approval(s.project, write, raw, q) == nil {
		t.Fatal("invalid positive control")
	}
	if c.approval(p, write, raw, q) != nil || p.creatable() || p.sameBinding(s.project) {
		t.Fatal("a session-only binding could grant file access")
	}
}

func TestUnassignedDesktopGroupNeverRegistersOrApproves(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	c, s := example(t)
	c.serverHome = filepath.Join(home, ".codex")
	c.cfg.DiscoverProjects, c.cfg.Create, c.cfg.Generation = true, true, "example"
	c.cfg.Projects = nil
	dir := filepath.Join(home, "projects", "desk")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	index := c.threadIndex(nil)
	row := thread{ID: tid, Cwd: dir, Originator: "Codex Desktop", Source: json.RawMessage(`"vscode"`)}
	p, ok := index.resolve(row)
	if !ok || !p.inferred() || p.general() || p.Name != "desk" || p.creatable() || !p.detached {
		t.Fatal("lost Desktop grouping")
	}
	row.ID = foreign
	if other, ok := index.resolve(row); !ok || !other.sameBinding(p) {
		t.Fatal("same folder did not group")
	}
	for _, name := range []string{"tapit", "ide", ""} {
		v := row
		v.Originator = name
		if _, ok := index.resolve(v); ok || p.matches(v) {
			t.Fatal("inferred from an unrelated client")
		}
	}
	for _, path := range []string{home, c.serverHome, filepath.Join(home, ".private", "desk"), filepath.Join(home, "Documents", "Codex", "unrelated")} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
		v := row
		v.Cwd = path
		if _, ok := index.resolve(v); ok {
			t.Fatal("interpreted a private folder as a Desktop project")
		}
	}
	q := notification{ThreadID: tid, TurnID: "active", ItemID: "cmd", Cwd: s.project.Dir, Command: "pwd"}
	raw := packet{Method: "item/commandExecution/requestApproval", ID: json.RawMessage("20")}
	if c.approval(s.project, item{}, raw, q) == nil {
		t.Fatal("invalid command control")
	}
	q.Cwd = p.Dir
	if c.approval(p, item{}, raw, q) != nil {
		t.Fatal("Desktop grouping acquired command approval")
	}
	if _, err := c.startProject(t.Context(), nil, p.ID); err == nil {
		t.Fatal("Desktop grouping acquired creation permission")
	}
}

func TestDesktopChatTargetNeverReusesAnExistingRoot(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	c := &client{cfg: settings{DiscoverProjects: true, Create: true}, serverHome: filepath.Join(home, ".codex")}
	root := c.desktopChatRoot()
	if root == "" || c.newChatDirectory(nil) == "" {
		t.Fatal("no ordinary draft target")
	}
	c.cfg.Create = false
	if c.newChatDirectory(nil) != "" {
		t.Fatal("creation without native-create")
	}
	c.cfg.Create = true
	c.cfg.Projects = []project{{ID: session.GeneralProject, Dir: home}}
	if c.newChatDirectory(nil) != "" {
		t.Fatal("overrode explicit general directory")
	}
	c.cfg.Projects = nil
	c.serverHome = filepath.Join(home, "other")
	if c.newChatDirectory(nil) != "" {
		t.Fatal("guessed custom storage")
	}
	c.serverHome = filepath.Join(home, ".codex")
	if err := os.MkdirAll(filepath.Dir(root), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), root); err != nil {
		t.Fatal(err)
	}
	if c.newChatDirectory(nil) != "" {
		t.Fatal("accepted symlinked chat location")
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{root, filepath.Dir(root), c.newChatDirectory(nil)} {
		if c.newChatDirectory([]project{{ID: "owner", Dir: dir}}) != "" {
			t.Fatal("a named root acquired ordinary chats")
		}
	}
}
