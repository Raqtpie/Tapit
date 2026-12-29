package cli_test

import (
	"encoding/json"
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
	for _, option := range []string{"--env", "--project", "--socket", "--stop-all", "--native-create", "Fully quit Codex Desktop", "CODEX_CLI_PATH", "opens the official app", "App Server only while open"} {
		if !strings.Contains(help, option) {
			t.Errorf("missing %s", option)
		}
	}
	if strings.Contains(help, "--reopen") || strings.Contains(help, "CODEX_APP_SERVER_WS_URL") {
		t.Fatal("obsolete Desktop controls in connect help")
	}
	if help := success(t, "disconnect", "codex", "--help"); !strings.Contains(help, "fully quit Codex Desktop") {
		t.Fatal(help)
	}
}

func TestCodexStartupFlagsFailBeforeInitialization(t *testing.T) {
	home := filepath.Join(t.TempDir(), "unused")
	t.Setenv("TAPIT_HOME", home)
	for _, args := range [][]string{
		{"--reopen"},
		{"--reopen", "--socket", filepath.Join(t.TempDir(), "external.sock")},
		{"--socket", ""},
		{"--socket", "relative.sock"},
	} {
		out, err := run(t, append([]string{"connect", "codex"}, args...)...)
		if err == nil || !strings.Contains(err.Error(), args[0]) || out != "" {
			t.Fatalf("unexpected result for %q: %q, %v", args, out, err)
		}
		if args[0] == "--reopen" && !strings.Contains(err.Error(), "quit Codex Desktop") {
			t.Fatal("missing manual quit guidance")
		}
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatal("invalid startup flags modified a profile")
	}
}

func TestCodexUpgradeHelp(t *testing.T) {
	upgrade := success(t, "upgrade", "--help")
	if !strings.Contains(upgrade, "--skip-codex-worker") || !strings.Contains(upgrade, "tapit plugins upgrade codex") {
		t.Fatal(upgrade)
	}
	for _, help := range []string{upgrade, success(t, "plugins", "upgrade", "codex", "--help")} {
		for _, want := range []string{"login helper", "restart-required", "fully quit Codex Desktop", "tapit plugins restart codex", "from the Dock"} {
			if !strings.Contains(help, want) {
				t.Fatalf("missing %q in %s", want, help)
			}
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
	if help := success(t, "plugins", "restart", "--help"); !strings.Contains(help, "quit Codex Desktop") || !strings.Contains(help, "from the Dock to start its App Server") {
		t.Fatal(help)
	}
	for _, args := range [][]string{{"__codex-handoff"}, {"plugins", "restart"}, {"plugins", "restart", "cc"}, {"plugins", "restart", "--all"}} {
		if _, err := run(t, args...); err == nil {
			t.Fatalf("accepted %q", args)
		}
	}
}

func TestExternalCodexMaintenance(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TAPIT_HOME", home)
	success(t, "init")
	socket := filepath.Join(home, "external.sock")
	if err := os.WriteFile(socket, []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := json.Marshal(map[string]any{"Generation": "fixture", "Socket": socket, "DiscoverProjects": true})
	if err != nil {
		t.Fatal(err)
	}
	if e := os.WriteFile(filepath.Join(home, "codex.json"), cfg, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := run(t, "plugins", "restart", "codex"); e == nil || !strings.Contains(e.Error(), "external") {
		t.Fatal(e)
	}
	out := success(t, "plugins", "upgrade", "codex", "--json")
	var reports []map[string]any
	if json.Unmarshal([]byte(out), &reports) != nil || len(reports) != 1 || reports[0]["installed"] != "external" || reports[0]["state"] != "external" || reports[0]["handoff"] != nil {
		t.Fatal(out)
	}
	if out = success(t, "plugins", "upgrade", "codex"); strings.Contains(out, "login helper") || strings.Contains(out, "restart") {
		t.Fatal(out)
	}
	success(t, "disconnect", "codex")
	if data, err := os.ReadFile(socket); err != nil || string(data) != "external" {
		t.Fatal("external socket path was modified")
	}
}
