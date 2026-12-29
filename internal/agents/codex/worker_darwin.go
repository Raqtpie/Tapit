//go:build darwin && cgo

package codex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"tapit/internal/lifecycle"
	"tapit/internal/release"
)

const shutdownGrace = 1500 * time.Millisecond

type worker struct {
	dock
	progress
	cfg  dockPlan
	last sample
}

func (w *worker) report(phase string) {
	w.Phase = phase
	_ = atomicRecord(w.file("status.json"), w.progress)
}
func (w *worker) before(ctx context.Context, old handoff, wasPublished bool) bool {
	pid := desktopPID()
	if pid == 0 {
		return false
	}
	if wasPublished && pid > 0 && len(backends(pid)) == 0 {
		return false
	}
	w.Restore = "no-clean-handoff"
	if old.eligible(w.Boot, w.Generation) && pid > 0 && !wasPublished {
		w.Restore = "waiting-for-desktop"
		// The system can restore Desktop before starting Dock. Allow time for
		// its private child to start, then vet the original process again.
		for i := 0; i < 44 && ctx.Err() == nil; i++ {
			if desktopPID() != pid {
				break
			}
			if len(backends(pid)) == 0 {
				pause(ctx, 450*time.Millisecond)
				continue
			}
			err := quitAndWait(pid, true)
			if errors.Is(err, errStarting) {
				pause(ctx, 450*time.Millisecond)
				continue
			}
			if err == nil {
				w.Restore = "reopening"
				return true
			}
			w.Restore = "guarded"
			break
		}
	}
	w.report("private")
	for desktopPID() != 0 && pause(ctx, 450*time.Millisecond) {
	}
	return false
}

func (w *worker) setSample(s sample) {
	w.last = s
	if w.IdleCount != len(s.threads) {
		w.IdleCount = len(s.threads)
		w.Idle = w.IdleCount > 0
		w.report(w.Phase)
	}
}

func (w *worker) sampleIdle(ctx context.Context, c *client, scope []project) {
	t, stop := context.WithTimeout(ctx, 1800*time.Millisecond)
	defer stop()
	ids, err := c.idle(t, scope)
	if err != nil || len(ids) == 0 {
		w.setSample(w.last.afterFailure(ctx, err, shutdownGrace))
		return
	}
	pid := desktopPID()
	if desktopPrivate(pid, w.progress, w.cfg.Socket) {
		w.setSample(sample{})
		return
	}
	w.setSample(w.last.observe(ids, pid > 0, time.Now()))
}

func (w *worker) launch(ctx context.Context, reopen bool) (restart bool) {
	w.Service = 0
	w.report("starting")
	if c, e := dial(ctx, w.cfg.settings); e == nil {
		c.shutdown()
		w.report("conflict")
		return false
	}
	server := w.cfg.serverCommand(w.home)
	if err := server.Start(); err != nil {
		w.report("failed")
		return false
	}
	w.Service = server.Process.Pid
	w.report("starting")
	done := make(chan struct{})
	go func() { _ = server.Wait(); close(done) }()
	var client *client
	var opened bool
	defer func() {
		if ctx.Err() != nil && opened {
			_ = atomicRecord(w.file("resume.json"), w.last.save(w.Boot, w.Generation, time.Now()))
		}
		_ = w.withdraw()
		if client != nil {
			client.shutdown()
		}
		if !opened && ctx.Err() == nil && w.Phase != "conflict" {
			w.report("failed")
		}
		select {
		case <-done:
		default:
			// Only signal our own service. Never forcibly terminate active work.
			requestServerStop(server)
			select {
			case <-done:
			case <-time.After(10 * time.Second):
			}
		}
		if reopen && !opened && ctx.Err() == nil && desktopPID() == 0 {
			_ = openDesktop("", false, nil)
		}
	}()
	deadline := time.Now().Add(18 * time.Second)
	for time.Now().Before(deadline) && pause(ctx, 120*time.Millisecond) {
		select {
		case <-done:
			return true
		default:
		}
		c, err := dial(ctx, w.cfg.settings)
		if err != nil {
			continue
		}
		var list page[string]
		if c.call(ctx, "thread/loaded/list", object{"limit": 1}, &list) != nil || list.Data == nil {
			c.shutdown()
			continue
		}
		client = c
		break
	}
	if client == nil {
		return ctx.Err() == nil
	}
	if pid := desktopPID(); pid != 0 && (pid < 0 || len(backends(pid)) > 0) {
		w.report("private")
		return true
	}
	if err := w.publish(); err != nil {
		w.report("conflict")
		return false
	}
	opened = true
	w.report("ready")
	if reopen && desktopPID() == 0 {
		if err := openDesktop(w.url, false, w.cfg.Env); err != nil {
			w.report("reopen-needed")
		} else {
			w.Restore = "reopened"
			w.report("ready")
		}
	}
	ticker := time.NewTicker(1600 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-done:
			// The service and worker may receive TERM in either order at logout.
			if !pause(ctx, shutdownGrace) {
				return false
			}
			w.setSample(sample{})
			w.report("recovering")
			return true
		case <-ticker.C:
			cfg, err := readRecord[settings](filepath.Join(w.home, "codex.json"))
			if err != nil || cfg.Generation != w.Generation || (!cfg.DiscoverProjects && len(cfg.Projects) == 0) || !cfg.Managed || cfg.Socket != w.cfg.Socket {
				w.setSample(sample{})
				continue
			}
			if !client.connected() {
				next, e := dial(ctx, cfg)
				if e != nil {
					w.setSample(w.last.afterFailure(ctx, errIdleInterrupted, shutdownGrace))
					continue
				}
				client.shutdown()
				client = next
			}
			scope := cfg.Projects
			if cfg.DiscoverProjects {
				probe, cancel := context.WithTimeout(ctx, 1800*time.Millisecond)
				scope, err = client.projectScope(probe)
				cancel()
				if err != nil || len(scope) == 0 {
					w.setSample(sample{})
					continue
				}
			}
			w.sampleIdle(ctx, client, scope)
		}
	}
}

// RunDock runs only from the binary installed for this profile. It owns the
// server independently of the desktop window and the phone connection.
func RunDock(ctx context.Context, home string) error {
	d, err := newDock(home)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil || exe != d.binary || !d.owns() || !privateDir(d.dir) || !privateDir(d.home) {
		return errConflict
	}
	s, err := d.readPlan()
	if err != nil {
		return err
	}
	build, err := lifecycle.Digest(d.binary)
	if err != nil {
		return err
	}
	w := worker{dock: d, cfg: s, progress: progress{Version: release.Version, Build: build, Job: os.Getpid(), Generation: s.Generation, Boot: bootTime()}}
	old, _ := readRecord[handoff](w.file("resume.json"))
	if err = atomicRecord(w.file("resume.json"), handoff{}); err != nil {
		return err
	}
	addr, err := d.address()
	if err != nil {
		w.report("conflict")
		return nil
	}
	wasPublished := addr == w.url
	if wasPublished {
		if err = d.withdraw(); err != nil {
			return err
		}
	}
	w.report("checking")
	for ctx.Err() == nil {
		reopen := w.before(ctx, old, wasPublished)
		old = handoff{}
		if ctx.Err() != nil {
			break
		}
		if !w.launch(ctx, reopen) {
			break
		}
		wasPublished = w.Phase == "recovering"
		if !pause(ctx, 1200*time.Millisecond) {
			break
		}
	}
	if ctx.Err() != nil {
		w.report("stopped")
	}
	return nil
}
