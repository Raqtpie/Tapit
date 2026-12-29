//go:build darwin && cgo

package codex

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"time"

	"golang.org/x/sys/unix"
	"tapit/internal/lifecycle"
	"tapit/internal/localipc"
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

// A failed automatic UI reopen in 0.2 left the same server running.
func (r progress) legacyReady() bool { return r.Phase == "ready" || r.Phase == "reopen-needed" }

// A successful initialize on the expected pathname is insufficient. Confirm
// the live peer is the registered job's actual child, also for a closed UI.
func (d dock) probe(ctx context.Context, p dockPlan, r progress, idle bool) ([]string, error) {
	if !r.legacyReady() || !serverChild(r.Job, r.Service) || d.jobPID(label) != r.Job {
		return nil, errBusy
	}
	if url, e := d.address(); e != nil || url != d.url {
		return nil, errBusy
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c, e := dialSocket(ctx, p.settings, func(ctx context.Context, path string) (net.Conn, error) {
		conn, err := localipc.DialContext(ctx, path)
		if err != nil {
			return nil, err
		}
		if pid, err := bridgeConnectionPID(conn); err != nil || pid != r.Service {
			conn.Close()
			return nil, errBusy
		}
		return conn, nil
	})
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

// RestartWorker activates the staged login registration in the foreground.
// Only this explicit command can stop a live worker for an upgrade. It
// never opens or closes Desktop or starts an App Server.
func RestartWorker(ctx context.Context, home, build string) error {
	d, e := newDock(home)
	if e != nil {
		return errConflict
	}
	return d.restartWorker(ctx, build, desktopPID)
}

func (d dock) restartWorker(ctx context.Context, build string, desktop func() int) error {
	p, e := d.upgradePlan()
	if e != nil {
		return e
	}
	r, e := d.upgradeProgress(p.Generation)
	if e != nil {
		return e
	}
	if e = checkWorkerBuild(d.binary, build); e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	if desktop() != 0 {
		return errDesktopOpen
	}
	unlock, e := workLock(p.Socket, unix.LOCK_EX)
	if e != nil {
		return errBusy
	}
	defer unlock()
	u := newUpgrade(r, build)
	if e = d.stopIdle(ctx, p, r, &u, desktop); e != nil {
		return e
	}
	// Once TERM is accepted, finish starting the replacement even if the
	// command receives an interrupt. The recovery wait has its own deadline.
	next, e := d.startReplacement(context.WithoutCancel(ctx), &u, desktop)
	if e != nil {
		return errors.Join(errors.New("could not verify the Codex Desktop registration. Check tapit status"), e, u.save(d, "restart-failed"))
	}
	u.Worker, u.Server = next.Job, next.Service
	return u.save(d, "completed")
}

func checkWorkerBuild(path, build string) error {
	if sum, e := lifecycle.Digest(path); e != nil || sum != build {
		return errors.New("use the Tapit CLI that staged the Codex integration, or run tapit plugins upgrade codex first")
	}
	return nil
}

func (d dock) checkActivation(ctx context.Context, socket string, legacy bool) error {
	if _, err := d.bridgeAddress(); err != nil {
		return err
	}
	if addr, err := d.address(); err != nil || legacy && addr != d.url {
		return errConflict
	}
	// Desktop may have exited while an independently launched App Server
	// is still listening. Only a proven legacy child may occupy the socket.
	if !legacy && !bridgeSocketFree(ctx, socket) {
		return errBusy
	}
	return nil
}

func (d dock) stopIdle(ctx context.Context, p dockPlan, r progress, u *upgrade, desktop func() int) error {
	pid, _, err := d.lookupJob(label)
	if err != nil {
		return err
	}
	if pid == 0 {
		if alive(r.Job) || alive(r.Service) {
			return errBusy
		}
	} else if pid != r.Job || !alive(pid) || !r.legacyReady() && r.Phase != "registered" {
		return errConflict
	}
	legacy := pid != 0 && r.legacyReady()
	stop := func() error {
		if err := d.checkActivation(ctx, p.Socket, legacy); err != nil {
			return err
		}
		if pid != 0 && !legacy && !d.bridgeActive() {
			return errConflict
		}
		u.Operator = os.Getpid()
		if err := u.save(d, "restarting"); err != nil {
			return err
		}
		actual, _, lookupErr := d.lookupJob(label)
		current, err := d.upgradeProgress(p.Generation)
		if lookupErr != nil || actual != pid || err != nil || current != r || !u.original(current) ||
			!d.owns() || legacy && !serverChild(r.Job, r.Service) || ctx.Err() != nil {
			return errors.Join(errBusy, u.save(d, "restart-required"))
		}
		if desktop() != 0 {
			return errors.Join(errDesktopOpen, u.save(d, "restart-required"))
		}
		if pid == 0 {
			return nil
		}
		if _, err = d.control("kill", "SIGTERM", d.domain+"/"+label); err != nil {
			return errors.Join(err, u.save(d, "restart-failed"))
		}
		return nil
	}
	if legacy {
		return verifyRestart(ctx, desktop, func() ([]string, error) { return d.probe(ctx, p, r, true) }, stop)
	}
	return stop()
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

// Only the legacy worker signals its own server. Never use kickstart -k,
// signal a PID read from disk, unload a job, or remove its registration.
func (d dock) startReplacement(ctx context.Context, u *upgrade, desktop func() int) (progress, error) {
	ctx, cancel := context.WithTimeout(ctx, 55*time.Second)
	defer cancel()
	for alive(u.OldWorker) || alive(u.OldServer) {
		if !pause(ctx, 200*time.Millisecond) {
			return progress{}, ctx.Err()
		}
	}
	pid, loaded, err := d.lookupJob(label)
	// launchd may briefly list the old job after the process has exited.
	for err == nil && pid != 0 && pid == u.OldWorker {
		if !pause(ctx, 200*time.Millisecond) {
			return progress{}, ctx.Err()
		}
		pid, loaded, err = d.lookupJob(label)
	}
	if err != nil {
		return progress{}, err
	}
	plan, err := d.upgradePlan()
	if err != nil || plan.Generation != u.Generation || u.Boot != bootTime() {
		return progress{}, errConflict
	}
	if err = checkWorkerBuild(d.binary, u.Build); err != nil {
		return progress{}, err
	}
	if pid == 0 {
		if err = d.checkActivation(ctx, plan.Socket, false); err != nil {
			return progress{}, err
		}
		if desktop() != 0 {
			return progress{}, errDesktopOpen
		}
		if loaded {
			_, err = d.control("kickstart", d.domain+"/"+label)
		} else {
			_, err = d.control("bootstrap", d.domain, d.plist)
		}
		if err != nil {
			return progress{}, err
		}
	}
	if err = d.waitReady(ctx, u.Generation); err != nil {
		return progress{}, err
	}
	r, err := readRecord[progress](d.file("status.json"))
	if err != nil || !u.replaced(r) || !d.bridgeActive() {
		return progress{}, errConflict
	}
	return r, nil
}
