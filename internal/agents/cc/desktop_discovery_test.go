//go:build darwin || linux

package cc

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"tapit/protocol/session"
)

func discoveryFixture(t *testing.T, explicit bool) (*Adapter, *bridge, string) {
	t.Helper()
	return discoveryRegistration(t, explicit, false)
}

func discoveryRegistration(t *testing.T, explicit, create bool) (*Adapter, *bridge, string) {
	t.Helper()
	// The Desktop Mod canonicalizes /tmp to /private/tmp on macOS. On
	// Linux use a short path without that alias for the Unix socket fixture.
	tmp := "/tmp"
	if runtime.GOOS == "linux" {
		tmp = "/var/tmp"
	}
	base, err := os.MkdirTemp(tmp, "t42-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	root, err := filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", root)
	for _, dir := range []string{"tapit/cc", "one/repo", "two/repo", "three"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	a := &Adapter{Home: filepath.Join(root, "tapit"), UserPlugin: true, DiscoverProjects: !explicit, NativeCreate: create, DynamicDirectories: create && !explicit}
	if explicit {
		a.Projects = []string{filepath.Join(root, "one/repo")}
	}
	cfg, err := a.prepare()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.installations()) != 1 {
		t.Fatal("expected one user registration")
	}
	owner := cfg.installations()[0]
	owner.Registered, owner.Installed = true, true
	if err = save(filepath.Join(a.root(), "enabled"), cfg); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Shutdown)
	return a, openDiscovery(t, a), root
}

func openDiscovery(t *testing.T, a *Adapter) *bridge {
	t.Helper()
	r, err := a.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	b := r.(*bridge)
	b.mu.Lock()
	b.signalIndex()
	b.mu.Unlock()
	return b
}

func discoveryRequest(b *bridge, v event) (int, []desktopProjectPath) {
	payload, _ := json.Marshal(v)
	w := httptest.NewRecorder()
	b.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "http://localhost/desktop/projects", bytes.NewReader(payload)))
	var result struct {
		Projects []desktopProjectPath `json:"projects"`
	}
	if w.Code == http.StatusOK {
		d := json.NewDecoder(w.Body)
		d.DisallowUnknownFields()
		if d.Decode(&result) != nil {
			return 0, nil
		}
	}
	return w.Code, result.Projects
}

func discoveryEvent(path string) event {
	return event{ID: "local_" + uuid.NewString(), SID: uuid.NewString(), Path: path}
}

func TestDesktopDiscoveryColdIdentity(t *testing.T) {
	a, b, root := discoveryRegistration(t, false, true)
	if len(b.cfg.Projects) != 0 || b.cfg.Registration == nil {
		t.Fatal("an implicit working directory was registered")
	}
	empty, err := b.List(t.Context(), session.List{Agent: "cc"})
	if err != nil || !empty.Valid() || len(empty.Projects) != 0 || len(empty.Sessions) != 0 {
		t.Fatal(empty, err)
	}
	first := discoveryEvent(filepath.Join(root, "one/repo"))
	second := discoveryEvent(filepath.Join(root, "two/repo"))
	status, one := discoveryRequest(b, first)
	if status != 200 || len(one) != 2 || one[1].ID != session.GeneralProject || one[0].Path != first.Path || !localID.MatchString("local_"+one[0].ID) {
		t.Fatal(status, one)
	}
	status, two := discoveryRequest(b, second)
	if status != 200 || len(two) != 3 || two[0] != one[0] || two[1] != one[1] || two[0].ID == two[2].ID || two[2].Path != second.Path {
		t.Fatal(status, two)
	}
	status, again := discoveryRequest(b, first)
	if status != 200 || len(again) != 3 || again[0] != two[0] || again[1] != two[1] || again[2] != two[2] || len(b.cfg.Projects) != 0 {
		t.Fatal("mutated installation or dropped a newer project")
	}
	first.Project, second.Project = one[0].ID, two[2].ID
	first.Self = &session.Info{ID: first.ID, Project: first.Project, Title: "Synthetic A"}
	second.Self = &session.Info{ID: second.ID, Project: second.Project, Title: "Synthetic B"}
	first.Rows = []session.Info{*first.Self, *second.Self, {ID: "local_" + uuid.NewString(), Project: "unbound", Title: "Unknown"}}
	targets := []string{first.Project, second.Project}
	first.CreateTargets = &targets
	if b.handle("/poll", first) == nil || b.dispatch("/index", first) == nil {
		t.Fatal("Mod registration failed")
	}
	if b.creationHost(second.Project) != first.ID || b.live(second.ID) != nil {
		t.Fatal("an unbound session became live or a named destination disappeared")
	}
	snapshot, err := b.List(t.Context(), session.List{Agent: "cc", IncludeActivity: true})
	wire, _ := json.Marshal(snapshot)
	if err != nil || len(snapshot.Sessions) != 2 || len(snapshot.Projects) != 3 || snapshot.Projects[0].Name != "repo" || snapshot.Projects[2].Name != "repo" || !snapshot.Projects[2].CanCreate ||
		bytes.Contains(wire, []byte(root)) || bytes.Contains(wire, []byte("Unknown")) {
		t.Fatal("bad project snapshot", string(wire), err)
	}
	dir := filepath.Join(a.root(), desktopProjectsFile)
	st, err := os.Lstat(dir)
	if err != nil || !safeHint(st) {
		t.Fatal("unsafe discovery cache", err)
	}
	raw, err := os.ReadFile(dir)
	if err != nil || bytes.Contains(raw, []byte(first.SID)) || bytes.Contains(raw, []byte(first.ID)) || bytes.Contains(raw, []byte("Synthetic")) {
		t.Fatal("session data reached project cache")
	}
	a.Shutdown()
	b = openDiscovery(t, a)
	restored, err := b.List(t.Context(), session.List{Agent: "cc", IncludeActivity: true})
	if err != nil || len(restored.Projects) != 3 || len(restored.Sessions) != 2 || len(b.engines) != 0 ||
		restored.Projects[0].ID != first.Project || restored.Projects[2].ID != second.Project || restored.Projects[2].CanCreate ||
		restored.Sessions[0].Title == "Synthetic A" || restored.Sessions[1].Activity != session.Unknown {
		t.Fatal("invalid cold state", restored, err)
	}
	if status, rows := discoveryRequest(b, first); status != 200 || len(rows) != 3 || rows[2] != two[2] {
		t.Fatal("unstable project id")
	}
	if err = os.Rename(second.Path, second.Path+".old"); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(second.Path, 0700); err != nil {
		t.Fatal(err)
	}
	if _, ok := b.project(second.Project); ok || b.hintAllowed(second.ID, second.Project) {
		t.Fatal("inherited old directory")
	}
	if code, _ := discoveryRequest(b, second); code == 200 {
		t.Fatal("old local ID rebound after directory replacement")
	}
	remaining, err := b.List(t.Context(), session.List{Agent: "cc"})
	if err != nil || len(remaining.Projects) != 2 || len(remaining.Sessions) != 1 {
		t.Fatal("orphan rows after path replacement", remaining, err)
	}
	a.Shutdown()
	b = openDiscovery(t, a)
	if _, ok := b.project(second.Project); ok || len(b.dormant) != 1 {
		t.Fatal("stale identity restored")
	}
	a.Shutdown()
	if err = os.Remove(filepath.Join(a.root(), "enabled")); err != nil {
		t.Fatal(err)
	}
	if err = removePending(a.root()); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatal("disconnect left project cache", err)
	}
}

func TestDesktopDiscoveryExplicitScope(t *testing.T) {
	a, b, root := discoveryFixture(t, true)
	for _, path := range []string{"one/repo", "two/repo"} {
		if code, _ := discoveryRequest(b, discoveryEvent(filepath.Join(root, path))); code == 200 {
			t.Fatal("legacy grant became discovery")
		}
	}
	if _, err := os.Lstat(filepath.Join(a.root(), desktopProjectsFile)); !os.IsNotExist(err) {
		t.Fatal("legacy registration was modified")
	}
	if len(b.discovered.projects(b.cfg)) != 1 {
		t.Fatal("explicit scope changed")
	}
}

func TestDesktopDiscoveryRejectsForeignEvidence(t *testing.T) {
	a, b, root := discoveryFixture(t, false)
	path := filepath.Join(root, "one/repo")
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(path, alias); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{alias, root, filepath.Dir(root), a.Home, a.root(), "/", path + "/../repo", "", path + "/no-such-dir", "relative", "https://example.com"} {
		if status, _ := discoveryRequest(b, discoveryEvent(dir)); status == 200 {
			t.Fatalf("unexpected project: %s", dir)
		}
	}
	for _, e := range []event{
		{ID: chatID, SID: "not-a-uuid", Path: path},
		{ID: chatID, SID: uuid.Nil.String(), Path: path},
		{ID: "remote_" + uuid.NewString(), SID: uuid.NewString(), Path: path},
		{ID: chatID, SID: uuid.NewString(), Path: path, Project: session.GeneralProject},
		{ID: chatID, SID: uuid.NewString(), Path: path, Launch: "cli"},
	} {
		if code, _ := discoveryRequest(b, e); code == 200 {
			t.Fatal("invalid scope accepted")
		}
	}
	e := discoveryEvent(path)
	if runtime.GOOS == "darwin" {
		e.Path = strings.TrimPrefix(path, "/private")
	}
	status, projects := discoveryRequest(b, e)
	if status != 200 || len(projects) != 1 || projects[0].Path != path {
		t.Fatal("canonical path not recognized", status)
	}
	e.Project = projects[0].ID
	e.Self = &session.Info{ID: e.ID, Project: e.Project}
	if b.handle("/poll", e) == nil {
		t.Fatal("poll failed")
	}
	for _, changed := range []event{
		{ID: e.ID, SID: e.SID, Path: filepath.Join(root, "three")},
		{ID: e.ID, SID: uuid.NewString(), Path: path},
		{ID: otherID, SID: e.SID, Path: filepath.Join(root, "three")},
	} {
		if status, _ := discoveryRequest(b, changed); status == 200 {
			t.Fatal("stale or reassigned engine")
		}
	}
	if err := os.Remove(filepath.Join(a.root(), "enabled")); err != nil {
		t.Fatal(err)
	}
	if _, items := discoveryRequest(b, discoveryEvent(filepath.Join(root, "three"))); len(items) != 0 || len(b.discovered.projects(b.cfg)) != 1 {
		t.Fatal("registered after disconnect")
	}
}

func TestDesktopDiscoveryConcurrentReports(t *testing.T) {
	_, b, root := discoveryFixture(t, false)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			p := []string{"one/repo", "two/repo", "three"}[i%3]
			code, rows := discoveryRequest(b, discoveryEvent(filepath.Join(root, p)))
			if code != 200 || len(rows) == 0 || len(rows) > 3 {
				t.Errorf("failed registration %d", code)
				return
			}
			for _, row := range rows {
				if _, ok := b.project(row.ID); !ok {
					t.Error("missing concurrent project")
				}
			}
		}(i)
	}
	wg.Wait()
	if len(b.discovered.projects(b.cfg)) != 3 || len(b.engines) != 0 {
		t.Fatal("duplicated a project or activated a dormant engine")
	}
}

func TestDesktopDiscoveryCacheScope(t *testing.T) {
	for _, tc := range []string{"registration", "removed", "corrupt", "public", "link", "hardlink", "disabled"} {
		t.Run(tc, func(t *testing.T) {
			a, b, root := discoveryFixture(t, false)
			code, rows := discoveryRequest(b, discoveryEvent(filepath.Join(root, "one/repo")))
			if code != 200 || len(rows) != 1 {
				t.Fatal("registration failed")
			}
			a.Shutdown()
			f := filepath.Join(a.root(), desktopProjectsFile)
			cfg := b.cfg
			var err error
			switch tc {
			case "registration":
				cfg.Socket = filepath.Join(a.root(), "later.sock")
				err = save(filepath.Join(a.root(), "enabled"), cfg)
			case "removed":
				err = os.Remove(rows[0].Path)
			case "corrupt":
				err = os.WriteFile(f, []byte("{"), 0600)
			case "public":
				err = os.Chmod(f, 0644)
			case "link":
				if err = os.Rename(f, f+".other"); err == nil {
					err = os.Symlink(f+".other", f)
				}
			case "hardlink":
				err = os.Link(f, f+".other")
			case "disabled":
				cfg.DiscoverProjects = false
				cfg.Projects = []project{*cfg.Registration}
				cfg.Registration = nil
				cfg.Projects[0].ID = uuid.NewString()
				cfg.Projects[0].Path = filepath.Join(root, "two/repo")
				err = save(filepath.Join(a.root(), "enabled"), cfg)
			}
			if err != nil {
				t.Fatal(err)
			}
			b = openDiscovery(t, a)
			if _, ok := b.project(rows[0].ID); ok || len(b.discovered.projects(cfg)) != len(cfg.Projects) {
				t.Fatal("reused invalid discovery cache")
			}
			if tc == "public" || tc == "link" || tc == "hardlink" {
				if code, _ := discoveryRequest(b, discoveryEvent(filepath.Join(root, "three"))); code == 200 {
					t.Fatal("replaced a foreign file")
				}
			}
		})
	}
}

func TestDesktopDiscoveryMixedScopeBeyond32(t *testing.T) {
	a, b, root := discoveryFixture(t, true)
	cfg := b.cfg
	a.Shutdown()
	cfg.DiscoverProjects = true
	if err := save(filepath.Join(a.root(), "enabled"), cfg); err != nil {
		t.Fatal(err)
	}
	b = openDiscovery(t, a)
	first := discoveryEvent(cfg.Projects[0].Path)
	first.Project = cfg.Projects[0].ID
	if code, rows := discoveryRequest(b, first); code != 200 || len(rows) != 1 || rows[0].ID != first.Project {
		t.Fatal("duplicated a static project")
	}
	const count = 42
	for i := 1; i < count; i++ {
		dir := filepath.Join(root, fmt.Sprintf("workspace-%02d", i))
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		status, rows := discoveryRequest(b, discoveryEvent(dir))
		if status != 200 || len(rows) != i+1 || rows[0].ID != first.Project {
			t.Fatalf("lost project at %d", i)
		}
	}
	if code, rows := discoveryRequest(b, first); code != 200 || len(rows) != count {
		t.Fatal("full registry blocked an existing project")
	}
	a.Shutdown()
	b = openDiscovery(t, a)
	if projects := b.discovered.projects(b.cfg); len(projects) != count || projects[0].ID != first.Project || len(b.cfg.Projects) != 1 {
		t.Fatal("mixed roots changed on restart")
	}
}

func TestInstallerProjectCountExcludesEmptyRegistration(t *testing.T) {
	_, b, root := discoveryFixture(t, false)
	if n := installedProjectCount(b.cfg); n != 0 {
		t.Fatalf("an empty installation counted as %d projects", n)
	}
	for i, rel := range []string{"one/repo", "two/repo"} {
		if code, _ := discoveryRequest(b, discoveryEvent(filepath.Join(root, rel))); code != http.StatusOK {
			t.Fatalf("project registration failed: %d", code)
		}
		if n := installedProjectCount(b.cfg); n != i+1 {
			t.Fatalf("registered %d projects, reported %d", i+1, n)
		}
	}
}
