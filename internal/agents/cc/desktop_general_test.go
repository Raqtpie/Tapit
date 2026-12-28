//go:build darwin || linux

package cc

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"

	"tapit/protocol/session"
)

func TestDesktopAutoGeneralExclusiveAndStable(t *testing.T) {
	for _, which := range []string{"new", "empty", "occupied", "symlink", "conflict", "parent-link", "replaced", "registration-changed"} {
		t.Run(which, func(t *testing.T) {
			a, b, root := discoveryRegistration(t, false, true)
			v := discoveryEvent(filepath.Join(root, "one/repo"))
			dir, fallback := generalPaths(b.cfg)
			if dir != filepath.Join(root, "Documents/Tapit/Claude") || filepath.Dir(fallback) != filepath.Dir(dir) {
				t.Fatal("not an isolated general workspace")
			}
			want := dir
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Fatal("passive open created a folder")
			}
			if code, _ := discoveryRequest(b, discoveryEvent(a.Home)); code == 200 {
				t.Fatal("invalid self report")
			}
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Fatal("invalid report created a folder")
			}
			mkdir := func(path string) {
				t.Helper()
				if err := os.MkdirAll(path, 0700); err != nil {
					t.Fatal(err)
				}
			}
			switch which {
			case "empty", "occupied", "conflict":
				mkdir(dir)
				want = fallback
				if which == "occupied" {
					if err := os.WriteFile(filepath.Join(dir, "existing"), []byte("untouched"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				if which == "conflict" {
					mkdir(fallback)
					want = ""
				}
			case "symlink":
				mkdir(filepath.Dir(dir))
				if err := os.Symlink(v.Path, dir); err != nil {
					t.Fatal(err)
				}
				want = fallback
			case "parent-link":
				if err := os.Symlink(v.Path, filepath.Join(root, "Documents")); err != nil {
					t.Fatal(err)
				}
				want = ""
			case "registration-changed":
				live := b.cfg
				live.Create = false
				if err := save(filepath.Join(a.root(), "enabled"), live); err != nil {
					t.Fatal(err)
				}
				if code, _ := discoveryRequest(b, v); code == 200 {
					t.Fatal("stale registration was accepted")
				}
				if _, err := os.Stat(filepath.Dir(dir)); !os.IsNotExist(err) {
					t.Fatal("stale listener created a folder")
				}
				return
			}
			for i := 0; i < 3; i++ {
				// No extra Mod fields are needed for existing user registrations.
				status, projects := discoveryRequest(b, v)
				if status != 200 || len(projects) == 0 || projects[0].Path != v.Path {
					t.Fatal("lost original project", status, projects)
				}
				p, ok := b.project(session.GeneralProject)
				if want == "" {
					if ok || len(projects) != 1 {
						t.Fatal("adopted an unsafe folder")
					}
					return
				}
				if !ok || p.Path != want || len(projects) != 2 || !generalPrivate(p.Path) ||
					b.boundProject(p.ID) != nil || b.cfg.scopeProject(p.ID) != nil || len(b.cfg.Projects) != 0 {
					t.Fatal("bad workspace, duplicate registration or inherited tool scope", projects)
				}
				if i == 0 {
					items, err := os.ReadDir(p.Path)
					if err != nil || len(items) != 0 {
						t.Fatal("workspace was not new")
					}
					if err = os.WriteFile(filepath.Join(p.Path, "user-file"), []byte("kept"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				if raw, err := os.ReadFile(filepath.Join(p.Path, "user-file")); err != nil || string(raw) != "kept" {
					t.Fatal("replaced or cleared a workspace")
				}
				a.Shutdown()
				b = openDiscovery(t, a)
				if restored, ok := b.project(p.ID); !ok || restored.Path != p.Path {
					t.Fatal("restart lost the workspace")
				}
			}
			if which == "occupied" {
				raw, err := os.ReadFile(filepath.Join(dir, "existing"))
				if err != nil || string(raw) != "untouched" {
					t.Fatal("changed a preexisting file")
				}
			}
			if which == "replaced" {
				if err := os.Rename(dir, dir+".old"); err != nil {
					t.Fatal(err)
				}
				mkdir(dir)
				if _, ok := b.project(session.GeneralProject); ok {
					t.Fatal("replacement inherited access")
				}
				a.Shutdown()
				b = openDiscovery(t, a)
				if _, rows := discoveryRequest(b, v); len(rows) != 1 {
					t.Fatal("replacement was adopted")
				}
				if _, err := os.Stat(fallback); !os.IsNotExist(err) {
					t.Fatal("rotated a replaced folder")
				}
			}
		})
	}
}

func TestDesktopAutoGeneralRespectsExplicitScope(t *testing.T) {
	for _, configured := range []bool{true, false} {
		a, b, root := discoveryRegistration(t, false, configured)
		if configured {
			a.Shutdown()
			a.GeneralDir = filepath.Join(root, "three")
			cfg, err := a.prepare()
			if err != nil {
				t.Fatal(err)
			}
			cfg.Projects[0].Registered, cfg.Projects[0].Installed = true, true
			if err = save(filepath.Join(a.root(), "enabled"), cfg); err != nil {
				t.Fatal(err)
			}
			b = openDiscovery(t, a)
		}
		if code, _ := discoveryRequest(b, discoveryEvent(filepath.Join(root, "one/repo"))); code != 200 {
			t.Fatal("missing source")
		}
		p, ok := b.project(session.GeneralProject)
		if ok != configured || ok && p.Path != a.GeneralDir {
			t.Fatal("ignored creation setting or explicit target")
		}
		if _, err := os.Stat(filepath.Join(root, "Documents")); !os.IsNotExist(err) {
			t.Fatal("created an implicit folder")
		}
	}
}

func TestDesktopAutoGeneralCrossProjectFirstMessage(t *testing.T) {
	_, b, root := discoveryRegistration(t, false, true)
	parent := discoveryEvent(filepath.Join(root, "one/repo"))
	code, projects := discoveryRequest(b, parent)
	if code != 200 || len(projects) != 2 {
		t.Fatal(code, projects)
	}
	parent.Project = projects[0].ID
	parent.Self = &session.Info{ID: parent.ID, Project: parent.Project}
	q := session.Start{Agent: "cc", Project: session.GeneralProject, Text: "A new general message", Model: "vendor/claude-opus-5-5", Effort: "max"}
	parent.Models = []session.Model{{ID: "vendor/claude-sonnet-5"}, {ID: q.Model, Efforts: []string{"low", "max"}}}
	parent.StartModels = parent.Models
	parent.ModelState = &modelReport{Model: parent.Models[0].ID, FirstGate: true}
	parent.CreateTargets = &[]string{parent.Project}
	check := func(canCreate, model bool) {
		t.Helper()
		if b.dispatch("/poll", parent) == nil {
			t.Fatal("parent not bound")
		}
		out, err := b.List(t.Context(), session.List{Agent: "cc", Project: q.Project, IncludeStartModels: true})
		raw, _ := json.Marshal(out)
		if err != nil || len(out.Projects) != 1 || out.Projects[0].Name != "普通对话" || out.Projects[0].CanCreate != canCreate ||
			offered(out.Projects[0].StartModels, q.Model, q.Effort) != model || bytes.Contains(raw, []byte(root)) {
			t.Fatal("invalid offer", string(raw), err)
		}
	}
	check(false, false)
	parent.CreateTargets = &[]string{parent.Project, q.Project}
	check(true, false)
	parent.ModelState.StartProjects = []string{q.Project}
	check(true, true)
	done := make(chan error, 1)
	go func() {
		created, err := b.Start(t.Context(), q)
		if err == nil && (created.ID != otherID || created.Project != q.Project || created.Model != q.Model || created.Effort != q.Effort) {
			t.Error("wrong created session")
		}
		done <- err
	}()
	job := takeCommand(t, b, parent)
	if !job.FirstGate || job.Text != "" || job.Project != q.Project || job.Model != q.Model || job.Effort != q.Effort {
		t.Fatal("lost first-turn gate")
	}
	parent.Key, parent.OK = job.Key, true
	parent.Created = &session.Info{ID: otherID, Project: q.Project}
	if b.dispatch("/ack", parent) == nil {
		t.Fatal("parent confirmation")
	}
	child := event{ID: otherID, SID: uuid.NewString(), Path: projects[1].Path, Project: q.Project, Key: job.Key}
	if code, rows := discoveryRequest(b, child); code != 200 || len(rows) != 2 || rows[1].ID != q.Project {
		t.Fatal("child misclassified as a project")
	}
	pick, ok := b.dispatch("/first/claim", child).(map[string]string)
	if !ok || pick["model"] != q.Model || pick["effort"] != q.Effort {
		t.Fatal("selection lost")
	}
	child.ModelState = &modelReport{Model: q.Model, Effort: "low"}
	if b.dispatch("/first/release", child) != nil {
		t.Fatal("released message to wrong selection")
	}
	child.ModelState.Effort = q.Effort
	payload, ok := b.dispatch("/first/release", child).(map[string]string)
	if !ok || payload["text"] != q.Text || b.dispatch("/first/release", child) != nil {
		t.Fatal("message gate did not release exactly once")
	}
	child.TID = "first"
	child.Turn = &turn{TID: child.TID, State: "running"}
	if b.dispatch("/turn", child) == nil || b.dispatch("/first/step", child) == nil {
		t.Fatal("wrong first-step result")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	child.Call, child.HostManaged, child.Content = "write", true, "sample"
	child.Path = filepath.Join(parent.Path, "sample.txt")
	if b.challenge(child) != nil || b.boundProject(q.Project) != nil {
		t.Fatal("general session acquired project tools")
	}
}

func TestDesktopAutoGeneralExistingRegistration(t *testing.T) {
	for _, protected := range []bool{false, true} {
		a, b, root := discoveryRegistration(t, false, true)
		cfg := b.cfg
		a.Shutdown()
		enabled := filepath.Join(a.root(), "enabled")
		before, err := os.ReadFile(enabled)
		if err != nil {
			t.Fatal(err)
		}
		// A pre-upgrade cache already contains two verified, named projects
		// but neither the static registration nor the cache has @general.
		previous := discoveryCache{Registration: filepath.Base(cfg.Socket)}
		second := filepath.Join(root, "two/repo")
		if protected {
			second = filepath.Join(root, "Documents")
			if err := os.Mkdir(second, 0700); err != nil {
				t.Fatal(err)
			}
		}
		for _, dir := range []string{filepath.Join(root, "one/repo"), second} {
			previous.Projects = append(previous.Projects, discoveredProject{ID: uuid.NewString(), Path: dir, Identity: hintIdentity(project{Path: dir})})
		}
		if err := save(filepath.Join(a.root(), desktopProjectsFile), previous); err != nil {
			t.Fatal(err)
		}
		b = openDiscovery(t, a)
		v := discoveryEvent(previous.Projects[0].Path)
		v.Project = previous.Projects[0].ID
		status, got := discoveryRequest(b, v)
		if status != 200 || len(got) < 2 || got[0].ID != v.Project || got[1].ID != previous.Projects[1].ID {
			t.Fatal("upgrade changed existing project IDs")
		}
		if protected {
			if _, err := os.Stat(filepath.Join(second, "Tapit")); !os.IsNotExist(err) || len(got) != 2 {
				t.Fatal("created ordinary workspace inside an existing project")
			}
		} else if len(got) != 3 || got[2].ID != session.GeneralProject {
			t.Fatal("legacy reporter could not discover the ordinary workspace")
		}
		if after, err := os.ReadFile(enabled); err != nil || !bytes.Equal(before, after) {
			t.Fatal("modified the install settings")
		}
	}
}
