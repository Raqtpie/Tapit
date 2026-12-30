//go:build darwin || linux

package cc

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"tapit/protocol/message"
	"tapit/protocol/session"
)

func missingCheckoutRow(root, name string) desktopCatalogRow {
	row := catalogRecord(filepath.Join(root, ".claude", "worktrees", name))
	row.OriginCWD, row.WorktreePath = root, row.CWD
	return row
}

func TestDesktopReopenMissingCheckout(t *testing.T) {
	a, b, home := discoveryFixture(t, false)
	repo := filepath.Join(home, "one/repo")
	publisher := discoveryEvent(filepath.Join(home, "three"))
	reporter := desktopCatalogRow{ID: publisher.ID, CWD: publisher.Path}
	other := catalogRecord(testCheckout(t, repo, filepath.Join(repo, ".claude/worktrees/other")))
	old := missingCheckoutRow(repo, "gone")
	publisher.DesktopRows = []desktopCatalogRow{reporter, old, other}
	ids := catalogReport(t, b, publisher)
	project := ids[other.ID]
	if project == "" || ids[old.ID] != project || len(b.discovered.projects(b.cfg)) != 2 {
		t.Fatal("missing checkout didn't share its sibling's confirmed project")
	}
	publisher.Project = ids[reporter.ID]
	for _, row := range publisher.DesktopRows {
		publisher.Rows = append(publisher.Rows, session.Info{ID: row.ID, Project: ids[row.ID], Title: "Local example"})
	}
	if b.dispatch("/index", publisher) == nil {
		t.Fatal("catalog")
	}
	item := publisher.Rows[1]
	verifyLocked := func() {
		t.Helper()
		s, err := b.List(t.Context(), session.List{Agent: "cc", IncludeActivity: true})
		if err != nil || len(s.Sessions) != 3 || s.Sessions[1].ID != old.ID || s.Sessions[1].Project != project || s.Sessions[1].Activity != session.Unknown ||
			s.Sessions[1].CanRename || s.Sessions[1].CanArchive || s.Sessions[1].CanDelete {
			t.Fatal("wrong dormant snapshot", s, err)
		}
		if _, ok := b.desktopRoot(old.ID, project); ok || b.live(old.ID) != nil {
			t.Fatal("dormant row exposed a workspace")
		}
		if _, err := b.History(t.Context(), session.History{SessionID: old.ID}); err == nil || len(b.opening) != 0 {
			t.Fatal("passive read caused activation")
		}
		if err := b.Send(t.Context(), message.Send{SessionID: old.ID, Text: "fixture only"}); err == nil {
			t.Fatal("dormant send")
		}
	}
	verifyLocked()
	data, err := os.ReadFile(filepath.Join(a.root(), desktopHintsFile))
	if err != nil || bytes.Contains(data, []byte(repo)) || bytes.Contains(data, []byte(item.Title)) {
		t.Fatal("private hint data")
	}
	a.Shutdown()
	b = openDiscovery(t, a)
	verifyLocked()
	var opened []string
	navigate := func(_ context.Context, url string) error { opened = append(opened, url); return nil }
	nav := desktopNavigation{instance: func(context.Context) string { return "app" }, open: navigate}
	for range 2 {
		if b.wakeDesktop(t.Context(), old.ID, true, nav) == nil {
			t.Fatal("navigation became a live engine")
		}
	}
	if len(opened) != 1 || opened[0] != desktopSessionPrefix+old.ID {
		t.Fatal("unexpected navigation", opened)
	}
	active := event{ID: old.ID, Project: project, SID: uuid.NewString(), Self: &item, Path: repo}
	if b.dispatch("/poll", active) == nil || b.live(old.ID) != nil {
		t.Fatal("main directory became a fallback")
	}
	check := func(row desktopCatalogRow) {
		t.Helper()
		row.ID = old.ID
		active.Path, active.DesktopRows = row.CWD, []desktopCatalogRow{row}
		if b.dispatch("/desktop/projects", active) != nil || b.live(old.ID) != nil {
			t.Fatal("unverified recovery", row)
		}
	}
	check(old)
	check(catalogRecord(repo))
	check(catalogRecord(testCheckout(t, filepath.Join(home, "two/repo"), filepath.Join(home, "elsewhere"))))

	// Desktop allocates a different directory, with the same session ID.
	restored := missingCheckoutRow(repo, "fresh")
	restored.ID = old.ID
	testCheckout(t, repo, restored.CWD)
	publisher.DesktopRows[1] = restored
	if catalogReport(t, b, publisher)[old.ID] != project || b.dispatch("/index", publisher) == nil {
		t.Fatal("sibling dropped the row")
	}
	active.Path, active.DesktopRows = restored.CWD, []desktopCatalogRow{restored}
	if b.dispatch("/poll", active) == nil || b.live(old.ID) != nil {
		t.Fatal("sibling bound another engine")
	}
	if catalogReport(t, b, active)[old.ID] != project || b.live(old.ID) != nil || b.dispatch("/poll", active) == nil || b.live(old.ID) == nil {
		t.Fatal("restored Mod did not activate")
	}
	if got, ok := b.desktopRoot(old.ID, project); !ok || got != restored.CWD || len(b.opening) != 0 {
		t.Fatal("wrong live workspace")
	}
	publisher.DesktopRows[1] = old
	if _, ok := catalogReport(t, b, publisher)[old.ID]; ok || b.live(old.ID) == nil {
		t.Fatal("stale catalog replaced live checkout")
	}
	if err := os.Rename(restored.CWD, restored.CWD+"-old"); err != nil {
		t.Fatal(err)
	}
	testCheckout(t, repo, restored.CWD)
	if b.live(old.ID) != nil || b.dispatch("/desktop/projects", active) != nil {
		t.Fatal("a replacement directory inherited a binding")
	}
}

func TestDesktopReopenAfterCleanupWhileConnected(t *testing.T) {
	_, b, home := discoveryFixture(t, false)
	repo := filepath.Join(home, "one/repo")
	publisher := discoveryEvent(repo)
	child := missingCheckoutRow(repo, "original")
	testCheckout(t, repo, child.CWD)
	publisher.DesktopRows = []desktopCatalogRow{{ID: publisher.ID, CWD: repo}, child}
	p := catalogReport(t, b, publisher)[child.ID]
	info := session.Info{ID: child.ID, Project: p}
	v := event{ID: child.ID, Project: p, Self: &info, Path: child.CWD, SID: uuid.NewString(), DesktopRows: []desktopCatalogRow{child}}
	if p == "" || catalogReport(t, b, v)[child.ID] != p || b.dispatch("/poll", v) == nil || b.live(child.ID) == nil {
		t.Fatal("no initial binding")
	}
	if err := os.Rename(child.CWD, child.CWD+"-removed"); err != nil {
		t.Fatal(err)
	}
	b.engines[child.ID].seen = time.Now().Add(-2 * engineTTL)
	if catalogReport(t, b, publisher)[child.ID] != p || b.live(child.ID) != nil || !b.discovered.checkouts[child.ID].awaiting {
		t.Fatal("closed worktree should become a navigation hint")
	}
	if root, ok := b.desktopRoot(child.ID, p); ok || root != "" {
		t.Fatal("used main tree after cleanup")
	}
	publisher.Project = p
	publisher.Rows = []session.Info{{ID: publisher.ID, Project: p}, info}
	if b.dispatch("/index", publisher) == nil || b.index[child.ID].Project != p {
		t.Fatal("missing session")
	}
	publisher.Rows = publisher.Rows[:1]
	if b.dispatch("/index", publisher) == nil || b.index[child.ID].ID != "" || b.desktopCheckout(child.ID) {
		t.Fatal("forgotten session survived a complete index")
	}
}

func TestDesktopReopenRequiresNativeMissingCheckout(t *testing.T) {
	_, b, home := discoveryFixture(t, false)
	repo := filepath.Join(home, "one/repo")
	publisher := discoveryEvent(repo)
	self := desktopCatalogRow{ID: publisher.ID, CWD: repo}
	valid := missingCheckoutRow(repo, "missing")
	existing := missingCheckoutRow(repo, "not-a-checkout")
	for _, dir := range []string{existing.CWD, filepath.Join(repo, ".git"), filepath.Join(home, "two/repo/.git")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	link := missingCheckoutRow(repo, "broken-link")
	if err := os.Symlink(filepath.Join(home, "absent"), link.CWD); err != nil {
		t.Fatal(err)
	}
	archived := missingCheckoutRow(repo, "archive")
	remote := missingCheckoutRow(repo, "remote")
	duplicate := missingCheckoutRow(repo, "duplicate")
	archived.Archived, remote.Remote = true, true
	foreign := missingCheckoutRow(filepath.Join(home, "two/repo"), "unknown")
	mismatch := missingCheckoutRow(repo, "mismatch")
	noOrigin := missingCheckoutRow(repo, "no-origin")
	unmarked := missingCheckoutRow(repo, "unmarked")
	mismatch.WorktreePath, noOrigin.OriginCWD, unmarked.WorktreePath = valid.CWD, "", ""
	publisher.DesktopRows = []desktopCatalogRow{
		self, valid, existing, link, archived, remote, duplicate, duplicate, foreign,
		mismatch, noOrigin, unmarked, missingCheckoutRow(repo, "nested/child"),
	}
	ids := catalogReport(t, b, publisher)
	if len(ids) != 2 || ids[valid.ID] == "" || ids[valid.ID] != ids[self.ID] || len(b.discovered.projects(b.cfg)) != 1 {
		t.Fatal("invalid or foreign row", ids)
	}
	data, _ := json.Marshal(ids)
	if bytes.Contains(data, []byte(home)) {
		t.Fatal("local paths escaped")
	}
}
