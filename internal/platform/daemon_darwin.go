//go:build darwin

package platform

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"tapit/internal/daemon"
	"tapit/internal/platform/launchagent"
)

const autoInstallDaemon = true

type launchdManager struct {
	run       func(context.Context, io.Writer, string, ...string) error
	reachable func(context.Context, string, string) bool
}

func newServiceManager() ServiceManager {
	return launchdManager{run: serviceCommand, reachable: daemon.Reachable}
}

type daemonJob struct {
	home, dir, exe, plist, domain string
}

func newDaemonJob(home string) (daemonJob, error) {
	user, err := os.UserHomeDir()
	if err != nil || os.Getuid() == 0 || !filepath.IsAbs(home) || !filepath.IsAbs(user) {
		return daemonJob{}, errors.New("a regular user and absolute Tapit profile are required")
	}
	dir := filepath.Join(home, "daemon-service")
	return daemonJob{home, dir, filepath.Join(dir, "tapit"), filepath.Join(user, "Library", "LaunchAgents", daemonLabel+".plist"), "gui/" + strconv.Itoa(os.Getuid())}, nil
}

func (j daemonJob) job() launchagent.Job {
	return launchagent.Job{Label: daemonLabel, Executable: j.exe, Home: j.home, Command: "daemon", ExitTimeout: 15, Throttle: 5}
}

func (j daemonJob) manifest() []byte { return j.job().Manifest() }

func (j daemonJob) owns() bool {
	return private(j.home, true) && private(j.dir, true) && j.job().Owns(j.plist)
}

func (j daemonJob) stage() error {
	return stageService(j.home, j.dir, j.exe, j.plist, j.manifest())
}

func (m launchdManager) loaded(ctx context.Context, j daemonJob) (bool, error) {
	err := m.run(ctx, nil, "/bin/launchctl", "print", j.domain+"/"+daemonLabel)
	if err == nil {
		return true, nil
	}
	// Only a missing service means unloaded. A deadline, cancellation or
	// failed lookup must not authorize removing a possibly running service.
	var exit interface{ ExitCode() int }
	if errors.As(err, &exit) && (exit.ExitCode() == 113 || exit.ExitCode() == 3) {
		return false, nil
	}
	return false, err
}

func (m launchdManager) stop(ctx context.Context, j daemonJob) error {
	if !j.owns() {
		return errForeign
	}
	loaded, err := m.loaded(ctx, j)
	if err != nil || !loaded {
		return err
	}
	if err = m.run(ctx, nil, "/bin/launchctl", "bootout", j.domain+"/"+daemonLabel); err != nil {
		if live, e := m.loaded(ctx, j); e != nil || live {
			return fmt.Errorf("stop daemon: %w", errors.Join(err, e))
		}
	}
	return ctx.Err()
}

func (m launchdManager) start(ctx context.Context, j daemonJob, listen string) error {
	if !j.owns() || !private(j.exe, false) {
		return errForeign
	}
	loaded, err := m.loaded(ctx, j)
	if err != nil {
		return err
	}
	if !loaded {
		if err := m.run(ctx, nil, "/bin/launchctl", "bootstrap", j.domain, j.plist); err != nil {
			return fmt.Errorf("load daemon: %w", err)
		}
	}
	wait, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	for wait.Err() == nil {
		if m.reachable(wait, j.home, listen) {
			if loaded, err := m.loaded(wait, j); err != nil {
				return err
			} else if loaded {
				return nil
			}
		}
		select {
		case <-wait.Done():
		case <-time.After(200 * time.Millisecond):
		}
	}
	return fmt.Errorf("daemon did not become ready; check the local health listener and macOS background items: %w", wait.Err())
}

func (m launchdManager) Install(ctx context.Context, home, listen string) (bool, error) {
	j, err := newDaemonJob(home)
	if err != nil {
		return false, err
	}
	if !validListener(listen) {
		return false, errors.New("daemon installation needs a fixed loopback health port")
	}
	if j.owns() {
		return false, m.start(ctx, j, listen)
	}
	loaded, err := m.loaded(ctx, j)
	if err != nil {
		return false, err
	}
	if _, e := os.Lstat(j.plist); !os.IsNotExist(e) || loaded {
		return false, errForeign
	}
	if m.reachable(ctx, "", listen) {
		return false, errors.New("the health port is already used by a foreground daemon, another profile or another local service")
	}
	if err = ctx.Err(); err != nil {
		return false, err
	}
	if err = j.stage(); err != nil {
		return false, err
	}
	if err = m.start(ctx, j, listen); err != nil {
		return false, errors.Join(err, m.Uninstall(context.WithoutCancel(ctx), home))
	}
	return true, nil
}

func (m launchdManager) Restart(ctx context.Context, home, listen string) error {
	j, err := newDaemonJob(home)
	if err != nil {
		return err
	}
	if !validListener(listen) {
		return errors.New("daemon restart needs a fixed loopback health port")
	}
	if !private(j.exe, false) {
		return errForeign
	}
	if err = m.stop(ctx, j); err != nil {
		return err
	}
	// bootout can return before the prior handler releases the health port.
	// Never accept the old process as confirmation of a version switch.
	until := time.Now().Add(15 * time.Second)
	for {
		loaded, err := m.loaded(ctx, j)
		if err != nil {
			return err
		}
		if !loaded && !m.reachable(ctx, home, listen) {
			break
		}
		if time.Now().After(until) {
			return errors.New("previous Tapit daemon still draining")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(130 * time.Millisecond):
		}
	}
	return m.start(ctx, j, listen)
}

func (m launchdManager) Uninstall(ctx context.Context, home string) error {
	j, err := newDaemonJob(home)
	if err != nil {
		return err
	}
	if _, e := os.Lstat(j.plist); os.IsNotExist(e) {
		loaded, err := m.loaded(ctx, j)
		if err != nil || !loaded {
			return err
		}
		return errForeign
	}
	if _, e := os.Lstat(j.exe); !os.IsNotExist(e) && !private(j.exe, false) {
		return errForeign
	}
	if err = m.stop(ctx, j); err != nil {
		return err
	}
	if !j.owns() {
		return errForeign
	}
	return removeService(j.plist, j.exe, j.dir)
}

func (m launchdManager) Status(ctx context.Context, home string) (string, error) {
	j, err := newDaemonJob(home)
	if err != nil {
		return ServiceUnsupported, err
	}
	if !j.owns() {
		if _, e := os.Lstat(j.plist); os.IsNotExist(e) {
			return ServiceNotInstalled, nil
		}
		return ServiceDifferentProfile, nil
	}
	loaded, err := m.loaded(ctx, j)
	if err != nil {
		return "", err
	}
	if !loaded {
		return ServiceUnloaded, nil
	}
	return ServiceLoaded, nil
}

func (m launchdManager) Logs(ctx context.Context, home string, out io.Writer) error {
	j, err := newDaemonJob(home)
	if err != nil {
		return err
	}
	if !j.owns() || !private(j.exe, false) {
		return errForeign
	}
	return m.run(ctx, out, "/usr/bin/log", "show", "--style", "compact", "--last", "15m",
		"--predicate", "processImagePath == "+strconv.Quote(j.exe))
}
