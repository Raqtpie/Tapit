//go:build darwin && cgo

package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	"tapit/internal/agents"
	"tapit/internal/platform/launchagent"
)

var errConflict = errors.New("an existing Codex environment or another Tapit Dock registration is present; left it unchanged")
var errPrivate = errors.New("Desktop is already running privately; quit it normally or, after finishing work, run connect codex with --reopen")

type dock struct {
	home, dir, binary, plist, domain, url string
	control                               func(...string) (string, error)
}

// Keep launch-only values outside codex.json, the adapter's live binding.
type dockPlan struct {
	settings
	Env agents.LaunchEnv `json:"env,omitempty"`
}

func (d dock) readPlan() (dockPlan, error) {
	path := d.file("plan.json")
	f, err := os.Lstat(path)
	if err != nil || !f.Mode().IsRegular() || f.Mode().Perm()&0077 != 0 || !privateDir(d.dir) {
		return dockPlan{}, errConflict
	}
	p, err := readRecord[dockPlan](path)
	if err != nil || !p.Managed || p.Socket != DefaultSocket(d.home) || p.Generation == "" {
		return dockPlan{}, errConflict
	}
	if err = p.Env.Validate(); err != nil {
		return dockPlan{}, err
	}
	return p, nil
}

// Omitting --env when reconnecting keeps the saved environment. Explicit
// changes use the same disconnect-first policy as project grants.
func (p dockPlan) checkEnv(requested agents.LaunchEnv) error {
	if len(requested) > 0 && !maps.Equal(p.Env, requested) {
		return errors.New("Codex is already connected with a different environment; disconnect before changing it")
	}
	return nil
}

type progress struct {
	Version        string `json:",omitempty"`
	Build          string `json:",omitempty"`
	IdleCount      int
	Phase, Restore string
	Idle           bool
	Boot           int64
	Job, Service   int
	Generation     string
}

func (d dock) file(name string) string { return filepath.Join(d.dir, name) }
func (d dock) job() launchagent.Job {
	return launchagent.Job{Label: label, Executable: d.binary, Home: d.home, Command: "__codex-dock",
		RestartOnFailure: true, ExitTimeout: 20, Throttle: 4}
}
func (d dock) manifest() []byte { return d.job().Manifest() }
func (d dock) owns() bool       { return d.job().Owns(d.plist) }
func privateDir(path string) bool {
	f, err := os.Lstat(path)
	return err == nil && f.IsDir() && f.Mode().Perm()&0077 == 0
}
func createFile(name string, mode os.FileMode, source io.Reader) error {
	f, err := os.OpenFile(name, os.O_EXCL|os.O_CREATE|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, source)
	err = errors.Join(err, f.Close())
	if err != nil {
		_ = os.Remove(name)
	}
	return err
}
func atomicRecord(name string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(name), ".record-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(raw)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), name)
}
func readRecord[T any](name string) (T, error) {
	var v T
	raw, err := os.ReadFile(name)
	if err != nil {
		return v, err
	}
	err = json.Unmarshal(raw, &v)
	return v, err
}
func pause(ctx context.Context, dur time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(dur):
		return true
	}
}

func (d dock) waitReady(ctx context.Context, generation string) error {
	stop := time.Now().Add(27 * time.Second)
	for time.Now().Before(stop) && pause(ctx, 150*time.Millisecond) {
		r, err := readRecord[progress](d.file("status.json"))
		if err != nil || r.Generation != generation || r.Boot != bootTime() {
			continue
		}
		switch r.Phase {
		case "ready":
			if url, e := d.address(); e == nil && url == d.url {
				return nil
			}
		case "private":
			if desktopPID() != 0 {
				return errPrivate
			}
		case "conflict":
			return errConflict
		case "failed":
			return errors.New("could not start the bundled App Server")
		}
	}
	return errors.New("Dock service did not become ready; check Background Items and the installed Desktop version")
}
func (d dock) stage(s dockPlan) error {
	manifest := d.manifest()
	if len(manifest) == 0 {
		return errConflict
	}
	if !privateDir(d.home) || len(s.Socket) > 100 || strings.ContainsAny(s.Socket, ":?#%\\\n\r") {
		return errors.New("use a private Tapit home with a short path and no URL delimiters")
	}
	if _, err := os.Lstat(d.plist); !os.IsNotExist(err) {
		return errConflict
	}
	if _, err := os.Lstat(s.Socket); !os.IsNotExist(err) {
		return errors.New("default socket in use; supply --socket to attach to an existing service")
	}
	if addr, err := d.address(); err != nil || addr != "" {
		return errConflict
	}
	if _, err := d.control("print", d.domain+"/"+label); err == nil {
		return errConflict
	}
	if err := os.MkdirAll(filepath.Dir(d.plist), 0700); err != nil {
		return err
	}
	if err := os.Mkdir(d.dir, 0700); err != nil {
		return err
	}
	complete := false
	defer func() {
		if !complete {
			_ = d.cleanFiles()
		}
	}()
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	src, err := os.Open(exe)
	if err != nil {
		return err
	}
	defer src.Close()
	if err = createFile(d.binary, 0700, src); err != nil {
		return err
	}
	if err = atomicRecord(d.file("plan.json"), s); err != nil {
		return err
	}
	if err = createFile(d.plist, 0600, bytes.NewReader(manifest)); err != nil {
		return err
	}
	complete = true
	return nil
}
func (d dock) cleanFiles() error {
	for _, name := range []string{"status.json", "resume.json", "upgrade.json", "plan.json", "tapit"} {
		if err := os.Remove(d.file(name)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return os.Remove(d.dir)
}

func installDock(ctx context.Context, a *Adapter, s settings) (err error) {
	d, err := newDock(a.Home)
	if err != nil {
		return err
	}
	pid := desktopPID()
	if pid < 0 || pid > 0 && !a.Reopen {
		return errPrivate
	}
	if err = d.stage(dockPlan{settings: s, Env: a.Env}); err != nil {
		return err
	}
	closed := false
	defer func() {
		if err == nil {
			return
		}
		err = errors.Join(err, d.unload())
		if closed && desktopPID() == 0 {
			err = errors.Join(err, openDesktop("", true, nil))
		}
	}()
	if pid > 0 {
		if err = quitAndWait(pid, false); err != nil {
			return err
		}
		closed = true
	}
	if _, err = d.control("bootstrap", d.domain, d.plist); err != nil {
		return fmt.Errorf("register Dock worker: %w", err)
	}
	if err = d.waitReady(ctx, s.Generation); err != nil {
		return err
	}
	// Enable phone commands only after the shared service confirms every root.
	if err = a.register(ctx, s); err != nil {
		return err
	}
	if err = openDesktop(d.url, true, a.Env); err != nil {
		_ = os.Remove(a.path())
		return err
	}
	return nil
}

func resumeDock(ctx context.Context, a *Adapter, s settings) error {
	d, err := newDock(a.Home)
	if err != nil || !d.owns() {
		return errConflict
	}
	plan, err := d.readPlan()
	if err != nil {
		return err
	}
	if plan.Generation != s.Generation {
		return errConflict
	}
	if err = plan.checkEnv(a.Env); err != nil {
		return err
	}
	r, _ := readRecord[progress](d.file("status.json"))
	pid := desktopPID()
	if pid < 0 {
		return errPrivate
	}
	if pid > 0 && (r.Phase == "private" || desktopPrivate(pid, r, s.Socket)) {
		if !a.Reopen {
			return errPrivate
		}
		if err = quitAndWait(pid, false); err != nil {
			return err
		}
	}
	if _, e := d.control("print", d.domain+"/"+label); e != nil {
		if _, err = d.control("bootstrap", d.domain, d.plist); err != nil {
			return err
		}
	}
	if err = d.waitReady(ctx, s.Generation); err != nil {
		return err
	}
	probe, err := dial(ctx, s)
	if err != nil {
		return err
	}
	probe.shutdown()
	if desktopPID() == 0 {
		return openDesktop(d.url, true, plan.Env)
	}
	return nil
}
func (d dock) unload() error {
	if !d.owns() {
		return errConflict
	}
	if _, err := d.control("bootout", d.domain+"/"+label); err != nil {
		if _, e := d.control("print", d.domain+"/"+label); e == nil {
			return err
		}
	}
	if err := d.withdraw(); err != nil {
		return err
	}
	deadline := time.Now().Add(12 * time.Second)
	for {
		r, _ := readRecord[progress](d.file("status.json"))
		if !alive(r.Job) && !alive(r.Service) {
			break
		}
		if time.Now().After(deadline) {
			return errors.New("waiting for shared service to drain; retry disconnect after it exits")
		}
		time.Sleep(130 * time.Millisecond)
	}
	if !d.owns() {
		return errConflict
	}
	if err := os.Remove(d.plist); err != nil {
		return err
	}
	return d.cleanFiles()
}
func removeDock(ctx context.Context, a *Adapter, s settings) error {
	d, err := newDock(a.Home)
	if err != nil || !d.owns() {
		return errConflict
	}
	pid := desktopPID()
	if pid < 0 {
		return errPrivate
	}
	r, _ := readRecord[progress](d.file("status.json"))
	reopen := false
	if r.Phase == "ready" || r.Phase == "reopen-needed" {
		c, err := dial(ctx, s)
		if err != nil {
			return errBusy
		}
		_, err = c.idle(ctx, nil)
		c.shutdown()
		if err != nil {
			return err
		}
		if pid > 0 && len(backends(pid)) != 0 {
			return errPrivate
		}
		if pid > 0 {
			if err = quitAndWait(pid, false); err != nil {
				return err
			}
			reopen = true
		}
	} else if r.Phase != "private" && alive(r.Service) {
		return errBusy
	}
	if err = d.unload(); err != nil {
		return err
	}
	if err = os.Remove(a.path()); err != nil {
		return err
	}
	if reopen {
		return openDesktop("", true, nil)
	}
	return nil
}
func DockStatus(home string) string {
	d, err := newDock(home)
	if err != nil || !d.owns() {
		return ""
	}
	record, err := readRecord[progress](d.file("status.json"))
	if err != nil || record.Boot != bootTime() || !alive(record.Job) {
		return "offline"
	}
	if record.Phase == "ready" {
		if url, e := d.address(); e != nil || url != d.url || !alive(record.Service) {
			return "offline"
		}
		if desktopPrivate(desktopPID(), record, DefaultSocket(home)) {
			return "private"
		}
	}
	return record.Phase
}

func managedWorker(ctx context.Context, home string, s settings, idle bool) (path, active string, err error) {
	d, e := newDock(home)
	if e != nil || !d.owns() || !privateDir(home) {
		return "", "", errConflict
	}
	plan, e := d.readPlan()
	if e != nil || plan.Generation != s.Generation || plan.Socket != s.Socket {
		return "", "", errConflict
	}
	record, _ := readRecord[progress](d.file("status.json"))
	if record.Generation == s.Generation && record.Boot == bootTime() && alive(record.Job) {
		active = record.Version
		if active == "" {
			return "", "", errConflict
		}
	} else {
		active = "offline"
	}
	if idle && active != "offline" {
		if DockStatus(home) != "ready" {
			return "", "", errBusy
		}
		c, e := dial(ctx, s)
		if e != nil {
			return "", "", errBusy
		}
		_, e = c.idle(ctx, nil)
		c.shutdown()
		if e != nil {
			return "", "", e
		}
	}
	return d.binary, active, nil
}
