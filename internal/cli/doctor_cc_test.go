//go:build !windows

package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tapit/internal/agents/cc"
)

func TestDoctorPrivateDesktopState(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "tapit-doctor-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	t.Setenv("TAPIT_HOME", root)
	success(t, "init")
	if strings.Contains(success(t, "doctor", "--json"), "cc_creation") {
		t.Fatal("unconfigured Claude host")
	}
	dir := filepath.Join(root, "cc")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	project := t.TempDir()
	b, err := json.Marshal(map[string]any{"socket": filepath.Join(dir, "lab.sock"), "create": true, "projects": []map[string]string{
		{"id": "private-id", "path": project, "market": "tapit-cc-0123456789ab"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "enabled"), b, 0600); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(success(t, "doctor", "--json"), "unavailable") {
		t.Fatal("missing listener was not distinguished")
	}
	a := cc.Adapter{Home: root}
	if _, err := a.Open(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer a.Shutdown()
	out := success(t, "doctor", "--json")
	if !strings.Contains(out, "no_session") || strings.Contains(out, project) || strings.Contains(out, "private-id") {
		t.Fatal("unexpected private diagnostics")
	}
	if !strings.Contains(success(t, "doctor"), "open an authorized Code conversation") {
		t.Fatal("missing human-readable action")
	}
}
