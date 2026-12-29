//go:build darwin && cgo

package codex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"golang.org/x/sys/unix"
	"tapit/internal/lifecycle"
	"tapit/internal/release"
)

// The maintenance lock serializes profile changes. Separately exclude new
// work sent by a paired device between the final idle read and server exit.
func workLock(socket string, mode int) (func(), error) {
	dir, err := os.Open(filepath.Join(filepath.Dir(socket), "codex-dock"))
	if err != nil {
		return nil, err
	}
	if err = unix.Flock(int(dir.Fd()), mode|unix.LOCK_NB); err != nil {
		dir.Close()
		return nil, err
	}
	return func() { _ = dir.Close() }, nil
}

func lockDispatch(socket string) (func(), error) { return workLock(socket, unix.LOCK_SH) }

// A successful initialize on the expected pathname is insufficient. Confirm
// the live peer is the registered job's actual child, also for a closed UI.
func (d dock) probe(ctx context.Context, p dockPlan, r progress, idle bool) ([]string, error) {
	if r.Phase != "ready" || !serverChild(r.Job, r.Service) || d.jobPID(label) != r.Job {
		return nil, errBusy
	}
	if url, e := d.address(); e != nil || url != d.url {
		return nil, errBusy
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c, e := dial(ctx, p.settings)
	if e != nil {
		return nil, errBusy
	}
	defer c.shutdown()
	path, e := filepath.EvalSymlinks(p.Socket)
	if e != nil || !unixPeer(os.Getpid(), r.Service, path) {
		return nil, errBusy
	}
	var ids []string
	if idle {
		ids, e = c.idle(ctx, nil)
	} else {
		ids, e = c.loadedIDs(ctx)
	}
	if e != nil || ctx.Err() != nil || !c.connected() || !serverChild(r.Job, r.Service) {
		return nil, errBusy
	}
	return ids, nil
}

var errDesktopOpen = errors.New("quit Codex Desktop before running tapit plugins restart codex in Terminal")

// RestartWorker is a foreground operation. Only this explicit command can
// stop a live worker for an upgrade. It never opens or closes Desktop.
func RestartWorker(ctx context.Context, home, build string) error {
	d, e := newDock(home)
	if e != nil || !privateDir(home) || !d.owns() {
		return errConflict
	}
	p, e := d.readPlan()
	if e != nil {
		return e
	}
	cfg, e := (&Adapter{Home: home}).config()
	if e != nil || !cfg.Managed || cfg.Generation != p.Generation || cfg.Socket != p.Socket {
		return errConflict
	}
	r, e := readRecord[progress](d.file("status.json"))
	if e != nil || r.Boot <= 0 || r.Boot != bootTime() || r.Generation != p.Generation || r.Phase != "ready" {
		return errBusy
	}
	if e = checkWorkerBuild(d.binary, build, r.Version); e != nil {
		return e
	}
	if desktopPID() != 0 {
		return errDesktopOpen
	}
	unlock, e := workLock(p.Socket, unix.LOCK_EX)
	if e != nil {
		return errBusy
	}
	defer unlock()
	u := newUpgrade(r, build)
	if e = d.stopIdle(ctx, p, r, &u, desktopPID); e != nil {
		return e
	}
	// Once TERM is accepted, finish starting the replacement even if the
	// command receives an interrupt. The recovery wait has its own deadline.
	next, e := d.startReplacement(context.WithoutCancel(ctx), p, &u)
	if e != nil {
		return errors.Join(errors.New("could not verify the replacement Codex worker. Check tapit status"), e, u.save(d, "restart-failed"))
	}
	u.Worker, u.Server = next.Job, next.Service
	return u.save(d, "completed")
}

func checkWorkerBuild(path, build, active string) error {
	if e := release.CheckUpgrade(active, release.Version); e != nil {
		return e
	}
	if sum, e := lifecycle.Digest(path); e != nil || sum != build {
		return errors.New("use the Tapit CLI that staged the Codex worker, or run tapit plugins upgrade codex first")
	}
	return nil
}

func (d dock) stopIdle(ctx context.Context, p dockPlan, r progress, u *upgrade, desktop func() int) error {
	return verifyRestart(ctx, desktop, func() ([]string, error) { return d.probe(ctx, p, r, true) }, func() error {
		current, e := readRecord[progress](d.file("status.json"))
		if e != nil || !u.original(current) || current.Phase != "ready" || !d.owns() || d.jobPID(label) != r.Job || !serverChild(r.Job, r.Service) {
			return errConflict
		}
		u.Operator = os.Getpid()
		if e = u.save(d, "restarting"); e != nil {
			return e
		}
		if ctx.Err() != nil || desktop() != 0 {
			return errors.Join(errBusy, u.save(d, "restart-required"))
		}
		if _, e = d.control("kill", "SIGTERM", d.domain+"/"+label); e != nil {
			return errors.Join(e, u.save(d, "restart-failed"))
		}
		return nil
	})
}

// Never wait for a busy session to become idle. Only proceed when the
// current request sees the same idle thread set twice and no desktop.
func verifyRestart(ctx context.Context, desktop func() int, probe func() ([]string, error), stop func() error) error {
	var last []string
	for n := 0; n < 2; n++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if desktop() != 0 {
			return errDesktopOpen
		}
		ids, e := probe()
		if e != nil {
			return e
		}
		if n > 0 && !slices.Equal(last, ids) {
			return errBusy
		}
		last = ids
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if desktop() != 0 {
		return errDesktopOpen
	}
	return stop()
}

// Only the original worker signals its own server. Never use kickstart -k,
// signal a PID read from disk, unload the job, or remove its registration.
func (d dock) startReplacement(ctx context.Context, p dockPlan, u *upgrade) (progress, error) {
	ctx, cancel := context.WithTimeout(ctx, 55*time.Second)
	defer cancel()
	var r progress
	var lastStart time.Time
	for pause(ctx, 200*time.Millisecond) {
		if alive(u.OldWorker) || alive(u.OldServer) {
			continue
		}
		if !d.owns() || u.Boot != bootTime() {
			return r, errConflict
		}
		if time.Since(lastStart) > 5*time.Second && d.jobPID(label) == 0 {
			lastStart = time.Now()
			_, _ = d.control("kickstart", d.domain+"/"+label)
		}
		r, _ = readRecord[progress](d.file("status.json"))
		if u.replaced(r) {
			if _, e := d.probe(ctx, p, r, false); e == nil {
				return r, nil
			}
		}
	}
	return r, errUnavailable
}
