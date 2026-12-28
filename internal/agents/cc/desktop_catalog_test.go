//go:build darwin || linux

package cc

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"tapit/protocol/session"
)

func testCheckout(t *testing.T, root, path string) string {
	t.Helper()
	admin := filepath.Join(root, ".git/worktrees", filepath.Base(path))
	for _, dir := range []string{path, admin} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(path, ".git")
	for name, line := range map[string]string{file: "gitdir: " + admin, filepath.Join(admin, "gitdir"): file} {
		if err := os.WriteFile(name, []byte(line+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func catalogRecord(path string) desktopCatalogRow {
	return desktopCatalogRow{ID: "local_" + uuid.NewString(), CWD: path}
}

func catalogReport(t *testing.T, b *bridge, v event) map[string]string {
	t.Helper()
	reply, ok := b.dispatch("/desktop/projects", v).(map[string]any)
	if !ok {
		t.Fatal("rejected local reporter")
	}
	return reply["bindings"].(map[string]string)
}

func TestDesktopDiscoverySidebarAndCheckout(t *testing.T) {
	a, b, root := discoveryFixture(t, false)
	parent := discoveryEvent(filepath.Join(root, "three"))
	base := filepath.Join(root, "one/repo")
	external := testCheckout(t, base, filepath.Join(root, "external/linked"))
	nested := testCheckout(t, base, filepath.Join(base, ".claude/worktrees/nested"))
	self := desktopCatalogRow{ID: parent.ID, CWD: parent.Path}
	peer := catalogRecord(external) // Older Desktop reports just cwd.
	child := catalogRecord(nested)
	child.OriginCWD, child.WorktreePath = external, nested
	another := catalogRecord(nested)
	sibling := catalogRecord(filepath.Join(root, "two/repo"))
	parent.DesktopRows = []desktopCatalogRow{self, peer, child, another, sibling}
	ids := catalogReport(t, b, parent)
	p := ids[peer.ID]
	if p == "" || ids[child.ID] != p || ids[another.ID] != p || ids[sibling.ID] == p || len(ids) != 5 {
		t.Fatalf("unexpected sidebar associations: %v", ids)
	}
	if owner, found := b.project(p); !found || owner.Path != base || len(b.discovered.projects(b.cfg)) != 3 {
		t.Fatal("wrong repository or a worktree became a separate target")
	}
	parent.Project = ids[parent.ID]
	for _, row := range parent.DesktopRows {
		parent.Rows = append(parent.Rows, session.Info{ID: row.ID, Project: ids[row.ID], Title: "Synthetic"})
	}
	parent.Self = &parent.Rows[0]
	if b.dispatch("/poll", parent) == nil || b.dispatch("/index", parent) == nil {
		t.Fatal("failed to publish catalog")
	}
	snapshot, err := b.List(t.Context(), session.List{Agent: "cc", IncludeActivity: true})
	raw, _ := json.Marshal(snapshot)
	if err != nil || len(snapshot.Sessions) != 5 || len(snapshot.Projects) != 3 || bytes.Contains(raw, []byte(root)) ||
		len(b.engines) != 1 || len(b.opening) != 0 || len(b.cfg.Projects) != 0 || b.boundProject(p) != nil {
		t.Fatal("discovery lost rows, opened a session, or granted access", string(raw), err)
	}
	if _, ok := b.desktopRoot(child.ID, p); ok {
		t.Fatal("a sibling report disclosed the worktree")
	}
	active := event{ID: child.ID, Project: p, SID: uuid.NewString(), Path: nested, Self: &parent.Rows[2], DesktopRows: []desktopCatalogRow{child}}
	ensureRefresh := func() {
		t.Helper()
		result, ok := b.dispatch("/poll", active).(map[string]bool)
		if !ok || !result["refresh"] || b.live(active.ID) != nil {
			t.Fatal("accepted checkout without direct proof or failed to request refresh")
		}
	}
	ensureRefresh()
	if catalogReport(t, b, active)[child.ID] != p || b.dispatch("/poll", active) == nil {
		t.Fatal("could not bind the selected checkout")
	}
	if got, ok := b.desktopRoot(active.ID, p); !ok || got != nested || !b.desktopCheckout(active.ID) {
		t.Fatalf("diff would read the wrong workspace: %q", got)
	}
	if _, ok := b.desktopRoot(active.ID, ids[sibling.ID]); ok {
		t.Fatal("checkout leaked to another project")
	}
	swapped := active
	swapped.Path = base
	swapped.DesktopRows = []desktopCatalogRow{{ID: active.ID, CWD: base}}
	if b.dispatch("/desktop/projects", swapped) != nil {
		t.Fatal("reassigned a session to the main tree")
	}
	// The still-running Mod may poll before its next four-second self check.
	// The restarted daemon must not temporarily bind to the main working tree.
	a.Shutdown()
	b = openDiscovery(t, a)
	ensureRefresh()
	if _, ok := b.desktopRoot(child.ID, p); ok {
		t.Fatal("unverified checkout exposed main workspace")
	}
	if catalogReport(t, b, active)[child.ID] != p || b.dispatch("/poll", active) == nil || b.live(active.ID) == nil {
		t.Fatal("could not re-bind checkout after daemon restart")
	}
	if got, ok := b.desktopRoot(active.ID, p); !ok || got != nested {
		t.Fatal("wrong workspace after reconnect")
	}
	if err := os.Rename(nested, nested+"-old"); err != nil {
		t.Fatal(err)
	}
	testCheckout(t, base, nested)
	if b.live(active.ID) != nil || b.dispatch("/poll", active) != nil || b.dispatch("/desktop/projects", active) != nil {
		t.Fatal("accepted a replacement directory")
	}
	if _, ok := b.desktopRoot(active.ID, p); ok {
		t.Fatal("replacement fell back to the main tree")
	}
	for _, name := range []string{desktopProjectsFile, desktopHintsFile} {
		raw, err := os.ReadFile(filepath.Join(a.root(), name))
		if err != nil || bytes.Contains(raw, []byte(external)) || bytes.Contains(raw, []byte(nested)) ||
			bytes.Contains(raw, []byte(active.SID)) || bytes.Contains(raw, []byte("Synthetic")) {
			t.Fatal("stored a checkout path, engine ID, or title", name, err)
		}
	}
	a.Shutdown()
	b = openDiscovery(t, a)
	if len(b.index) != 5 || len(b.engines) != 0 || b.index[child.ID].Project != p {
		t.Fatal("cold launch lost the sidebar")
	}
	if _, ok := b.desktopRoot(child.ID, p); ok {
		t.Fatal("cold hint exposed a diff")
	}
}

func TestDesktopDiscoveryIsolatesInvalidSidebarRows(t *testing.T) {
	a, b, root := discoveryFixture(t, false)
	reporter := discoveryEvent(filepath.Join(root, "three"))
	base, foreign := filepath.Join(root, "one/repo"), filepath.Join(root, "two/repo")
	missing := filepath.Join(base, ".claude/worktrees/missing")
	bad := testCheckout(t, base, filepath.Join(root, "bad"))
	link := testCheckout(t, base, filepath.Join(root, "link"))
	good := testCheckout(t, base, filepath.Join(base, ".claude/worktrees/good"))
	spare := filepath.Join(root, ".claude/spares/other")
	for _, dir := range []string{missing, spare} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(base, ".git/worktrees/bad/gitdir"), []byte(good+"/.git\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(link, ".git")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(good, ".git"), filepath.Join(link, ".git")); err != nil {
		t.Fatal(err)
	}
	self := desktopCatalogRow{ID: reporter.ID, CWD: reporter.Path}
	archived, remote, origin, mismatch, duplicate := catalogRecord(foreign), catalogRecord(foreign), catalogRecord(good), catalogRecord(good), catalogRecord(foreign)
	archived.Archived, remote.Remote, origin.OriginCWD, mismatch.WorktreePath = true, true, foreign, base
	valid := catalogRecord(good)
	reporter.DesktopRows = []desktopCatalogRow{self, archived, remote, origin, mismatch, duplicate, duplicate,
		catalogRecord(missing), catalogRecord(spare), catalogRecord(bad), catalogRecord(link), catalogRecord(a.Home), catalogRecord(root),
		catalogRecord(root + "/../three"), catalogRecord("/"), catalogRecord("https://invalid"), {ID: "remote_" + uuid.NewString(), CWD: foreign}, valid}
	ids := catalogReport(t, b, reporter)
	if len(ids) != 2 || ids[self.ID] == "" || ids[valid.ID] == "" || len(b.discovered.projects(b.cfg)) != 2 {
		t.Fatalf("invalid entry escaped or suppressed valid siblings: %v", ids)
	}
	for _, first := range []desktopCatalogRow{remote, {ID: self.ID, CWD: foreign}, {ID: self.ID, CWD: self.CWD, Archived: true}} {
		reporter.DesktopRows = []desktopCatalogRow{first, catalogRecord(foreign)}
		if b.dispatch("/desktop/projects", reporter) != nil || len(b.discovered.projects(b.cfg)) != 2 {
			t.Fatal("unverified reporter added a project")
		}
	}
	_, limited, other := discoveryFixture(t, true)
	reporter = discoveryEvent(limited.cfg.Projects[0].Path)
	reporter.DesktopRows = []desktopCatalogRow{{ID: reporter.ID, CWD: reporter.Path}, catalogRecord(filepath.Join(other, "two/repo"))}
	if limited.dispatch("/desktop/projects", reporter) != nil || len(limited.discovered.projects(limited.cfg)) != 1 {
		t.Fatal("explicit-only registration became discovery")
	}
}

func engineRecord(t *testing.T, home string, v event) string {
	t.Helper()
	dir := filepath.Join(home, ".claude", "sessions")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, fmt.Sprintf("%d.json", v.peerPID))
	raw, _ := json.Marshal(map[string]any{"pid": v.peerPID, "hostSessionId": v.ID, "sessionId": v.SID, "cwd": v.Path})
	if err := os.WriteFile(name, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestDesktopEnteredCheckoutFromMain(t *testing.T) {
	_, b, home := discoveryFixture(t, false)
	repo := filepath.Join(home, "one/repo")
	row := catalogRecord(repo)
	row.OriginCWD = repo
	sibling := discoveryEvent(filepath.Join(home, "three"))
	sibling.DesktopRows = []desktopCatalogRow{{ID: sibling.ID, CWD: sibling.Path}, row}
	p := catalogReport(t, b, sibling)[row.ID]
	dir := testCheckout(t, repo, filepath.Join(repo, ".claude/worktrees/entered"))
	v := event{ID: row.ID, SID: uuid.NewString(), Path: dir, peerPID: 4242, Project: p,
		Self: &session.Info{ID: row.ID, Project: p}, DesktopRows: []desktopCatalogRow{row}}
	if b.dispatch("/desktop/projects", v) != nil {
		t.Fatal("accepted unverified checkout")
	}
	foreign := v
	foreign.Path = testCheckout(t, filepath.Join(home, "two/repo"), filepath.Join(home, "foreign"))
	engineRecord(t, home, foreign)
	if b.dispatch("/desktop/projects", foreign) != nil {
		t.Fatal("cross-repo binding")
	}
	engineRecord(t, home, v)
	if catalogReport(t, b, v)[row.ID] != p || b.dispatch("/poll", v) == nil || b.live(row.ID) == nil {
		t.Fatal("engine failed to bind")
	}
	if catalogReport(t, b, sibling)[row.ID] != p {
		t.Fatal("sibling lost the project")
	}
	if actual, ok := b.desktopRoot(row.ID, p); !ok || actual != dir {
		t.Fatal("wrong live checkout")
	}
	stale := v
	stale.Path = repo
	if reply, ok := b.dispatch("/poll", stale).(map[string]bool); !ok || !reply["refresh"] {
		t.Fatal("unexpected fallback to main tree")
	}
}

func TestDesktopDiscoveryResumedCheckout(t *testing.T) {
	for _, replace := range []string{"listed", "running"} {
		t.Run(replace, func(t *testing.T) {
			a, b, home := discoveryFixture(t, false)
			repo := filepath.Join(home, "one/repo")
			listed := testCheckout(t, repo, filepath.Join(repo, ".claude/worktrees/initial"))
			running := testCheckout(t, repo, filepath.Join(repo, ".claude/worktrees/resumed"))
			row := catalogRecord(listed)
			row.OriginCWD, row.WorktreePath = repo, listed
			peer := discoveryEvent(filepath.Join(home, "three"))
			peer.DesktopRows = []desktopCatalogRow{{ID: peer.ID, CWD: peer.Path}, row}
			project := catalogReport(t, b, peer)[row.ID]
			self := session.Info{ID: row.ID, Project: project}
			v := event{ID: row.ID, SID: uuid.NewString(), Project: project, Path: running, peerPID: 4222, Self: &self, DesktopRows: []desktopCatalogRow{row}}
			reject := func(v event) {
				t.Helper()
				if b.dispatch("/desktop/projects", v) != nil || b.live(row.ID) != nil {
					t.Fatal("unverified directory mismatch bound an engine")
				}
			}
			reject(v)
			for _, change := range []func(*event){
				func(w *event) { w.ID = peer.ID },
				func(w *event) { w.SID = uuid.NewString() },
				func(w *event) { w.Path = listed },
			} {
				wrong := v
				change(&wrong)
				engineRecord(t, home, wrong)
				reject(v)
			}
			for _, other := range []string{repo, filepath.Join(home, "three"), testCheckout(t, filepath.Join(home, "two/repo"), filepath.Join(home, "foreign"))} {
				wrong := v
				wrong.Path = other
				engineRecord(t, home, wrong)
				reject(wrong)
			}
			engineRecord(t, home, v)
			if catalogReport(t, b, v)[row.ID] != project || b.dispatch("/poll", v) == nil || b.live(v.ID) == nil {
				t.Fatal("resumed engine missing")
			}
			if catalogReport(t, b, peer)[row.ID] != project || catalogReport(t, b, v)[row.ID] != project {
				t.Fatal("sibling refresh lost the original project")
			}
			if path, ok := b.desktopRoot(v.ID, project); !ok || path != running {
				t.Fatal("workspace must follow the live engine")
			}
			for _, path := range []string{listed, repo, ""} {
				stale := v
				stale.Path = path
				if reply, ok := b.dispatch("/poll", stale).(map[string]bool); !ok || !reply["refresh"] {
					t.Fatal("accepted a heartbeat for another directory")
				}
			}
			restarted := v
			restarted.peerPID++
			engineRecord(t, home, restarted)
			if b.dispatch("/desktop/projects", restarted) != nil || b.dispatch("/poll", restarted) != nil {
				t.Fatal("replaced a live process")
			}
			old := b.engines[v.ID]
			old.seen = time.Now().Add(-2 * engineTTL)
			old.history = &historySlot{command: command{reply: make(chan event, 1)}, released: make(chan struct{})}
			if b.dispatch("/desktop/projects", restarted) != nil || b.engines[v.ID] != old {
				t.Fatal("replaced an in-flight read")
			}
			old.history = nil
			if catalogReport(t, b, restarted)[v.ID] != project || b.dispatch("/poll", restarted) == nil ||
				b.live(v.ID) == nil || b.live(v.ID) == old || b.dispatch("/poll", v) != nil {
				t.Fatal("process restart failed or accepted a late heartbeat")
			}
			v = restarted
			a.Shutdown()
			b = openDiscovery(t, a)
			if catalogReport(t, b, v)[row.ID] != project || b.dispatch("/poll", v) == nil || b.live(v.ID) == nil {
				t.Fatal("daemon restart lost the verified worktree")
			}
			path := map[string]string{"listed": listed, "running": running}[replace]
			if err := os.Rename(path, path+"-old"); err != nil {
				t.Fatal(err)
			}
			testCheckout(t, repo, path)
			if b.live(v.ID) != nil || b.dispatch("/poll", v) != nil || b.dispatch("/desktop/projects", v) != nil {
				t.Fatal("replaced checkout was accepted")
			}
			if _, ok := b.desktopRoot(v.ID, project); ok {
				t.Fatal("replaced checkout still exposed a workspace")
			}
		})
	}
}

// Run the assembled production Mod against the private Go listener using
// only synthetic Desktop tools. The fixture makes no external requests.
func TestDesktopDiscoveryModSidebar(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node is unavailable")
	}
	_, b, root := discoveryRegistration(t, false, true)
	self := catalogRecord(filepath.Join(root, "three"))
	first, second := filepath.Join(root, "Open"), filepath.Join(root, "Enterprise")
	linked := testCheckout(t, first, filepath.Join(root, "external/linked"))
	records := []desktopCatalogRow{self, catalogRecord(linked)}
	for _, g := range []struct {
		base, origin string
		count        int
	}{{first, linked, 2}, {second, second, 7}} {
		for i := 0; i < g.count; i++ {
			path := testCheckout(t, g.base, filepath.Join(g.base, ".claude/worktrees", fmt.Sprint(i)))
			r := catalogRecord(path)
			r.WorktreePath, r.OriginCWD = path, g.origin
			records = append(records, r)
		}
	}
	run := func(owner desktopCatalogRow, engineRoot string) {
		t.Helper()
		input, _ := json.Marshal(map[string]any{"socket": b.cfg.Socket, "self": owner, "rows": records, "sid": uuid.NewString(), "engineRoot": engineRoot})
		cmd := exec.CommandContext(t.Context(), node, "testdata/desktop_catalog.mjs")
		cmd.Env = []string{"HOME=" + root, "PATH=/usr/bin:/bin"}
		cmd.Stdin = bytes.NewReader(input)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		if engineRoot != owner.CWD {
			ready, err := bufio.NewReader(stdout).ReadString('\n')
			if err != nil || ready != "ready\n" {
				t.Errorf("Mod fixture did not become ready: %v", err)
			} else {
				page, err := b.History(t.Context(), session.History{SessionID: owner.ID})
				if err != nil || page.SessionID != owner.ID || len(page.Entries) != 2 ||
					page.Entries[0].Text != "resumed question" || page.Entries[1].Text != "resumed answer" {
					t.Errorf("missing resumed history: %+v (%v)", page, err)
				}
			}
		}
		if err := cmd.Wait(); err != nil {
			t.Fatalf("Mod fixture failed: %s (%v)", strings.TrimSpace(stderr.String()), err)
		}
	}
	run(self, self.CWD)
	snapshot, err := b.List(t.Context(), session.List{Agent: "cc", IncludeActivity: true, IncludeStartModels: true})
	if err != nil || len(snapshot.Projects) != 4 || len(snapshot.Sessions) != 11 {
		t.Fatalf("bad project or row count: %+v, %v", snapshot, err)
	}
	for _, p := range snapshot.Projects {
		if p.ID == session.GeneralProject && (!p.CanCreate || !offered(p.StartModels, "sonnet", "medium")) {
			t.Fatalf("ordinary destination did not inherit the live cross-project offer: %+v", p)
		}
		count := 0
		for _, v := range snapshot.Sessions {
			if v.Project == p.ID {
				count++
			}
		}
		if count != map[string]int{"three": 1, "Open": 3, "Enterprise": 7}[p.Name] {
			t.Fatalf("bad checkout grouping: %s %d", p.Name, count)
		}
	}
	b.mu.Lock()
	if len(b.engines) != 1 || b.live(self.ID) == nil || len(b.opening) != 0 {
		b.mu.Unlock()
		t.Fatal("listing woke a sibling or failed to bind its reporter")
	}
	b.mu.Unlock()
	run(records[2], records[2].CWD)
	wantEngines := 2
	if runtime.GOOS == "darwin" { // The real socket supplies LOCAL_PEERPID.
		wantEngines++
		resumed := testCheckout(t, second, filepath.Join(second, ".claude/worktrees/resumed"))
		run(records[4], resumed)
		b.mu.Lock()
		got, ok := b.desktopRoot(records[4].ID, b.index[records[4].ID].Project)
		b.mu.Unlock()
		if !ok || got != resumed {
			t.Fatal("Mod did not bind the live worktree")
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	got, ok := b.desktopRoot(records[2].ID, b.index[records[2].ID].Project)
	if !ok || got != records[2].CWD || len(b.index) != 11 || len(b.engines) != wantEngines {
		t.Fatalf("worktree launch lost the sidebar or workspace %v", ok)
	}
}

func TestDesktopDiscoveryCheckoutDoesNotBorrowProjectGrant(t *testing.T) {
	a, b, root := discoveryFixture(t, true)
	cfg := b.cfg
	a.Shutdown()
	main := cfg.Projects[0]
	cfg.DiscoverProjects = true
	cfg.WriteRoot = main.Path
	if err := save(filepath.Join(a.root(), "enabled"), cfg); err != nil {
		t.Fatal(err)
	}
	b = openDiscovery(t, a)
	co := testCheckout(t, main.Path, filepath.Join(root, "external/checkout"))
	for _, path := range []string{main.Path, co} {
		v := discoveryEvent(path)
		v.DesktopRows = []desktopCatalogRow{{ID: v.ID, CWD: path}}
		if catalogReport(t, b, v)[v.ID] != main.ID {
			t.Fatal("checkout lost its named project")
		}
		v.Project = main.ID
		v.Self = &session.Info{ID: v.ID, Project: main.ID}
		v.Turn = &turn{TID: "turn", State: "running"}
		if b.dispatch("/poll", v) == nil || b.live(v.ID) == nil {
			t.Fatal("engine did not bind")
		}
		v.Path = filepath.Join(main.Path, "sample.txt")
		v.TID, v.Call, v.Content, v.HostManaged = "turn", "write", "sample", true
		if granted := b.challenge(v) != nil; granted != (path == main.Path) {
			t.Fatal("main-tree Write scope applied to the wrong workspace")
		}
	}
}
