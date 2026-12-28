package codex

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"tapit/protocol/session"
)

func discoveryRow(id string, paths ...string) nativeProject {
	row := nativeProject{ID: id, Name: id}
	for _, p := range paths {
		row.Roots = append(row.Roots, struct{ Path string }{p})
	}
	return row
}

func TestDiscoveryProjectIdentityAndAttribution(t *testing.T) {
	a, _ := filepath.EvalSymlinks(t.TempDir())
	b, _ := filepath.EvalSymlinks(t.TempDir())
	solo, multi := discoveryRow("solo", a), discoveryRow("both", a, b)
	cfg := settings{Generation: "install", DiscoverProjects: true}
	scope := discoveredScope(cfg, []nativeProject{multi, solo})
	if len(scope) != 3 || scope[0].ID != scope[1].ID || scope[0].ID == scope[2].ID {
		t.Fatal("incorrect root grouping")
	}
	for _, tc := range []struct {
		cwd, owner string
		want       int
	}{
		{a, "", 2}, {b, "", 1}, {a, "both", 0}, {b, "both", 1}, {a, "solo", 2}, {b, "solo", -1}, {a, "unknown", -1},
	} {
		got := -1
		for i, p := range scope {
			if p.matches(thread{Cwd: tc.cwd, ProjectID: tc.owner, ID: tid}) {
				if got != -1 {
					t.Fatal("ambiguous thread leaked into multiple groups")
				}
				got = i
			}
		}
		if got != tc.want {
			t.Errorf("thread in %q with owner %q matched %d, want %d", tc.cwd, tc.owner, got, tc.want)
		}
	}
	multi.Name = "new name"
	refreshed := discoveredScope(cfg, []nativeProject{solo, multi})
	if refreshed[1].ID != scope[0].ID || refreshed[1].Name != multi.Name || refreshed[1].sameBinding(refreshed[2]) {
		t.Fatal("identity changed on rename or distinct roots shared a binding")
	}
	if discoveredScope(cfg, []nativeProject{discoveryRow("solo", b)})[0].ID == scope[2].ID {
		t.Fatal("rebound old phone target")
	}
	for _, p := range discoveredScope(cfg, []nativeProject{solo, discoveryRow("other", a)}) {
		if p.matches(thread{ID: tid, Cwd: a}) {
			t.Fatal("chose between two equal candidates")
		}
	}
}

func TestDiscoveryRefreshEmptyAndRemoved(t *testing.T) {
	f := newSessionFixture(t)
	c := f.client
	c.cfg = settings{Socket: c.cfg.Socket, DiscoverProjects: true, Create: true, Generation: "live"}
	second := filepath.Join(f.project.Dir, "second")
	if err := os.Mkdir(second, 0700); err != nil {
		t.Fatal(err)
	}
	q := session.List{Agent: "codex"}
	list := func(rows ...nativeProject) session.Snapshot {
		t.Helper()
		type result struct {
			page session.Snapshot
			err  error
		}
		done := make(chan result, 1)
		go func() { s, e := c.List(t.Context(), q); done <- result{s, e} }()
		f.next("model/list").reply(object{"data": []any{}})
		if len(rows) > 1 {
			f.next("project/list").reply(object{"data": rows[:1], "nextCursor": "more"})
			rows = rows[1:]
		}
		f.next("project/list").reply(object{"data": rows})
		r := <-done
		if r.err != nil || !r.page.Valid() {
			t.Fatal("invalid listing", r.err)
		}
		return r.page
	}
	first := discoveryRow(f.project.Native, f.project.Dir)
	if r := list(); len(r.Projects) != 0 || len(r.Sessions) != 0 {
		t.Fatal("empty catalog should stay connected")
	}
	r := list(first)
	if len(r.Projects) != 1 || len(r.Sessions) != 2 {
		t.Fatalf("initial snapshot %d %d", len(r.Projects), len(r.Sessions))
	}
	more := list(discoveryRow("new", second), first)
	if len(more.Projects) != 2 || len(more.Sessions) != 2 || more.Projects[1].ID != r.Projects[0].ID || !more.Projects[0].CanCreate {
		t.Fatal("new empty project not discovered")
	}
	removed := list(discoveryRow("new", second))
	if len(removed.Sessions) != 0 {
		t.Fatal("removed project still visible")
	}
	done := make(chan error, 1)
	go func() {
		_, e := c.Start(t.Context(), session.Start{Agent: "codex", Text: "unsent", Project: r.Projects[0].ID})
		done <- e
	}()
	f.next("project/list").reply(object{"data": []any{}})
	if err := <-done; err == nil {
		t.Fatal("accepted removed project")
	}
}

func TestDiscoveryMultiRootStartChecksNativeProject(t *testing.T) {
	f := newSessionFixture(t)
	c := f.client
	c.cfg = settings{Socket: c.cfg.Socket, DiscoverProjects: true, Create: true, Generation: "live"}
	secondary, _ := filepath.EvalSymlinks(t.TempDir())
	rows := []nativeProject{discoveryRow("multiple", f.project.Dir, secondary), discoveryRow("other", f.project.Dir)}
	primary := discoveredScope(c.cfg, rows)[0]
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		_, e := c.Start(ctx, session.Start{Agent: "codex", Text: "not delivered", Project: primary.ID})
		done <- e
	}()
	f.next("project/list").reply(object{"data": rows})
	req := f.next("thread/start")
	var params object
	if json.Unmarshal(req.Params, &params) != nil || params["projectId"] != "multiple" || params["cwd"] != f.project.Dir {
		t.Fatal("wrong target")
	}
	req.reply(object{"thread": thread{ID: tid, Cwd: f.project.Dir, ProjectID: "other"}})
	if err := <-done; err == nil {
		t.Fatal("host switched projects but accepted first message")
	}
}

func TestDiscoveryApprovalPathCannotRegisterProject(t *testing.T) {
	dir := t.TempDir()
	a := Adapter{Home: t.TempDir(), DiscoverProjects: true, Commands: true, WriteRoot: dir, EditRoot: dir, CommandFileRoot: dir}
	s, err := a.plan()
	if err != nil || s.CommandFileRoot == "" || s.WriteRoot == "" || s.EditRoot == "" {
		t.Fatal("lost explicit file filter", err)
	}
	if len(s.Projects) > 0 || len(discoveredScope(s, nil)) != 0 {
		t.Fatal("approval path became a desktop project")
	}
	if got := discoveredScope(s, []nativeProject{discoveryRow("one", dir)}); len(got) != 1 || got[0].Dir != s.WriteRoot {
		t.Fatal("exact project not discovered")
	}
}
