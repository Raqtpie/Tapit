//go:build darwin

package cc

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPluginWorkspaceScopes(t *testing.T) {
	for _, user := range []bool{false, true} {
		home := t.TempDir()
		cfg := filepath.Join(home, ".claude")
		scratch := t.TempDir()
		dir, err := pluginWorkspace(scratch, cfg, user)
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Dir(dir) != scratch {
			t.Fatal("manager shares account directory")
		}
		entries, err := os.ReadDir(dir)
		if err != nil || (user && len(entries) != 1) || (!user && len(entries) != 0) {
			t.Fatal("unexpected contents", err)
		}
		if user {
			target, err := os.Readlink(filepath.Join(dir, "settings.json"))
			if err != nil || target != filepath.Join(cfg, "settings.json") {
				t.Fatal("invalid user destination")
			}
		}
		if st, err := os.Stat(filepath.Join(cfg, "plugins")); err != nil || !st.IsDir() {
			t.Fatal("first installation needs a registry")
		}
		if err := os.Symlink(filepath.Join(cfg, "not-settings"), filepath.Join(cfg, "settings.json")); err != nil {
			t.Fatal(err)
		}
		if _, err := pluginWorkspace(t.TempDir(), cfg, true); err == nil {
			t.Fatal("redirected settings accepted")
		}
	}
}
func TestRegistrationErrorDoesNotEchoConfig(t *testing.T) {
	var d registrationDiagnostic
	_, _ = d.Write([]byte("error reading settings.json: EPERM /fixture/never-display-this"))
	if got := d.hint(); !strings.Contains(got, "permission denied") || strings.Contains(got, "never-display") {
		t.Fatal("manager errors must use fixed text")
	}
}
func TestPluginToolRoot(t *testing.T) {
	pkg := "/tmp/node install/lib/node_modules/@anthropic-ai/claude-code"
	if claudePackage(pkg+"/cli.js") != pkg || claudePackage(pkg+"-unrelated/cli.js") != "" {
		t.Fatal("wrong package boundary")
	}
}
