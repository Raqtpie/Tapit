//go:build darwin && cgo

package codex

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"tapit/internal/lifecycle"
	"tapit/internal/release"
)

// The login job only registers a CLI selector. It never starts App Server,
// launches Desktop, polls user activity or requests an application quit.
const cliVariable = "CODEX_CLI_PATH"

func (d dock) bridgeAddress() (string, error) {
	value, err := d.control("getenv", cliVariable)
	if err != nil || value != "" && value != d.file("codex") {
		return "", errConflict
	}
	local, err := d.control("getenv", localFlag)
	if err != nil || local != "" {
		return "", errConflict
	}
	return value, nil
}

func (d dock) publishBridge() error {
	if addr, err := d.address(); err != nil || addr != "" {
		return errConflict
	}
	path, err := d.bridgeAddress()
	if err != nil || path != "" {
		return err
	}
	if _, err = d.control("setenv", cliVariable, d.file("codex")); err != nil {
		return err
	}
	if path, err = d.bridgeAddress(); err != nil || path != d.file("codex") {
		return errConflict
	}
	return nil
}

func (d dock) unpublishBridge() error {
	path, err := d.control("getenv", cliVariable)
	if err == nil && path == d.file("codex") {
		_, err = d.control("unsetenv", cliVariable)
	}
	return err
}

// The registration binary can be staged for an upgrade while it is running.
// Its old inode may then have no path. Verify the installed job, actual PID,
// live dated registration and profile instead of relying on proc_pidpath.
func (d dock) bridgeActive() bool {
	r, err := readRecord[progress](d.file("status.json"))
	if err != nil || r.Phase != "registered" || r.Boot <= 0 || r.Boot != bootTime() ||
		r.Service != 0 || r.Job <= 1 || !d.owns() || d.jobPID(label) != r.Job {
		return false
	}
	plan, err := d.readPlan()
	if err != nil || plan.Generation != r.Generation {
		return false
	}
	path, err := d.bridgeAddress()
	if err != nil || path != d.file("codex") {
		return false
	}
	addr, err := d.address()
	return err == nil && addr == ""
}

// Use a real executable named codex. A staged CLI upgrade must not change
// the CLI used by a running Desktop until the user activates that upgrade.
func (d dock) installBridge(build string) error {
	name := d.file("codex")
	if info, err := os.Lstat(name); err == nil {
		if !info.Mode().IsRegular() || !bridgePrivate(info) || info.Mode()&0100 == 0 {
			return errConflict
		}
		current, err := lifecycle.Digest(name)
		if err != nil {
			return errConflict
		}
		if current == build {
			return nil
		}
		old, err := readRecord[progress](d.file("status.json"))
		if err != nil || old.Build != current || old.Service != 0 {
			return errConflict
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	tmp, err := os.MkdirTemp(d.dir, ".bridge-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	src := filepath.Join(tmp, "codex")
	if err := lifecycle.Copy(src, d.binary, build); err != nil {
		return err
	}
	return os.Rename(src, name)
}

func RunDock(ctx context.Context, home string) error {
	d, err := newDock(home)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil || exe != d.binary || !d.owns() || !privateDir(d.dir) || !privateDir(d.home) || d.jobPID(label) != os.Getpid() {
		return errConflict
	}
	p, err := d.readPlan()
	if err != nil {
		return err
	}
	build, err := lifecycle.Digest(d.binary)
	if err != nil {
		return err
	}
	r := progress{Version: release.Version, Build: build, Job: os.Getpid(), Generation: p.Generation, Boot: bootTime()}
	return d.registerDesktop(ctx, r)
}

func (d dock) registerDesktop(ctx context.Context, r progress) error {
	report := func(phase string) error {
		r.Phase = phase
		return atomicRecord(d.file("status.json"), r)
	}
	// Install our private entry before reporting this build. Otherwise
	// a conflict during an upgrade could lose the old entry's digest.
	if err := d.installBridge(r.Build); err != nil {
		return err
	}
	// Never overwrite a foreign selector or endpoint. A prior release's
	// exact owned URL may be retired.
	if _, err := d.bridgeAddress(); err != nil {
		return report("conflict")
	}
	if _, err := d.address(); err != nil {
		return report("conflict")
	}
	if err := d.withdraw(); err != nil {
		return err
	}
	if err := d.publishBridge(); err != nil {
		return errors.Join(d.unpublishBridge(), report("conflict"))
	}
	if err := report("registered"); err != nil {
		return errors.Join(err, d.unpublishBridge())
	}
	<-ctx.Done()
	return errors.Join(d.unpublishBridge(), report("stopped"))
}
