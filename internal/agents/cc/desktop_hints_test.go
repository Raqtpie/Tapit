//go:build darwin

package cc

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"tapit/protocol/session"
	"testing"
)

func coldDesktop(t *testing.T) (*Adapter, *bridge, event, settings) {
	t.Helper()
	a, b, v := isolatedScope(t, func(a *Adapter) { a.Session = ""; a.Redact = false })
	cfg := b.cfg
	a.Shutdown()
	cfg.Projects[0].Registered = true
	cfg.Projects[0].Installed = true
	if err := save(filepath.Join(a.root(), "enabled"), cfg); err != nil {
		t.Fatal(err)
	}
	b = reopenHints(t, a)
	v.Rows = []session.Info{*v.Self, {ID: otherID, Project: v.Project, Title: "Private B"}, {ID: "cli_6268613f-82ff-4288-b1c9-2104fcbd0246", Project: v.Project, Title: "ignore"}, {ID: "local_00000000-0000-0000-0000-000000000000", Project: "other"}}
	if b.handle("/poll", v) == nil || b.dispatch("/index", v) == nil {
		t.Fatal("catalog not accepted")
	}
	return a, b, v, cfg
}

func reopenHints(t *testing.T, a *Adapter) *bridge {
	t.Helper()
	r, err := a.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return r.(*bridge)
}

func TestDesktopHintsDoNotGrantAccess(t *testing.T) {
	a, b, v, _ := coldDesktop(t)
	path := filepath.Join(a.root(), desktopHintsFile)
	raw, err := os.ReadFile(path)
	if err != nil || bytes.Contains(raw, []byte("private title")) || bytes.Contains(raw, []byte("Private B")) || bytes.Contains(raw, []byte("cli_")) || bytes.Contains(raw, []byte("other")) || bytes.Contains(raw, []byte(b.cfg.Projects[0].Path)) {
		t.Fatal("private or foreign metadata persisted", err)
	}
	a.Shutdown()
	b = reopenHints(t, a)
	b.signalIndex()
	rows, err := b.List(t.Context(), session.List{Agent: "cc", IncludeActivity: true, IncludeStartModels: true})
	if err != nil || len(rows.Sessions) != 2 || rows.Sessions[0].ID != chatID || rows.Sessions[1].ID != otherID || rows.Sessions[0].Title == "private title" || rows.Sessions[0].Activity != session.Unknown || rows.Projects[0].CanCreate || b.host() != "" || len(b.engines) != 0 {
		t.Fatal("cached row became active", rows, err)
	}
	if _, err := b.History(t.Context(), session.History{SessionID: chatID}); err == nil {
		t.Fatal("cold read without a live Mod")
	}
	if _, err := b.Read(t.Context(), session.Read{SessionID: otherID}); err == nil {
		t.Fatal("cold card without a live Mod")
	}
	if b.wake(context.Background(), otherID, false) == nil || len(b.opening) > 0 {
		t.Fatal("passive read opened a session")
	}
	if b.handle("/poll", v) == nil || b.live(chatID) == nil || b.host() != chatID {
		t.Fatal("original ID unavailable after poll")
	}
	v.Rows = v.Rows[:1]
	if b.dispatch("/index", v) == nil {
		t.Fatal("fresh catalog rejected")
	}
	if _, ok := b.index[otherID]; ok {
		t.Fatal("removed row retained")
	}
	a.Shutdown()
	b = reopenHints(t, a)
	if len(b.index) != 1 || b.index[chatID].Project != v.Project {
		t.Fatal("authoritative refresh lost")
	}
	a.Shutdown()
	if err := os.Remove(filepath.Join(a.root(), "enabled")); err != nil {
		t.Fatal(err)
	}
	if err := removePending(a.root()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("disconnect retained hints")
	}
}
func TestDesktopHintsRecheckScope(t *testing.T) {
	for _, which := range []string{"replaced", "link", "changed-install", "project-removed", "untrusted", "corrupt", "live-change"} {
		t.Run(which, func(t *testing.T) {
			a, _, v, cfg := coldDesktop(t)
			a.Shutdown()
			p := filepath.Join(a.root(), desktopHintsFile)
			var err error
			switch which {
			case "changed-install":
				cfg.Socket = filepath.Join(a.root(), "another.sock")
				err = save(filepath.Join(a.root(), "enabled"), cfg)
			case "project-removed":
				cfg.Projects[0].ID = "different"
				err = save(filepath.Join(a.root(), "enabled"), cfg)
			case "untrusted":
				err = os.Chmod(p, 0644)
			case "link":
				if err = os.Rename(p, p+".saved"); err == nil {
					err = os.Symlink(p+".saved", p)
				}
			case "corrupt":
				err = os.WriteFile(p, []byte("not an index"), 0600)
			case "replaced", "live-change":
				var active *bridge
				if which == "live-change" {
					active = reopenHints(t, a)
				}
				dir := cfg.Projects[0].Path
				old, err := os.MkdirTemp(filepath.Dir(dir), "previous-")
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { os.RemoveAll(old) })
				if err = os.Rename(dir, filepath.Join(old, "was")); err != nil {
					t.Fatal(err)
				}
				if err = os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
				if active != nil {
					if active.hintAllowed(chatID, v.Project) || active.handle("/poll", v) != nil {
						t.Fatal("resumed replacement directory")
					}
					a.Shutdown()
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			b := reopenHints(t, a)
			if len(b.index) > 0 || len(b.dormant) > 0 {
				t.Fatal("trusted stale hints")
			}
		})
	}
}

func TestDesktopCreationPreflight(t *testing.T) {
	_, b, v := isolated(t)
	v = initialReport(v, "claude-opus-5-5", "high", "sonnet", "haiku")
	targets := []string{v.Project, "never-authorized"}
	v.CreateTargets = &targets
	b.handle("/poll", v)
	q := session.List{Agent: "cc", Project: v.Project, IncludeStartModels: true}
	initial, err := b.List(t.Context(), q)
	if err != nil || !initial.Projects[0].CanCreate || len(initial.Projects[0].StartModels) == 0 {
		t.Fatal("allowed target missing")
	}
	if b.engines[v.ID].creates("never-authorized") {
		t.Fatal("unknown project accepted")
	}
	targets = []string{}
	b.handle("/poll", v)
	after, err := b.List(t.Context(), q)
	if err != nil || after.Projects[0].CanCreate || len(after.Projects[0].StartModels) != 0 {
		t.Fatal("unavailable target still advertised")
	}
	for _, m := range []string{"", "sonnet"} {
		if _, err := b.Start(t.Context(), session.Start{Agent: "cc", Project: v.Project, Model: m, Text: "mock"}); err == nil {
			t.Fatal("stale creation offer reused")
		}
	}
}
