package agy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"tapit/internal/lifecycle"
	"tapit/internal/release"
	"tapit/protocol/session"
)

func TestSavedWorkerOptions(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	owner := uuid.NewString()
	allowed := filepath.Join(root, "test directory")
	opts := newInstallation(root, owner, "projects", allowed, true)
	valid, err := json.Marshal(access{Installation: opts, General: &session.Project{ID: session.GeneralProject, CanCreate: true}})
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"owner": owner, "enabled": "projects", "scope.json": string(valid)} {
		if err := save(filepath.Join(root, name), []byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	src := filepath.Join(root, "plugin")
	if err := renderPlugin(root, src, owner, "projects", allowed, true); err != nil {
		t.Fatal(err)
	}
	reloaded, err := savedOptions(root)
	if err != nil || *reloaded != *opts {
		t.Fatal("structured scope was not preserved", err)
	}
	if v, e := lifecycle.PluginVersion(src, "plugin.json", pluginName); e != nil || v != release.AGY {
		t.Fatal(v, e)
	}
	raw, err := os.ReadFile(filepath.Join(src, "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Tapit struct {
			PreToolUse []struct{ Hooks []struct{ Timeout int } }
		}
	}
	if err = json.Unmarshal(raw, &config); err != nil || len(config.Tapit.PreToolUse) != 1 ||
		len(config.Tapit.PreToolUse[0].Hooks) != 1 || config.Tapit.PreToolUse[0].Hooks[0].Timeout != 3 {
		t.Fatal("passive observation must not install a blocking approval timeout", err)
	}
	// Upgrades retain the existing scope, including an explicit general-only
	// installation. A malformed marker cannot turn an empty scope into one.
	for _, project := range []string{session.GeneralProject, "", "folder"} {
		scoped, err := json.Marshal(access{Installation: opts, General: &session.Project{ID: project, Name: "普通对话", CanCreate: true}})
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(root, "scope.json"), scoped, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err = savedOptions(root); (err == nil) != (project == session.GeneralProject) {
			t.Fatal("unexpected upgrade result", project, err)
		}
	}
	marker := filepath.Join(root, "scope.json")
	for _, malformed := range []string{
		`{"projects":[{"id":"test"}]}`,
		`{"installation":null,"projects":[{"id":"test"}]}`,
		`{"installation":{},"installation":{},"projects":[{"id":"test"}]}`,
	} {
		if err := os.WriteFile(marker, []byte(malformed), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := savedOptions(root); err == nil {
			t.Fatal("malformed metadata accepted")
		}
	}
	if err := os.Remove(filepath.Join(src, "sidecars/link/worker.py")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, valid, 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := savedOptions(root); err != nil || *got != *opts {
		t.Fatal("read depended on worker source", err)
	}
	for _, mutate := range []func(*installationScope){
		func(v *installationScope) { v.Owner = uuid.NewString() },
		func(v *installationScope) { v.Session = uuid.NewString() },
		func(v *installationScope) { v.Root = t.TempDir() },
		func(v *installationScope) { v.WriteRoot = "relative" },
		func(v *installationScope) { v.Schema++ },
	} {
		next := *opts
		mutate(&next)
		raw, _ := json.Marshal(access{Installation: &next, General: &session.Project{ID: session.GeneralProject}})
		if err := os.WriteFile(marker, raw, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := savedOptions(root); err == nil {
			t.Fatal("accepted mismatched installation metadata")
		}
	}
}

func TestRenderedBundleIncludesEmbeddedModules(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "plugin")
	if err := renderPlugin(root, dir, "owner", "projects", "", false); err != nil {
		t.Fatal(err)
	}
	modules, err := files.ReadDir("plugin")
	if err != nil {
		t.Fatal(err)
	}
	for _, mod := range modules {
		name := mod.Name()
		if name != "hook.py" {
			name = "sidecars/link/" + name
		}
		if !slices.Contains(fullBundle, name) {
			t.Fatalf("embedded module missing from upgrade manifest: %s", name)
		}
		rendered, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if name == workerPath {
			if strings.Contains(string(rendered), "@@") {
				t.Fatal("worker template was not fully rendered")
			}
		} else if src, err := files.ReadFile("plugin/" + mod.Name()); err != nil || string(src) != string(rendered) {
			t.Fatalf("rendered module differs from embedded source: %s", name)
		}
	}
}

func TestAddObserverDuringUpgrade(t *testing.T) {
	checkModuleUpgrade(t, []string{telemetryPath})
}

func TestAddWorkerModulesDuringUpgrade(t *testing.T) {
	t.Run("quota reader", func(t *testing.T) { checkModuleUpgrade(t, []string{usagePath}) })
	t.Run("session tools from 0.1.2", func(t *testing.T) { checkModuleUpgrade(t, sessionModules) })
	t.Run("worker", func(t *testing.T) { checkModuleUpgrade(t, workerModules) })
	t.Run("worker and observer", func(t *testing.T) {
		checkModuleUpgrade(t, append(slices.Clone(workerModules), telemetryPath))
	})
}

func checkModuleUpgrade(t *testing.T, added []string) {
	prior := "0.0.1"
	if slices.Equal(added, sessionModules) {
		prior = "0.1.2"
	}
	t.Helper()
	root := t.TempDir()
	a, b, fresh := filepath.Join(root, "a"), filepath.Join(root, "b"), filepath.Join(root, "fresh")
	for _, dir := range []string{a, b, fresh} {
		if err := renderPlugin(root, dir, "owner", "projects", "", false); err != nil {
			t.Fatal(err)
		}
	}
	for i, name := range added {
		if err := os.Remove(filepath.Join(a, name)); err != nil {
			t.Fatal(err)
		}
		if _, err := installedBundle(a, b, prior); err == nil {
			t.Fatal("accepted one-sided module", name)
		}
		if err := os.Remove(filepath.Join(b, name)); err != nil {
			t.Fatal(err)
		}
		if i == 0 && len(added) > 1 {
			if _, err := installedBundle(a, b, prior); err == nil {
				t.Fatal("accepted partial worker module set")
			}
		}
	}
	if _, err := installedBundle(a, b, release.AGY); err == nil {
		t.Fatal("current installation missing modules")
	}
	names, err := installedBundle(a, b, prior)
	if err != nil {
		t.Fatal(err)
	}
	var plan []lifecycle.Change
	for _, dir := range []string{a, b} {
		changes, err := upgradePlan(dir, fresh, names)
		if err != nil || len(changes) != len(added) {
			t.Fatal("expected only new modules", changes, err)
		}
		for _, change := range changes {
			if change.Before != "" {
				t.Fatal("unexpected replacement", change.Path)
			}
		}
		plan = append(plan, changes...)
	}
	if err := lifecycle.Apply(plan, func() error { return lifecycle.ErrForeign }, nil); err == nil {
		t.Fatal("failed activation not rolled back")
	}
	for _, dir := range []string{a, b} {
		for _, name := range added {
			if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
				t.Fatal("module survived failed upgrade", name, err)
			}
		}
	}
	if err := lifecycle.Apply(plan, func() error { return lifecycle.SameFiles(a, b, fullBundle) }, nil); err != nil {
		t.Fatal(err)
	}
}
