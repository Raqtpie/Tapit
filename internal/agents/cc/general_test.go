//go:build !windows

package cc

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"tapit/internal/release"
	"tapit/protocol/session"
)

func TestGeneralDirScope(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a, b, v := isolatedScope(t, func(a *Adapter) {
		a.GeneralDir = t.TempDir()
		a.Projects, a.WriteRoot, a.NativeCreate = nil, "", false
	})
	page, err := b.List(t.Context(), session.List{Agent: "cc"})
	want := session.Project{ID: session.GeneralProject, Name: "普通对话"}
	if err != nil || len(page.Projects) != 1 || !reflect.DeepEqual(page.Projects[0], want) || len(page.Sessions) != 1 || v.Project != want.ID {
		t.Fatal("expected just the selected general directory without creation", err, page)
	}
	if _, err = b.Start(t.Context(), session.Start{Agent: "cc", Project: want.ID, Text: "x"}); err == nil {
		t.Fatal("general directory enabled creation implicitly")
	}
	valid := a.GeneralDir
	a.WriteRoot = valid
	if _, err = a.prepare(); err == nil {
		t.Fatal("general directory acquired write approvals")
	}
	a.WriteRoot = ""
	alias := filepath.Join(t.TempDir(), "alias")
	if err = os.Symlink(valid, alias); err != nil {
		t.Fatal(err)
	}
	a.GeneralDir = alias
	cfg, err := a.prepare()
	if err != nil || cfg.Projects[0].Path != b.cfg.Projects[0].Path {
		t.Fatal("did not resolve explicit directory", err)
	}
	a.Projects = []string{valid}
	if _, err = a.prepare(); err == nil {
		t.Fatal("allowed --project and --general-dir to share one real directory")
	}
	a.Projects = nil
	parent := a.Home
	a.Home = filepath.Join(parent, "data")
	child := filepath.Join(a.Home, "child")
	if err = os.MkdirAll(child, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "file")
	if err = os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"", "/", ".", "relative", os.Getenv("HOME"), parent, a.Home, child, file, filepath.Join(valid, "missing")} {
		a.GeneralDir = p
		if _, err = a.prepare(); err == nil {
			t.Errorf("accepted invalid general directory %q", p)
		}
	}
}

func TestGeneralOnlyFirstTitle(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	_, b, seed := isolatedScope(t, func(a *Adapter) {
		a.GeneralDir = t.TempDir()
		a.Projects, a.WriteRoot, a.Redact = nil, "", false
	})
	info, err := startGeneral(t, b, seed, session.Info{ID: otherID, Project: session.GeneralProject, Title: "Claude Code"})
	if err != nil || !info.Created || info.Title != "新会话" {
		t.Fatal("missing initial title", err, info)
	}
}

func TestGeneralPluginRegistrationAndVersion(t *testing.T) {
	user := t.TempDir()
	t.Setenv("HOME", user)
	t.Setenv("PATH", "")
	a, b, seed := isolatedScope(t, func(a *Adapter) { a.GeneralDir = t.TempDir() })
	cfg := b.cfg
	cfg.Projects = append([]project(nil), cfg.Projects...)
	if len(cfg.Projects) != 2 || seed.Project == session.GeneralProject || cfg.Projects[1].ID != session.GeneralProject {
		t.Fatal("general target displaced first project")
	}
	for i := range cfg.Projects {
		p := &cfg.Projects[i]
		p.Registered, p.Installed = true, true
		src := filepath.Join(a.root(), p.Market)
		if err := stage(src, cfg, *p); err != nil {
			t.Fatal(err)
		}
		mod := filepath.Join(src, "tapit-cc")
		raw, err := os.ReadFile(filepath.Join(mod, "hooks", "register.js"))
		if err != nil || !strings.Contains(string(raw), "\"local\":\""+p.ID+"\"") || strings.Contains(string(raw), chatID) {
			t.Fatal("wrong local plugin binding", err)
		}
		cache := filepath.Join(user, ".claude", "plugins", "cache", p.Market, "tapit-cc", release.CC)
		if err := os.CopyFS(cache, os.DirFS(mod)); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"install.json", "enabled"} {
		if err := save(filepath.Join(a.root(), name), cfg); err != nil {
			t.Fatal(err)
		}
	}
	for _, upgrade := range []bool{false, true} {
		v, n, err := a.Plugin(t.Context(), upgrade)
		if err != nil || v != release.CC || n != 2 {
			t.Fatal("expected two current synthetic installations", v, n, err)
		}
	}
}

// Deliver a synthetic poll and acknowledgement without invoking Desktop.
func startGeneral(t *testing.T, b *bridge, seed event, reply session.Info) (session.Info, error) {
	t.Helper()
	q := session.Start{Agent: "cc", Project: session.GeneralProject, Text: "新会话"}
	type result struct {
		info session.Info
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		info, err := b.Start(t.Context(), q)
		ch <- result{info, err}
	}()
	for i := 0; i < 500; i++ {
		b.mu.Lock()
		cmd, ok := b.handle("/poll", seed).(command)
		if ok {
			seed.Key, seed.OK, seed.Created = cmd.Key, true, &reply
			ack := b.handle("/ack", seed)
			b.mu.Unlock()
			if ack == nil || cmd.Op != "create" || cmd.Project != q.Project || cmd.Text != q.Text {
				t.Fatal("unexpected creation command")
			}
			r := <-ch
			return r.info, r.err
		}
		b.mu.Unlock()
		time.Sleep(time.Millisecond)
	}
	t.Fatal("no creation command")
	return session.Info{}, errInactive
}

func TestGeneralCreateAndRefresh(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a, b, seed := isolatedScope(t, func(a *Adapter) { a.GeneralDir = t.TempDir() })
	q := session.List{Agent: "cc", Project: session.GeneralProject}
	list, err := b.List(t.Context(), q)
	if err != nil || len(list.Projects) != 1 || !list.Projects[0].CanCreate || len(list.Sessions) != 0 {
		t.Fatal("missing empty creation target", err, list)
	}
	wrong := session.Info{ID: otherID, Project: seed.Project, Title: "private"}
	if _, err = startGeneral(t, b, seed, wrong); err == nil {
		t.Fatal("accepted reply for a different project")
	}
	right := wrong
	right.Project = q.Project
	b.insert(wrong)
	if _, err = startGeneral(t, b, seed, right); err == nil {
		t.Fatal("reassigned an existing ID across projects")
	}
	b.replace([]session.Info{*seed.Self})
	info, err := startGeneral(t, b, seed, right)
	if err != nil || !info.Created || info.Project != q.Project || info.Title == right.Title {
		t.Fatal("expected a redacted general session", err, info)
	}
	for _, row := range []session.Info{wrong, wrong, right} {
		seed.Rows = []session.Info{*seed.Self, row}
		if b.dispatch("/index", seed) == nil {
			t.Fatal("failed to refresh")
		}
		list, err = b.List(t.Context(), session.List{Agent: "cc", Project: seed.Project})
		if err != nil || len(list.Sessions) != 1 || list.Sessions[0].ID != seed.ID {
			t.Fatal("general ID changed targets during refresh", err, list)
		}
	}
	list, err = b.List(t.Context(), q)
	raw, _ := json.Marshal(list)
	if err != nil || len(list.Sessions) != 1 || list.Sessions[0] != info || list.Projects[0].Name != "普通对话" || strings.Contains(string(raw), a.GeneralDir) {
		t.Fatal("unexpected refreshed general list", err, list)
	}
	if err = os.Rename(a.GeneralDir, a.GeneralDir+".moved"); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(a.Projects[0], a.GeneralDir); err != nil {
		t.Fatal(err)
	}
	if _, err = b.Start(t.Context(), session.Start{Agent: "cc", Project: q.Project, Text: "x"}); err == nil {
		t.Fatal("used a replaced general directory")
	}
	if _, err = a.Open(t.Context()); err == nil {
		t.Fatal("reopened a replaced general directory")
	}
}
