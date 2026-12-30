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

	"golang.org/x/sys/unix"
	"tapit/internal/agents"
	"tapit/internal/lifecycle"
	"tapit/internal/platform/launchagent"
)

var errConflict = errors.New("an existing Codex environment or another Tapit Dock registration is present; left it unchanged")
var errPrivate = errors.New("finish your work and quit Codex Desktop normally before connecting or disconnecting")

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
	Version      string `json:",omitempty"`
	Build        string `json:",omitempty"`
	Phase        string
	Boot         int64
	Job, Service int
	Generation   string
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

// A registered selector makes a future Desktop launch eligible. No server
// is expected until the user opens Desktop (or explicitly runs connect).
func (d dock) waitReady(ctx context.Context, generation string) error {
	stop := time.Now().Add(22 * time.Second)
	for time.Now().Before(stop) && pause(ctx, 150*time.Millisecond) {
		r, err := readRecord[progress](d.file("status.json"))
		if err != nil || r.Generation != generation || r.Boot != bootTime() {
			continue
		}
		switch r.Phase {
		case "registered":
			if d.bridgeActive() {
				return nil
			}
		case "conflict":
			return errConflict
		case "ready", "private", "reopen-needed":
			return errors.New("the previous Codex worker is still active. Quit Desktop and run tapit plugins restart codex")
		}
	}
	return errors.New("could not register the Codex Desktop CLI. Check Background Items and the installed Tapit version")
}

func (d dock) stage(ctx context.Context, s dockPlan) error {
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
	if !bridgeSocketFree(ctx, s.Socket) {
		return errors.New("default socket in use; supply --socket to attach to an existing service")
	}
	if addr, err := d.address(); err != nil || addr != "" {
		return errConflict
	}
	if addr, err := d.bridgeAddress(); err != nil || addr != "" {
		return errConflict
	}
	if _, loaded, err := d.lookupJob(label); err != nil || loaded {
		return errConflict
	}
	if err := os.MkdirAll(filepath.Dir(d.plist), 0700); err != nil {
		return err
	}
	if err := d.clearRollback(); err != nil {
		return err
	}
	if err := os.Mkdir(d.dir, 0700); err != nil {
		return err
	}
	complete := false
	defer func() {
		if !complete {
			_ = d.cleanFiles(false)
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

// A first connection can fail after Desktop has inherited CODEX_CLI_PATH
// (for example, because the selected folder isn't a native project). Remove
// all grants and the login item, but keep that executable usable as a plain
// pass-through for the remainder of this Desktop launch.
func (d dock) cleanFiles(keepEntry bool) error {
	if keepEntry {
		build, err := lifecycle.Digest(d.file("codex"))
		if err != nil {
			return err
		}
		r, err := readRecord[progress](d.file("status.json"))
		if err != nil || r.Build != build || r.Service != 0 {
			return errConflict
		}
		if err = atomicRecord(d.file("status.json"), progress{Phase: "passthrough", Build: build}); err != nil {
			return err
		}
	}
	names := []string{"diagnostic.json", "peer.json", "resume.json", "upgrade.json", "plan.json", "tapit"}
	if !keepEntry {
		names = append(names, "codex", "status.json")
	}
	for _, name := range names {
		if err := os.Remove(d.file(name)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if keepEntry {
		return nil
	}
	return os.Remove(d.dir)
}

func (d dock) clearRollback() error {
	if _, err := os.Lstat(d.dir); os.IsNotExist(err) {
		return nil
	}
	if !privateDir(d.dir) {
		return errConflict
	}
	files, err := os.ReadDir(d.dir)
	if err != nil || len(files) != 2 || files[0].Name() != "codex" || files[1].Name() != "status.json" {
		return errConflict
	}
	if lifecycle.Regular(d.file("status.json")) != nil {
		return errConflict
	}
	r, err := readRecord[progress](d.file("status.json"))
	if err != nil || r.Phase != "passthrough" {
		return errConflict
	}
	if digest, err := lifecycle.Digest(d.file("codex")); err != nil || digest != r.Build {
		return errConflict
	}
	return d.cleanFiles(false)
}

func installDock(ctx context.Context, a *Adapter, s settings) (err error) {
	d, err := newDock(a.Home)
	if err != nil {
		return err
	}
	if desktopPID() != 0 {
		return errPrivate
	}
	if err = d.stage(ctx, dockPlan{settings: s, Env: a.Env}); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, d.unload())
			if desktopPID() != 0 {
				err = errors.Join(err, errors.New("Desktop remains open. Quit it normally before retrying tapit connect codex"))
			}
		}
	}()
	if _, err = d.control("bootstrap", d.domain, d.plist); err != nil {
		return fmt.Errorf("register Codex Desktop launcher: %w", err)
	}
	if err = d.waitReady(ctx, s.Generation); err != nil {
		return err
	}
	if err = d.openAndWait(ctx, s, a.Env); err != nil {
		return err
	}
	// Do not expose the agent to paired devices until the signed server
	// has verified every requested project and available operation.
	return a.register(ctx, s)
}

func (d dock) openAndWait(ctx context.Context, s settings, env agents.LaunchEnv) error {
	if desktopPID() != 0 {
		return errPrivate
	}
	if !d.bridgeActive() || !bridgeSocketFree(ctx, s.Socket) {
		return errConflict
	}
	if err := openDesktop(d.file("codex"), env); err != nil {
		return err
	}
	deadline := time.Now().Add(38 * time.Second)
	for time.Now().Before(deadline) && pause(ctx, 150*time.Millisecond) {
		if _, ok := d.bridgePeer(s); ok {
			return nil
		}
	}
	return errors.New("Desktop did not connect to the shared App Server. Quit Desktop and check for a conflicting CLI or an unsupported Desktop version")
}

func resumeDock(ctx context.Context, a *Adapter, s settings) error {
	d, err := newDock(a.Home)
	if err != nil || !d.owns() {
		return errConflict
	}
	plan, err := d.readPlan()
	if err != nil || plan.Generation != s.Generation || plan.Socket != s.Socket {
		return errConflict
	}
	if err := plan.checkEnv(a.Env); err != nil {
		return err
	}
	if desktopPID() == 0 {
		pid, loaded, err := d.lookupJob(label)
		if err != nil {
			return err
		}
		if pid == 0 {
			if !loaded {
				_, err = d.control("bootstrap", d.domain, d.plist)
			} else {
				_, err = d.control("kickstart", d.domain+"/"+label)
			}
			if err != nil {
				return err
			}
		}
		if err = d.waitReady(ctx, s.Generation); err != nil {
			return err
		}
		if err = d.openAndWait(ctx, s, plan.Env); err != nil {
			return err
		}
	} else if _, ok := d.bridgePeer(s); !ok {
		return errPrivate
	}
	c, err := openManaged(ctx, a.Home, s)
	if err != nil {
		return err
	}
	c.shutdown()
	return nil
}

// The device daemon may only attach to a Desktop-owned server, even if
// the previous generation still has a socket open in the same directory.
func openManaged(ctx context.Context, home string, s settings) (*client, error) {
	d, err := newDock(home)
	if err != nil || !privateDir(d.home) || !privateDir(d.dir) || !d.owns() {
		return nil, errUnavailable
	}
	p, ok := d.bridgePeer(s)
	if !ok || !d.bridgeActive() {
		return nil, errUnavailable
	}
	// Recheck process ancestry on each RPC, including outstanding streams.
	// Avoid running launchctl or rediscovering the GUI for every message.
	s.attached = func() bool {
		return serverChild(p.Parent, p.Server) && serverChild(p.Server, p.Relay) && bridgeUI(p.Desktop, p.Parent)
	}
	return bridgeClient(ctx, s, p.Server)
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
	if err := errors.Join(d.withdraw(), d.unpublishBridge()); err != nil {
		return err
	}
	deadline := time.Now().Add(12 * time.Second)
	for {
		r, _ := readRecord[progress](d.file("status.json"))
		if r.Boot != bootTime() || !alive(r.Job) && !alive(r.Service) {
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
	_, entryErr := os.Lstat(d.file("codex"))
	return d.cleanFiles(desktopPID() != 0 && entryErr == nil)
}
func removeDock(ctx context.Context, a *Adapter, s settings) error {
	d, err := newDock(a.Home)
	if err != nil || !d.owns() {
		return errConflict
	}
	if desktopPID() != 0 {
		return errPrivate
	}
	plan, err := d.readPlan()
	if err != nil || plan.Generation != s.Generation || s.Socket != plan.Socket {
		return errConflict
	}
	unlock, err := workLock(s.Socket, unix.LOCK_EX)
	if err != nil {
		return errBusy
	}
	defer unlock()
	r, err := d.upgradeProgress(s.Generation)
	if err != nil {
		return err
	}
	pid, _, err := d.lookupJob(label)
	if err != nil || pid != 0 && pid != r.Job {
		return errConflict
	}
	// A pre-0.3 worker may still own live tasks during a staged upgrade.
	if pid != 0 && r.legacyReady() {
		err = verifyRestart(ctx, desktopPID, func() ([]string, error) {
			return d.probe(ctx, plan, r, true)
		}, d.unload)
	} else {
		if !bridgeSocketFree(ctx, s.Socket) || alive(r.Service) || desktopPID() != 0 {
			return errBusy
		}
		err = d.unload()
	}
	if err != nil {
		return err
	}
	return os.Remove(a.path())
}

func DockStatus(home string) string {
	d, err := newDock(home)
	if err != nil || !d.owns() {
		return ""
	}
	r, err := readRecord[progress](d.file("status.json"))
	if err != nil || r.Boot != bootTime() {
		return "offline"
	}
	if r.Phase == "conflict" {
		return "conflict"
	}
	if !alive(r.Job) || d.jobPID(label) != r.Job {
		return "offline"
	}
	if r.Phase != "registered" {
		if r.legacyReady() {
			return "restart-required"
		}
		return r.Phase
	}
	if !d.bridgeActive() {
		return "conflict"
	}
	desktop := desktopPID()
	if desktop == 0 {
		return "waiting-for-desktop"
	}
	cfg, err := (&Adapter{Home: home}).config()
	if err != nil || cfg.Generation != r.Generation {
		return "conflict"
	}
	p, ok := d.bridgePeer(cfg)
	if !ok {
		return d.privateStatus(r.Generation, desktop, r.Boot)
	}
	path, e := filepath.EvalSymlinks(cfg.Socket)
	if e != nil || !unixPeer(p.Relay, p.Server, path) {
		return "offline"
	}
	return "ready"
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
	// Lookup is also the preflight for CLI and component upgrades. Refuse
	// stale ownership and unsupported downgrades before replacing any files,
	// even if the previous login job is stopped.
	record, e := d.upgradeProgress(s.Generation)
	if e != nil {
		return "", "", e
	}
	active = "offline"
	if alive(record.Job) && d.jobPID(label) == record.Job {
		active = record.Version
	}
	if idle && active != "offline" {
		if DockStatus(home) != "ready" {
			return "", "", errBusy
		}
		c, e := openManaged(ctx, home, s)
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
