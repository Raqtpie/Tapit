//go:build darwin || linux

package cc

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/google/uuid"

	"tapit/internal/agents"
	"tapit/protocol/session"
)

func TestDesktopScratchCatalog(t *testing.T) {
	a, b, home := discoveryRegistration(t, false, true)
	const folder = "scratch-2026-12-29-225479"
	ns, account := uuid.NewString(), uuid.NewString()
	pathFor := func(app string) string {
		return filepath.Join(home, "Library", "Application Support", app, "scratch-workspaces", ns, account, folder)
	}
	discover := func(path string) event {
		t.Helper()
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
		e := discoveryEvent(path)
		status, rows := discoveryRequest(b, e)
		for _, row := range rows {
			if row.Path == path {
				e.Project = row.ID
			}
		}
		if status != 200 || e.Project == "" || e.Project == session.GeneralProject {
			t.Fatalf("missing distinct workspace, status %d", status)
		}
		return e
	}
	first := discover(pathFor("Claude-3p"))
	second := discover(pathFor("Claude"))
	named := discover(filepath.Join(home, "one", folder))
	list := func(origins bool, offset int) session.Snapshot {
		t.Helper()
		s, err := b.List(t.Context(), session.List{Agent: "cc", IncludeOrigins: origins, IncludeStartModels: true, IncludeStartRecovery: true, Offset: offset})
		if err != nil || !s.Valid() {
			t.Fatal("list", err)
		}
		return s
	}
	// Reopen the discovery cache with no current rows, exactly as after the
	// last chat in a temporary workspace has disappeared.
	a.Shutdown()
	b = openDiscovery(t, a)
	empty := list(true, 0)
	if len(empty.Projects) != 2 || !slices.ContainsFunc(empty.Projects, func(p session.Project) bool { return p.ID == named.Project && p.Name == folder && p.Origin == "" }) {
		t.Fatalf("scratch leaked or distinct project lost: %+v", empty.Projects)
	}
	if !slices.Contains(b.Capabilities(), "session.origins") {
		t.Fatal("missing project origins")
	}
	for _, e := range []event{first, second} {
		p, ok := b.project(e.Project)
		if !ok || p.Path != e.Path || !b.desktopScratch(p) {
			t.Fatal("missing original directory identity")
		}
		b.mu.Lock()
		b.insert(session.Info{ID: e.ID, Project: e.Project, Title: "Desktop chat"})
		b.mu.Unlock()
		if _, granted := b.creationTarget(e.Project); granted {
			t.Fatal("scratch offered as creation target")
		}
		if _, err := b.Start(t.Context(), session.Start{Agent: "cc", Project: e.Project, Text: "not sent"}); err != agents.ErrStartNotDispatched {
			t.Fatal("unexpected start", err)
		}
		if _, err := b.List(t.Context(), session.List{Agent: "cc", Project: e.Project, PrepareStart: true, IncludeStartRecovery: true, IncludeStartModels: true}); err == nil {
			t.Fatal("scratch was prepared")
		}
	}
	for _, origins := range []bool{false, true} {
		s := list(origins, 0)
		if len(s.Sessions) != 2 || s.Sessions[0].Project != first.Project || s.Sessions[1].Project != second.Project || len(s.Projects) != 4 {
			t.Fatal("rebound chats", s)
		}
		for _, p := range s.Projects {
			if p.ID != first.Project && p.ID != second.Project {
				continue
			}
			if p.Name != "普通对话" || (p.Origin == "scratch") != origins || p.CanCreate || p.CanPrepare || len(p.StartModels) != 0 {
				t.Fatal("invalid scratch project", p)
			}
		}
		raw, _ := json.Marshal(s)
		if bytes.Contains(raw, []byte(home)) || bytes.Contains(raw, []byte(account)) {
			t.Fatal("exposed a local directory")
		}
		if got := list(origins, 2); len(got.Projects) != 4 || len(got.Sessions) != 0 {
			t.Fatal("project visibility depended on page offset")
		}
	}
	if p, ok := b.creationTarget(session.GeneralProject); !ok || p.Path == first.Path || p.Path == second.Path {
		t.Fatal("real general slot lost")
	}
}

func TestDesktopScratchRequiresExactDiscoveredLocation(t *testing.T) {
	_, b, home := discoveryRegistration(t, false, false)
	base := filepath.Join(home, "Library", "Application Support", "Claude", "scratch-workspaces")
	id, account := uuid.NewString(), uuid.NewString()
	name := "scratch-2026-12-29-225479"
	path := filepath.Join(base, id, account, name)
	p := project{ID: uuid.NewString(), Path: path}
	if !b.desktopScratch(p) {
		t.Fatal("unrecognized native workspace")
	}
	for _, other := range []string{filepath.Join(home, name), filepath.Join(base, "parent", account, name), filepath.Join(base, id, name), filepath.Join(path, name), path + "-repo", filepath.Join(base, id, account, "scratch-notes")} {
		if b.desktopScratch(project{ID: p.ID, Path: other}) {
			t.Fatal("misclassified ordinary project", other)
		}
	}
	// A deliberately configured project keeps its name even at this location.
	cfg := b.cfg
	cfg.Projects = []project{p}
	explicit := bridge{cfg: cfg}
	if explicit.desktopScratch(p) {
		t.Fatal("explicit grant changed")
	}
}
