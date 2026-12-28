//go:build darwin

package cc

import (
	"context"
	"fmt"
	"github.com/google/uuid"
	"os"
	"path/filepath"
	"reflect"
	"tapit/protocol/message"
	"tapit/protocol/session"
	"testing"
	"time"
)

func TestCLIPickerSuffixesAndLargeCatalog(t *testing.T) {
	var entries []session.Model
	for i := 0; i < 160; i++ {
		entries = append(entries, session.Model{ID: fmt.Sprintf("test/deploy-%d[1m]", i)})
	}
	all := modelCatalog(entries)
	if len(all) != 160 || !offered(all, "test/deploy-45[1m]", "") || offered(all, "test/deploy-45", "") {
		t.Fatal("variant changed or lost")
	}
	if got := modelCatalog(append(entries, session.Model{ID: "other"})); len(got) != len(entries)+1 {
		t.Fatal("lost picker entry")
	}
	for _, id := range []string{"test/name[1m][1m]", "default[1m]", "test/key[100k]", "test/token[1m]", "sk-test[1m]", "demo/private[1m]", "host.invalid/name[1m]", "/tmp/test[1m]", "a/./b[1m]"} {
		if safeModelID(id) {
			t.Fatal(id)
		}
	}
	if !matchesCLI("sonnet", "claude-sonnet-5-5") || matchesCLI("sonnet", "claude-opus-5-5") || matchesCLI("test/deploy[1m]", "test/deploy") || matchesCLI("test/deploy", "") || matchesCLI("sonnet", "claude-sonnet-5-5[1m]") {
		t.Fatal("a picker entry is not an active model")
	}
}

func stubCLI(t *testing.T) (*bridge, project) {
	t.Helper()
	home, err := os.MkdirTemp("/private/tmp", "tapit-standalone-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	for _, path := range []string{"profile", "profile/cc", "project", "bin", "general"} {
		if err = os.Mkdir(filepath.Join(home, path), 0700); err != nil {
			t.Fatal(err)
		}
	}
	tool := filepath.Join(home, "bin", "claude")
	if err = os.WriteFile(tool, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(tool))
	a := Adapter{Home: filepath.Join(home, "profile"), Projects: []string{filepath.Join(home, "project")}, GeneralDir: filepath.Join(home, "general"), CLICreate: true}
	cfg, err := a.prepare()
	if err != nil {
		t.Fatal(err)
	}
	if err = save(filepath.Join(a.root(), "enabled"), cfg); err != nil {
		t.Fatal(err)
	}
	b, err := listen(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.shutdown)
	p, ok := b.cliProject(cliProjectPrefix + cfg.Projects[0].ID)
	if !ok || !b.cliValid(p) {
		t.Fatal("grant not usable")
	}
	if _, ok := b.cliProject(cliProjectPrefix + session.GeneralProject); ok {
		t.Fatal("implicit general authority")
	}
	return b, p
}

func TestCLIIdentityAndLifetime(t *testing.T) {
	for _, change := range []string{"project", "registration", "binary"} {
		t.Run(change, func(t *testing.T) {
			b, p := stubCLI(t)
			id := "cli_" + uuid.NewString()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			r := &cliRun{spec: launchSpec{Session: id[4:], Instance: uuid.NewString()}, project: p.ID, cancel: cancel, first: true}
			b.cli.running[id] = r
			defer delete(b.cli.running, id)
			b.cli.saved[id] = session.Info{ID: id, Project: p.ID}
			ev := event{ID: id, Project: p.ID, SID: id[4:], Launch: r.spec.Instance, Self: &session.Info{ID: id, Project: p.ID}, Models: []session.Model{{ID: "hy4"}}}
			if b.handle("/poll", ev) == nil || b.live(id) == nil {
				t.Fatal("live")
			}
			bad := ev
			bad.Launch = "stale"
			if b.handle("/poll", bad) != nil || b.handle("/index", ev) != nil {
				t.Fatal("stale or impersonated child")
			}
			if err := b.Send(ctx, message.Send{SessionID: id, Text: "early"}); err == nil {
				t.Fatal("busy")
			}
			old := map[string]string{"project": p.Path, "registration": filepath.Join(filepath.Dir(b.cfg.Socket), "enabled"), "binary": b.cfg.CLIPath}[change]
			if err := os.Rename(old, old+".old"); err != nil {
				t.Fatal(err)
			}
			var err error
			if change == "project" {
				err = os.Mkdir(old, 0700)
			} else {
				err = os.WriteFile(old, []byte("replacement"), 0700)
			}
			if err != nil {
				t.Fatal(err)
			}
			if b.cliValid(p) {
				t.Fatal("accepted replaced grant")
			}
			if change != "binary" {
				if b.handle("/poll", ev) != nil || b.live(id) != nil || ctx.Err() == nil {
					t.Fatal("lost binding kept alive")
				}
				if _, err = b.Read(context.Background(), session.Read{SessionID: id, Step: -1}); err == nil {
					t.Fatal("read after revocation")
				}
			}
		})
	}
}
func TestCLIIndexStableAcrossDesktopRefresh(t *testing.T) {
	b, p := stubCLI(t)
	for i := 0; i < 57; i++ {
		id := "cli_" + uuid.NewString()
		v := session.Info{ID: id, Project: p.ID}
		b.cli.saved[id] = v
		b.created[id] = p.ID
		b.insert(v)
	}
	desk := session.Info{ID: "local_" + uuid.NewString(), Project: b.cfg.Projects[0].ID, Title: "Reference"}
	b.engines[desk.ID] = &engine{models: []session.Model{{ID: "sonnet"}}, project: desk.Project, seen: time.Now()}
	b.insert(desk)
	b.replace([]session.Info{desk})
	prior := append([]string(nil), b.order...)
	for range 12 {
		b.replace([]session.Info{desk})
		if !reflect.DeepEqual(prior, b.order) {
			t.Fatal("reordered index")
		}
	}
	page, err := b.List(t.Context(), session.List{Agent: "cc"})
	if err != nil || len(page.Sessions) != 1 || len(page.Models) != 1 || page.Sessions[0].ID != desk.ID || page.More {
		t.Fatalf("Desktop-only page %#v", page)
	}
	page, err = b.List(t.Context(), session.List{Agent: "cc", Project: p.ID, Offset: 50, IncludeOrigins: true})
	if err != nil || len(page.Sessions) != 7 || page.More {
		t.Fatal("last page")
	}
	if b.wakeCLI(t.Context(), "cli_"+uuid.NewString(), true) {
		t.Fatal("unknown CLI ID")
	}
}
