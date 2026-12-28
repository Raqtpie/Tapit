//go:build linux || darwin

package platform

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Only daemon_linux.go binds these operations to systemd. The lifecycle and
// ownership checks can also run with a synthetic manager on the macOS builder.
type systemdManager struct {
	control, journal func(context.Context, io.Writer, ...string) error
	reachable        func(context.Context, string, string) bool
}

const unitName = daemonLabel + ".service"

type userUnit struct{ home, dir, exe, path string }

func unitFor(home string) (userUnit, error) {
	root, err := os.UserConfigDir()
	if err != nil {
		return userUnit{}, err
	}
	for _, p := range []string{home, root} {
		if !filepath.IsAbs(p) || filepath.Clean(p) != p || !utf8.ValidString(p) || strings.IndexFunc(p, unicode.IsControl) >= 0 {
			return userUnit{}, errors.New("a clean absolute service path is required")
		}
	}
	dir := filepath.Join(home, "daemon-service")
	return userUnit{home, dir, filepath.Join(dir, "tapit"), filepath.Join(root, "systemd", "user", unitName)}, nil
}

func (u userUnit) manifest() []byte {
	// systemd parses ExecStart itself, including % specifiers and $ variables.
	escape := strings.NewReplacer("\\", "\\\\", `"`, `\"`, "%", "%%", "$", "$$")
	return []byte(fmt.Sprintf(`[Unit]
Description=Tapit user daemon

[Service]
Type=exec
ExecStart="%s" --home "%s" daemon
Restart=always
RestartSec=5
TimeoutStopSec=15

[Install]
WantedBy=default.target
`, escape.Replace(u.exe), escape.Replace(u.home)))
}

func (u userUnit) owns() bool {
	if !private(u.home, true) || !private(u.dir, true) || !private(u.path, false) {
		return false
	}
	expected := u.manifest()
	f, err := os.Open(u.path)
	if err != nil {
		return false
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || st.Size() != int64(len(expected)) {
		return false
	}
	got, e := io.ReadAll(io.LimitReader(f, int64(len(expected)+1)))
	current, statErr := os.Lstat(u.path)
	return e == nil && statErr == nil && os.SameFile(current, st) && bytes.Equal(got, expected)
}

// A local unit may be shadowed by a transient/system-wide unit or changed by
// a drop-in. Check what the user manager actually resolved before any control.
func (m systemdManager) inspect(ctx context.Context, u userUnit, checkVacancy bool) (string, error) {
	_, err := os.Lstat(u.path)
	missing := os.IsNotExist(err)
	if missing && !checkVacancy {
		return ServiceNotInstalled, nil
	}
	if !missing && (!u.owns() || !private(u.exe, false)) {
		return ServiceDifferentProfile, nil
	}
	var buf bytes.Buffer
	if err = m.control(ctx, &buf, "show", "--all", "--property=LoadState,FragmentPath,DropInPaths,ActiveState", unitName); err != nil {
		return "", fmt.Errorf("query systemd user service: %w", err)
	}
	props := map[string]string{}
	for line := range strings.SplitSeq(strings.TrimSuffix(buf.String(), "\n"), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return "", errForeign
		}
		if _, exists := props[k]; exists {
			return "", errForeign
		}
		props[k] = v
	}
	if _, ok := props["DropInPaths"]; !ok || props["DropInPaths"] != "" {
		return ServiceDifferentProfile, nil
	}
	if missing && props["LoadState"] == "not-found" && props["FragmentPath"] == "" && props["ActiveState"] == "inactive" {
		return ServiceNotInstalled, nil
	}
	if missing || props["LoadState"] != "loaded" || props["FragmentPath"] != u.path {
		return ServiceDifferentProfile, nil
	}
	switch props["ActiveState"] {
	case "active", "reloading", "activating":
		return ServiceLoaded, nil
	case "inactive", "failed":
		return ServiceUnloaded, nil
	default:
		return "", errors.New("systemd user service is changing state")
	}
}

func (m systemdManager) Status(ctx context.Context, home string) (string, error) {
	u, err := unitFor(home)
	if err != nil {
		return "", err
	}
	return m.inspect(ctx, u, false)
}

func (m systemdManager) requireOwned(ctx context.Context, u userUnit) error {
	status, err := m.inspect(ctx, u, false)
	if err != nil {
		return err
	}
	if status != ServiceLoaded && status != ServiceUnloaded {
		return errForeign
	}
	return nil
}

func (m systemdManager) start(ctx context.Context, u userUnit, listen string, restart bool) error {
	if !validListener(listen) {
		return errors.New("daemon service needs a fixed loopback health port")
	}
	if err := m.requireOwned(ctx, u); err != nil {
		return err
	}
	action := []string{"enable", "--now", unitName}
	if restart {
		action = []string{"restart", unitName}
	}
	if err := m.control(ctx, nil, action...); err != nil {
		return err
	}
	wait, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	for {
		if m.reachable(wait, u.home, listen) {
			state, err := m.inspect(wait, u, false)
			if err != nil {
				return err
			}
			if state == ServiceLoaded {
				return nil
			}
		}
		select {
		case <-wait.Done():
			return fmt.Errorf("systemd user daemon did not become ready: %w", wait.Err())
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func (m systemdManager) Install(ctx context.Context, home, listen string) (bool, error) {
	if !validListener(listen) {
		return false, errors.New("daemon service needs a fixed loopback health port")
	}
	u, err := unitFor(home)
	if err != nil {
		return false, err
	}
	state, err := m.inspect(ctx, u, true)
	if err != nil {
		return false, err
	}
	switch state {
	case ServiceLoaded, ServiceUnloaded:
		return false, m.start(ctx, u, listen, false)
	case ServiceNotInstalled:
	default:
		return false, errForeign
	}
	if m.reachable(ctx, "", listen) {
		return false, errors.New("daemon health port is already in use")
	}
	if err = ctx.Err(); err != nil {
		return false, err
	}
	if err = stageService(u.home, u.dir, u.exe, u.path, u.manifest()); err != nil {
		return false, err
	}
	if err = m.control(ctx, nil, "daemon-reload"); err != nil {
		if u.owns() {
			return false, errors.Join(err, removeService(u.path, u.exe, u.dir))
		}
		return false, errors.Join(err, errForeign)
	}
	if err = m.start(ctx, u, listen, false); err != nil {
		return false, errors.Join(err, m.Uninstall(context.WithoutCancel(ctx), home))
	}
	return true, nil
}

func (m systemdManager) Restart(ctx context.Context, home, listen string) error {
	u, err := unitFor(home)
	if err != nil {
		return err
	}
	return m.start(ctx, u, listen, true)
}

func (m systemdManager) Uninstall(ctx context.Context, home string) error {
	u, err := unitFor(home)
	if err != nil {
		return err
	}
	if _, err = os.Lstat(u.path); os.IsNotExist(err) {
		return nil
	}
	if err = m.requireOwned(ctx, u); err != nil {
		return err
	}
	if err = m.control(ctx, nil, "disable", "--now", unitName); err != nil {
		return err
	}
	if !u.owns() {
		return errForeign
	}
	if err = removeService(u.path, u.exe, u.dir); err != nil {
		return err
	}
	return m.control(ctx, nil, "daemon-reload")
}

func (m systemdManager) Logs(ctx context.Context, home string, out io.Writer) error {
	u, err := unitFor(home)
	if err != nil {
		return err
	}
	if err = m.requireOwned(ctx, u); err != nil {
		return err
	}
	return m.journal(ctx, out, "_SYSTEMD_USER_UNIT="+unitName, "_EXE="+u.exe)
}
