package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodexEntryPoint(t *testing.T) {
	t.Setenv("TAPIT_HOME", t.TempDir())
	if _, err := run(t, "codex", "run"); err == nil {
		t.Error("old launcher is still registered")
	}
	if root := success(t, "--help"); strings.Contains(root, "__codex-dock") {
		t.Fatal("worker listed as a user command")
	}
	help := success(t, "connect", "codex", "--help")
	for _, option := range []string{"--env", "--project", "--socket", "--reopen", "--stop-all", "--native-create"} {
		if !strings.Contains(help, option) {
			t.Errorf("missing %s", option)
		}
	}
}

func TestConnectRejectsBadEnvBeforeInitialization(t *testing.T) {
	home := filepath.Join(t.TempDir(), "not-created")
	t.Setenv("TAPIT_HOME", home)
	for _, args := range [][]string{
		{"codex", "--env", "NOT_SUPPORTED=marker987"},
		{"codex", "--env", "TZ=UTC", "--env", "TZ=UTC"},
		{"codex", "--env", "HTTP_PROXY=http://name:marker987@localhost:81"},
		{"codex", "--socket", "/not-managed", "--env", "TZ=UTC"},
		{"--all", "--env", "TZ=UTC"},
		{"cc", "--env", "TZ=UTC"},
		{"agy", "--env", "TZ=UTC"},
		{"codex", "--arg", "--example"},
		{"codex", "--proxy", "http://localhost"},
	} {
		out, err := run(t, append([]string{"--json", "connect"}, args...)...)
		if err == nil || strings.Contains(out+err.Error(), "marker987") {
			t.Fatal("invalid flags accepted or echoed")
		}
		if _, e := os.Stat(home); !os.IsNotExist(e) {
			t.Fatal("invalid request wrote profile")
		}
	}
}

func TestManualCodexRestartEntryPoint(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TAPIT_HOME", home)
	if help := success(t, "plugins", "restart", "--help"); !strings.Contains(help, "quit Desktop") {
		t.Fatal(help)
	}
	for _, args := range [][]string{{"__codex-handoff"}, {"plugins", "restart"}, {"plugins", "restart", "cc"}, {"plugins", "restart", "--all"}} {
		if _, err := run(t, args...); err == nil {
			t.Fatalf("accepted %q", args)
		}
	}
	cfg := `{"Generation":"fixture","Socket":"/tmp/external.sock","DiscoverProjects":true}`
	if e := os.WriteFile(filepath.Join(home, "codex.json"), []byte(cfg), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := run(t, "plugins", "restart", "codex"); e == nil || !strings.Contains(e.Error(), "external") {
		t.Fatal(e)
	}
}
