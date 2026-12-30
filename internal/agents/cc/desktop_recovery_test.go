//go:build darwin

package cc

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"tapit/internal/agents"
	"tapit/protocol/session"
)

// Local files and a fake clock only. Never ask LaunchServices about real
// desktop applications or issue a real deep link from these tests.
func recoveryFixture(t *testing.T) (*bridge, event) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := settings{Socket: filepath.Join(root, "cc", "fixture.sock"), Create: true, UserPlugin: true, Entry: chatID, Projects: []project{
		{ID: "source", Path: filepath.Join(root, "管理 + % & ? #"), Installed: true, Registered: true},
		{ID: "target", Path: filepath.Join(root, "empty")},
	}}
	for _, dir := range []string{filepath.Dir(cfg.Socket), cfg.Projects[0].Path, cfg.Projects[1].Path} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := save(filepath.Join(filepath.Dir(cfg.Socket), "enabled"), cfg); err != nil {
		t.Fatal(err)
	}
	b := &bridge{cfg: cfg, engines: map[string]*engine{}, index: map[string]session.Info{}, dormant: map[string]string{}, opening: map[string]time.Time{}}
	self := session.Info{ID: chatID, Project: "source"}
	other := session.Info{ID: otherID, Project: "target"}
	b.insert(self)
	b.insert(other)
	b.storeDesktopHints([]session.Info{other, self})
	if len(b.lastHints) == 0 {
		t.Fatal("fixture index unavailable")
	}
	targets := []string{"target"}
	e := event{ID: chatID, Project: "source", Self: &self, SID: "sample", CreateTargets: &targets}
	return b, e
}

func TestDesktopRecoveryInstanceFormats(t *testing.T) {
	for _, s := range []string{`ASN:0x0-0x35035-"Claude":`, "ASN:0x0-0x12ab:", "ASN:0x0:0xCC:"} {
		if !desktopASN.MatchString(s) {
			t.Fatal(s)
		}
	}
	for _, s := range []string{"", "not running", "ASN:0x0-0x450:\nASN:0x0-0x350:", "ASN:0x0-0x350: ASN:0x0-0x450:"} {
		if desktopASN.MatchString(s) {
			t.Fatal(s)
		}
	}
}

func TestDesktopRecoveryColdListAndReadback(t *testing.T) {
	b, e := recoveryFixture(t)
	q := session.List{Agent: "cc", Project: "target", IncludeStartModels: true}
	list := func() session.Project {
		s, err := b.List(t.Context(), q)
		if err != nil || len(s.Projects) != 1 {
			t.Fatal(err, s)
		}
		return s.Projects[0]
	}
	if p := list(); p.CanCreate || p.CanPrepare {
		t.Fatal("legacy projection")
	}
	q.IncludeStartRecovery = true
	if p := list(); p.CanCreate || !p.CanPrepare || len(p.StartModels) > 0 || len(b.opening) != 0 {
		t.Fatal("passive list navigated or granted access")
	}
	if _, err := b.Start(t.Context(), session.Start{Agent: "cc", Project: q.Project, Text: "not ready"}); err == nil || len(b.opening) != 0 {
		t.Fatal("cold row could dispatch")
	}
	e.Models = []session.Model{{ID: "claude-opus-5-5", Efforts: []string{"high"}}}
	e.StartModels = e.Models
	e.ModelState = &modelReport{Model: "claude-opus-5-5", Effort: "high", StartProjects: []string{q.Project}}
	if b.handle("/poll", e) == nil {
		t.Fatal("poll")
	}
	if p := list(); !p.CanCreate || p.CanPrepare || len(p.StartModels) != 1 {
		t.Fatal("missing live offer", p)
	}
	*e.CreateTargets = nil
	e.CreationNotes = map[string]string{"target": "rule_ask"}
	b.handle("/poll", e)
	if p := list(); p.CanCreate || p.CanPrepare || len(p.StartModels) > 0 {
		t.Fatal("revoked selection remained")
	}
}

func TestDesktopRecoveryOneNavigationPerIntent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, _ := recoveryFixture(t)
		links := make(chan string, 4)
		nav := desktopNavigation{instance: func(context.Context) string { return "app" }, open: func(_ context.Context, link string) error { links <- link; return nil }}
		ctx, cancel := context.WithCancel(t.Context())
		var wg sync.WaitGroup
		for range 16 {
			wg.Go(func() {
				if err := b.prepareWith(ctx, "target", nav); err != nil {
					t.Error("concurrent draft refused")
				}
			})
		}
		wg.Wait()
		cancel() // Returning from the authenticated RPC must not cancel the wake.
		synctest.Wait()
		direct := "claude://claude.ai/epitaxy/" + chatID
		if len(links) != 1 || <-links != direct {
			t.Fatal("unexpected first link", links)
		}
		time.Sleep(4 * time.Second)
		synctest.Wait()
		if len(links) != 1 {
			t.Fatal("expected blank Code surface", links)
		}
		if <-links != "claude://code/new" {
			t.Fatal("must not supply a folder, prompt or other parameter")
		}
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if len(links) != 1 || <-links != direct || len(b.engines) != 0 || b.recovery.flight != nil {
			t.Fatal("wrong fallback or synthetic engine", links)
		}
		if b.prepareWith(t.Context(), "target", nav) == nil {
			t.Fatal("ignored wake cooldown")
		}
	})
}

func TestDesktopRecoveryStopsBeforeFallback(t *testing.T) {
	for _, scenario := range []string{"offline", "same-app-restarted", "manual-wake", "shut-down", "disconnect", "replace-source", "replace-target", "denied", "bound", "other-active", "new-registration"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b, e := recoveryFixture(t)
				app, n := "A", 0
				if scenario == "offline" {
					app = ""
				}
				nav := desktopNavigation{instance: func(context.Context) string { b.mu.Lock(); defer b.mu.Unlock(); return app }, open: func(context.Context, string) error { b.mu.Lock(); defer b.mu.Unlock(); n++; return nil }}
				err := b.prepareWith(t.Context(), "target", nav)
				if scenario == "offline" {
					if err != agents.ErrDesktopOffline {
						t.Fatal("no offline receipt", err)
					}
				} else if err != nil {
					t.Fatal("not accepted", err)
				}
				synctest.Wait()
				if scenario == "offline" {
					if n != 0 {
						t.Fatal("started an absent app")
					}
					return
				}
				if n != 1 {
					t.Fatal("no first navigation", n)
				}
				b.mu.Lock()
				switch scenario {
				case "same-app-restarted":
					app = "B"
				case "manual-wake":
					b.opening[otherID] = time.Now()
				case "shut-down":
					b.stopped = true
					b.stopDesktopRecovery()
				case "disconnect":
					if err := os.Remove(filepath.Join(filepath.Dir(b.cfg.Socket), "enabled")); err != nil {
						t.Fatal(err)
					}
				case "new-registration":
					cfg := b.cfg
					cfg.Socket = filepath.Join(filepath.Dir(cfg.Socket), "different.sock")
					if err := save(filepath.Join(filepath.Dir(cfg.Socket), "enabled"), cfg); err != nil {
						t.Fatal(err)
					}
				case "replace-source", "replace-target":
					p := b.cfg.Projects[0].Path
					if scenario == "replace-target" {
						p = b.cfg.Projects[1].Path
					}
					if err := os.Rename(p, p+"-old"); err != nil {
						t.Fatal(err)
					}
					if err := os.Mkdir(p, 0700); err != nil {
						t.Fatal(err)
					}
				case "denied", "bound", "other-active":
					if scenario == "denied" {
						*e.CreateTargets = nil
						e.CreationNotes = map[string]string{"target": "denied"}
					}
					if scenario == "other-active" {
						e.ID, e.Project = otherID, "target"
						e.Self = &session.Info{ID: e.ID, Project: e.Project}
					}
					if b.handle("/poll", e) == nil {
						t.Fatal("failed to simulate binding")
					}
				}
				b.mu.Unlock()
				time.Sleep(25 * time.Second)
				synctest.Wait()
				if n != 1 || b.recovery.flight != nil {
					t.Fatal("reopened a stale or blocked session", n)
				}
			})
		})
	}
}

func TestDesktopRecoveryNarrowSources(t *testing.T) {
	for _, scenario := range []string{"manual", "rejected-index", "only-index", "no-entry", "wrong-entry", "cli", "scope", "not-installed", "no-opt-in", "cancelled", "no-registered-projects"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b, _ := recoveryFixture(t)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				projectID, expected := "target", ""
				switch scenario {
				case "manual":
					if err := os.Remove(filepath.Join(filepath.Dir(b.cfg.Socket), desktopHintsFile)); err != nil {
						t.Fatal(err)
					}
					b.lastHints = nil
					expected = chatID
				case "rejected-index":
					b.lastHints = nil
				case "only-index":
					b.cfg.Entry = ""
					expected = otherID
				case "no-entry":
					b.cfg.Entry = ""
					b.lastHints = nil
				case "wrong-entry":
					b.cfg.Entry = otherID
				case "cli":
					projectID = cliProjectPrefix + projectID
				case "scope":
					projectID = "unregistered"
				case "not-installed":
					b.cfg.Projects[0].Installed = false
				case "no-opt-in":
					b.cfg.Create = false
				case "cancelled":
					cancel()
				case "no-registered-projects":
					b.cfg.Registration = &project{Registered: true, Installed: true}
					b.cfg.DiscoverProjects = true
					for _, p := range b.cfg.Projects {
						b.discovered.rows = append(b.discovered.rows, discoveredProject{ID: p.ID, Path: p.Path, Identity: hintIdentity(p)})
					}
					b.cfg.Projects = nil
					b.cfg.Entry = ""
					expected = otherID
				}
				var links []string
				nav := desktopNavigation{instance: func(context.Context) string { return "app" }, open: func(_ context.Context, link string) error { links = append(links, link); return nil }}
				ok := b.prepareWith(ctx, projectID, nav) == nil
				synctest.Wait()
				b.mu.Lock()
				b.stopDesktopRecovery()
				b.mu.Unlock()
				synctest.Wait()
				if expected == "" {
					if ok || len(links) != 0 {
						t.Fatal("unguarded navigation", links)
					}
					return
				}
				if !ok || len(links) != 1 || links[0] != "claude://claude.ai/epitaxy/"+expected {
					t.Fatal("wrong recovered session", links)
				}
			})
		})
	}
}
