//go:build darwin && cgo

package codex

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"tapit/internal/agents"
)

const bundle = "/Applications/ChatGPT.app/Contents"

const (
	label     = "dev.tapit.codex"
	variable  = "CODEX_APP_SERVER_WS_URL"
	localFlag = "CODEX_APP_SERVER_USE_LOCAL_DAEMON"
)

func newDock(home string) (dock, error) {
	user, err := os.UserHomeDir()
	if err != nil || os.Getuid() == 0 || !filepath.IsAbs(home) {
		return dock{}, errUnavailable
	}
	dir := filepath.Join(home, "codex-dock")
	return dock{
		control: launchControl, home: home, dir: dir, binary: filepath.Join(dir, "tapit"),
		plist:  filepath.Join(user, "Library", "LaunchAgents", label+".plist"),
		domain: "gui/" + strconv.Itoa(os.Getuid()),
		url:    "ws+unix://localhost" + DefaultSocket(home) + ":/rpc",
	}, nil
}
func launchControl(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/launchctl", args...)
	if args[0] != "getenv" && args[0] != "list" {
		return "", cmd.Run()
	}
	v, err := cmd.Output()
	return strings.TrimSuffix(string(v), "\n"), err
}

// NSWorkspace.environment covers just the instance we open. A later
// click on the original Dock icon bypasses Tapit, so this macOS-only
// compatibility path publishes the socket URL and no other variable.
// The proxy, timezone and other launch overrides stay process-local.
func (d dock) address() (string, error) {
	v, err := d.control("getenv", variable)
	if err != nil || (v != "" && v != d.url) {
		return "", errConflict
	}
	other, err := d.control("getenv", localFlag)
	if err != nil || other != "" {
		return "", errConflict
	}
	return v, nil
}
func (d dock) withdraw() error {
	// Never remove someone else's setting, even if it changed after installation.
	v, err := d.control("getenv", variable)
	if err != nil {
		return err
	}
	if v == d.url {
		_, err = d.control("unsetenv", variable)
	}
	return err
}
func (d dock) publish() error {
	current, err := d.address()
	if err != nil || current == d.url {
		return err
	}
	if _, err := d.control("setenv", variable, d.url); err != nil {
		return err
	}
	if v, err := d.address(); err != nil || v != d.url {
		return errConflict
	}
	return nil
}
func desktopEnvironment(url string, env agents.LaunchEnv) (string, error) {
	// A private relaunch after disconnect or rollback must have no overrides.
	if url == "" {
		return "", nil
	}
	if err := env.Validate(); err != nil {
		return "", err
	}
	merged := map[string]string{variable: url}
	for key, v := range env {
		merged[key] = v
	}
	data, err := json.Marshal(merged)
	return string(data), err
}

// Build the child environment without touching launchd, the daemon or
// os.Environ. User supplied proxy settings belong only to the managed agent.
func (p dockPlan) serverEnv() []string {
	values := []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LANG=en_US.UTF-8", "SHELL=/bin/zsh"}
	for _, name := range []string{"HOME", "USER", "LOGNAME", "TMPDIR"} {
		if v := os.Getenv(name); v != "" {
			values = append(values, name+"="+v)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(p.Env)) {
		values = append(values, name+"="+p.Env[name])
	}
	return values
}

func (p dockPlan) serverCommand(home string) *exec.Cmd {
	cmd := exec.Command(filepath.Join(bundle, "Resources", "codex-cli", "bin", "codex"), "app-server", "--listen", "unix://"+p.Socket)
	cmd.Dir = home
	cmd.Env = p.serverEnv()
	return cmd
}

func requestServerStop(server *exec.Cmd) { _ = server.Process.Signal(syscall.SIGTERM) }

func alive(pid int) bool {
	return pid > 1 && !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

func quitAndWait(pid int, restored bool) error {
	old := backends(pid)
	if len(old) > 1 || len(old) == 1 && old[0] < 0 || restored && len(old) != 1 {
		return errPrivate
	}
	if err := requestQuit(pid, restored); err != nil {
		return err
	}
	if len(old) == 1 {
		for i := 0; i < 80 && alive(old[0]); i++ {
			time.Sleep(100 * time.Millisecond)
		}
		if alive(old[0]) {
			return errors.New("the original App Server is still draining")
		}
	}
	if desktopPID() != 0 {
		return errPrivate
	}
	return nil
}
