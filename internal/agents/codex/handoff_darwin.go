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
)

type idleObservation struct {
	at      time.Time
	desktop int
	threads []string
}

func (a idleObservation) stable(b idleObservation) bool {
	elapsed := b.at.Sub(a.at)
	return !a.at.IsZero() && elapsed >= 3*time.Second && elapsed <= maxSampleAge &&
		a.desktop == b.desktop && a.desktop >= 0 && slices.Equal(a.threads, b.threads)
}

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

func (d dock) target(u *upgrade) (dockPlan, progress, error) {
	var p dockPlan
	r, err := readRecord[progress](d.file("status.json"))
	if err != nil || !u.original(r) || bootTime() != u.Boot || !d.owns() || !privateDir(d.home) {
		return p, r, errConflict
	}
	saved, e := readRecord[upgrade](d.file("upgrade.json"))
	if e != nil || saved.ID != u.ID || saved.Build != u.Build {
		return p, r, errConflict
	}
	cfg, e := (&Adapter{Home: d.home}).config()
	if e != nil || !cfg.Managed || cfg.Generation != u.Generation || cfg.Socket != DefaultSocket(d.home) {
		return p, r, errConflict
	}
	p, e = d.readPlan()
	if e != nil || p.Generation != u.Generation {
		return p, r, errConflict
	}
	return p, r, nil
}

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

func (d dock) observe(ctx context.Context, p dockPlan, r progress) (idleObservation, error) {
	ids, e := d.probe(ctx, p, r, true)
	if e != nil {
		return idleObservation{}, e
	}
	pid := desktopPID()
	if pid < 0 || (pid > 0 && !attachedDesktop(pid, r, p.Socket)) {
		return idleObservation{}, errBusy
	}
	return idleObservation{at: time.Now(), threads: ids, desktop: pid}, nil
}

func (d dock) awaitIdle(ctx context.Context, u *upgrade) error {
	var last idleObservation
	for ctx.Err() == nil {
		p, r, e := d.target(u)
		if e != nil {
			return e
		}
		now, e := d.observe(ctx, p, r)
		if e == nil && last.stable(now) {
			if unlock, err := lifecycle.Lock(d.home); err == nil {
				err = d.switchWorker(ctx, u, now)
				unlock()
				if !errors.Is(err, errBusy) {
					return err
				}
				now = idleObservation{}
			}
		}
		last = now
		if !pause(ctx, 4*time.Second) {
			break
		}
	}
	return ctx.Err()
}

func (d dock) switchWorker(ctx context.Context, u *upgrade, last idleObservation) error {
	release, err := workLock(DefaultSocket(d.home), unix.LOCK_EX)
	if err != nil {
		return errBusy
	}
	defer release()
	p, r, e := d.target(u)
	if e != nil {
		return e
	}
	if digest, e := lifecycle.Digest(d.binary); e != nil || digest != u.Build {
		return errConflict
	}
	now, e := d.observe(ctx, p, r)
	if e != nil || ctx.Err() != nil || now.desktop != last.desktop || !slices.Equal(now.threads, last.threads) || time.Since(last.at) > maxSampleAge {
		return errBusy
	}
	if e = u.save(d, "restarting"); e != nil {
		return e
	}
	outcome := liveHandoff{
		quit:    func(pid int) error { return quitDesktop(pid, 2) },
		replace: func() (progress, error) { return d.replaceIdle(ctx, p, u, r) },
		restore: func(current progress) bool { return d.restoreDesktop(ctx, p, current) },
	}
	phase := outcome.run(ctx, u, r, now.desktop)
	if err = u.save(d, phase); err != nil {
		return err
	}
	switch phase {
	case "completed":
		return nil
	case "restart-pending":
		return errBusy
	default:
		return errors.New("Codex handoff did not complete")
	}
}

// A declined quit is final. A late busy observation is retriable after
// reconnecting the previous desktop to the untouched service.
type liveHandoff struct {
	quit    func(int) error
	replace func() (progress, error)
	restore func(progress) bool
}

func (h liveHandoff) run(ctx context.Context, u *upgrade, old progress, pid int) string {
	u.DesktopRestored = false
	if ctx.Err() != nil || pid < 0 || !u.original(old) {
		return "restart-failed"
	}
	if pid > 0 {
		if e := h.quit(pid); e != nil {
			if errors.Is(e, errStarting) {
				return "restart-pending"
			}
			return "restart-failed"
		}
	}
	current, err := h.replace()
	phase := "restart-failed"
	if err == nil && u.replaced(current) {
		phase = "completed"
		u.Worker, u.Server = current.Job, current.Service
	} else if errors.Is(err, errBusy) && u.original(current) {
		phase = "restart-pending"
	}
	if pid > 0 && ctx.Err() == nil {
		u.DesktopRestored = h.restore(current)
		if !u.DesktopRestored && phase != "restart-failed" {
			return "reconnect-required"
		}
	}
	return phase
}

func (d dock) replaceIdle(ctx context.Context, p dockPlan, u *upgrade, r progress) (progress, error) {
	// Desktop may have taken several seconds to exit. Check the whole service
	// again, including loaded threads outside the paired device's grants.
	_, check, e := d.target(u)
	if e != nil {
		return r, e
	}
	if desktopPID() != 0 {
		return r, errBusy
	}
	if _, e = d.probe(ctx, p, check, true); e != nil {
		return r, errBusy
	}
	if ctx.Err() != nil || desktopPID() != 0 || d.jobPID(label) != r.Job || !serverChild(r.Job, r.Service) {
		return r, errBusy
	}
	if _, e = d.control("kill", "SIGTERM", d.domain+"/"+label); e != nil {
		return r, e
	}
	return d.startReplacement(ctx, p, u)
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

func (d dock) restoreDesktop(ctx context.Context, p dockPlan, r progress) bool {
	if r.Generation != p.Generation || r.Boot != bootTime() {
		return false
	}
	if _, e := d.probe(ctx, p, r, false); e != nil {
		return false
	}
	if desktopPID() == 0 {
		if e := openDesktop(d.url, false, p.Env); e != nil {
			return false
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	for pause(ctx, 450*time.Millisecond) {
		if attachedDesktop(desktopPID(), r, p.Socket) {
			return true
		}
	}
	return false
}
