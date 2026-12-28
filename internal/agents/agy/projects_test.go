package agy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/google/uuid"
	"tapit/protocol/session"
)

func TestGeneralScope(t *testing.T) {
	base := t.TempDir()
	// General alone must not require or inspect any local project directory.
	for _, create := range []bool{false, true} {
		a := &Adapter{General: true, Redact: true, NativeCreate: create}
		id, scope, err := a.installScope(t.Context(), base)
		want := session.Project{ID: session.GeneralProject, Name: "普通对话", CanCreate: create}
		if err != nil || id != "projects" || len(scope.Projects) != 0 || scope.General == nil || !reflect.DeepEqual(*scope.General, want) || !scope.Redact {
			t.Fatalf("unexpected general-only scope %#v: %v", scope, err)
		}
	}
	for _, a := range []*Adapter{
		{General: true, Session: uuid.NewString()},
		{General: true, Session: "private", Projects: []string{"other"}},
		{General: true, Projects: []string{"missing"}},
		{NativeCreate: true},
		{NativeCreate: true, Session: "single"},
	} {
		if _, _, err := a.installScope(t.Context(), base); err == nil {
			t.Fatal("accepted incompatible or missing targets")
		}
	}
}

func TestResolveProjects(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "config", "projects")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	put := func(name string, archived, sidecar bool) string {
		id := uuid.NewString()
		data := map[string]any{"id": id, "name": name, "archived": archived}
		if sidecar {
			data["sidecar"] = map[string]string{"name": "example"}
		}
		v, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, id+".json"), v, 0600); err != nil {
			t.Fatal(err)
		}
		return id
	}
	id := put("alpha", false, false)
	put("beta", false, false)
	old := put("archived", true, false)
	internal := put("sidecar", false, true)
	r, err := resolveProjects(base, []string{"beta", "alpha", id}, true)
	if err != nil || len(r) != 2 || r[0].ID != id || !r[0].CanCreate {
		t.Fatal(r, err)
	}
	put("alpha", false, false)
	for _, arg := range []string{"alpha", old, internal, "missing", "*"} {
		if _, err := resolveProjects(base, []string{arg}, true); err == nil {
			t.Fatal("accepted out of scope or ambiguous project")
		}
	}
	r, err = resolveProjects(base, []string{id}, false)
	if err != nil || r[0].CanCreate {
		t.Fatal("implicit create capability")
	}
	named := put(session.GeneralProject, false, false)
	for _, enabled := range []bool{false, true} {
		a := &Adapter{General: enabled, Projects: []string{session.GeneralProject}, NativeCreate: true}
		mode, scope, err := a.installScope(t.Context(), base)
		if err != nil || mode != "projects" || len(scope.Projects) != 1 || scope.Projects[0].ID != named ||
			!scope.Projects[0].CanCreate || (scope.General != nil) != enabled {
			t.Fatalf("named project and general scope were confused %#v: %v", scope, err)
		}
	}
}

func TestProjectDiscoveryAndLongExplicitList(t *testing.T) {
	base := t.TempDir()
	a := Adapter{DiscoverProjects: true, General: true}
	mode, cfg, err := a.installScope(t.Context(), base)
	if err != nil || mode != "projects" || !cfg.DiscoverProjects || cfg.DiscoverCreate || cfg.General == nil || cfg.General.CanCreate {
		t.Fatal(cfg, err)
	}
	dir := filepath.Join(base, "config", "projects")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	a.DiscoverProjects = false
	for range 44 {
		id := uuid.NewString()
		b, _ := json.Marshal(map[string]any{"id": id, "name": "same", "sidecar": nil})
		if err := os.WriteFile(filepath.Join(dir, id+".json"), b, 0600); err != nil {
			t.Fatal(err)
		}
		a.Projects = append(a.Projects, id)
	}
	_, cfg, err = a.installScope(t.Context(), base)
	if err != nil || cfg.DiscoverProjects || len(cfg.Projects) != 44 {
		t.Fatal(len(cfg.Projects), err)
	}
}
