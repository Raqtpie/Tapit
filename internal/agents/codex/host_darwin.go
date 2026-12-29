//go:build darwin && cgo

package codex

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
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

// Legacy endpoint handling is retained only to verify upgrades and remove
// the exact socket URL previously registered by this profile.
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
func desktopEnvironment(path string, env agents.LaunchEnv) (string, error) {
	// Only an explicit connect opens the original app with these settings.
	if path == "" {
		return "", nil
	}
	if err := env.Validate(); err != nil {
		return "", err
	}
	merged := map[string]string{cliVariable: path}
	for key, v := range env {
		merged[key] = v
	}
	data, err := json.Marshal(merged)
	return string(data), err
}

func alive(pid int) bool {
	return pid > 1 && !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}
