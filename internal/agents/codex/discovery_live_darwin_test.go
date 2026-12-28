package codex

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"tapit/protocol/session"
)

// The App Server, both project registrations and the model endpoint are
// isolated by newScopeLab. Never create projects in a user's real profile.
func TestIsolatedCodexDiscovery(t *testing.T) {
	l := newScopeLab(t, false, true)
	if l.c.serverHome != l.home {
		t.Fatal("expected disposable App Server")
	}
	h, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := &Adapter{Home: h, Socket: l.c.cfg.Socket, NativeCreate: true}
	if e := a.Install(l.ctx); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(a.Shutdown)
	rt, e := a.Open(l.ctx)
	if e != nil {
		t.Fatal(e)
	}
	c := rt.(*client)
	list := func() session.Snapshot {
		t.Helper()
		r, e := c.List(l.ctx, session.List{Agent: "codex", IncludeActivity: true})
		if e != nil || !r.Valid() {
			t.Fatal("invalid snapshot", e)
		}
		return r
	}
	old := list()
	if len(old.Projects) != 1 {
		t.Fatal("expected isolated fixture project")
	}
	second := filepath.Join(h, "second")
	if e := os.Mkdir(second, 0700); e != nil {
		t.Fatal(e)
	}
	var reply struct{ Project nativeProject }
	if e := l.c.call(l.ctx, "project/create", object{"name": "Shared", "roots": []object{{"path": l.dir}, {"path": second}}, "idempotencyKey": "tapit-discovery"}, &reply); e != nil {
		t.Fatal("add project", e)
	}
	next := list()
	if len(next.Projects) != 2 || reply.Project.ID == "" {
		t.Fatal("new multi-root project missing")
	}
	var target string
	for _, p := range next.Projects {
		if p.Name == "Shared" && p.CanCreate {
			target = p.ID
		}
	}
	if target == "" || target == old.Projects[0].ID {
		t.Fatal("missing separate target")
	}
	q := session.Start{Agent: "codex", Project: target, Text: "Tapit 047 discovery"}
	info, err := c.Start(l.ctx, q)
	if err != nil {
		t.Fatal("create in shared project", err)
	}
	for until := time.Now().Add(8 * time.Second); ; time.Sleep(40 * time.Millisecond) {
		snap := list()
		if len(snap.Sessions) == 1 && snap.Sessions[0].ID == info.ID && snap.Sessions[0].Project == target && snap.Sessions[0].Activity == session.Idle {
			break
		}
		if time.Now().After(until) {
			t.Fatal("new thread did not settle in its requested group")
		}
	}
	if err := l.c.call(l.ctx, "project/update", object{"projectId": reply.Project.ID, "name": "Renamed"}, nil); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range list().Projects {
		found = found || (p.ID == target && p.Name == "Renamed")
	}
	if !found {
		t.Fatal("renaming lost project identity")
	}
	if err := l.c.call(l.ctx, "project/delete", object{"projectId": reply.Project.ID}, nil); err != nil {
		t.Fatal(err)
	}
	if got := list(); len(got.Projects) != 1 || got.Projects[0].ID != old.Projects[0].ID {
		t.Fatal("removed project persisted")
	}
	if _, e := c.Start(l.ctx, q); e == nil {
		t.Fatal("accepted a stale project ID")
	}
}
