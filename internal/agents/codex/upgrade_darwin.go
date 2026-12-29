//go:build darwin && cgo

package codex

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"tapit/internal/lifecycle"
	"tapit/internal/platform/launchagent"
	"tapit/internal/release"
)

// One login session, one registration, one pair of processes, one build.
// No launch environment, conversation IDs, or RPC payloads in this receipt.
type upgrade struct {
	ID, Generation, Version, Build string
	Boot                           int64
	OldWorker, OldServer           int
	Worker, Server                 int
	Phase                          string
	DesktopRestored                bool
	Updated                        time.Time
}

func (u upgrade) label() string { return label + ".upgrade." + u.ID }
func (u upgrade) original(r progress) bool {
	return u.Boot > 0 && u.Generation != "" && u.Generation == r.Generation && u.Boot == r.Boot &&
		u.OldWorker > 1 && u.OldServer > 1 && u.OldWorker == r.Job && u.OldServer == r.Service
}
func (u upgrade) replaced(r progress) bool {
	return r.Generation == u.Generation && r.Boot == u.Boot && r.Phase == "ready" &&
		r.Job > 1 && r.Service > 1 && r.Job != u.OldWorker && r.Service != u.OldServer &&
		r.Version == u.Version && r.Build == u.Build && u.Build != ""
}
func (d dock) jobPID(name string) int {
	// The unfiltered job table has PID, exit code and label only.
	raw, e := d.control("list")
	if e != nil {
		return 0
	}
	for _, line := range strings.Split(raw, "\n") {
		f := strings.Fields(line)
		if len(f) == 3 && f[2] == name {
			pid, _ := strconv.Atoi(f[0])
			return pid
		}
	}
	return 0
}
func (u *upgrade) save(d dock, phase string) error {
	u.Phase, u.Updated = phase, time.Now()
	return atomicRecord(d.file("upgrade.json"), u)
}

// Called with the profile maintenance lock. The launchd job uses the installed
// copy, never a temporary --from path or a subprocess of the active turn.
func ScheduleHandoff(home, build string, changed bool) (string, error) {
	d, err := newDock(home)
	if err != nil || !d.owns() || !privateDir(home) {
		return "", errConflict
	}
	p, err := d.readPlan()
	if err != nil {
		return "", err
	}
	r, err := readRecord[progress](d.file("status.json"))
	if err != nil || r.Generation != p.Generation || r.Boot != bootTime() || !alive(r.Job) {
		return "next-login", nil
	}
	if err = release.CheckUpgrade(r.Version, release.Version); err != nil {
		return "", err
	}
	if sum, e := lifecycle.Digest(d.binary); e != nil || sum != build {
		return "", errConflict
	}
	previous, _ := readRecord[upgrade](d.file("upgrade.json"))
	pending := previous.original(r) && previous.Build == build
	if pending && previous.Phase == "restart-pending" && d.jobPID(previous.label()) > 1 {
		return "restart-pending", nil
	}
	if r.Version == release.Version && (r.Build == build || r.Build == "" && !changed && !pending) {
		return HandoffStatus(home, build), nil
	}
	if r.Phase != "ready" || !serverChild(r.Job, r.Service) || d.jobPID(label) != r.Job {
		return "", errors.New("Codex worker is staged but not ready for handoff; retry plugins upgrade codex when connected")
	}
	u := upgrade{ID: uuid.NewString(), Boot: r.Boot, Generation: r.Generation, Version: release.Version, Build: build, OldWorker: r.Job, OldServer: r.Service}
	if err = u.save(d, "restart-pending"); err != nil {
		return "", err
	}
	if err = d.startCoordinator(u); err != nil {
		_ = u.save(d, "restart-failed")
		return "", errors.New("Codex worker staged; could not start idle handoff, retry tapit plugins upgrade codex")
	}
	return u.Phase, nil
}

func (d dock) startCoordinator(u upgrade) error {
	job := launchagent.Job{Label: u.label(), Executable: d.binary, Home: d.home, Command: "__codex-handoff", Once: true, ExitTimeout: 20, Throttle: 4}
	f, err := os.CreateTemp(d.dir, ".upgrade-*.plist")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(job.Manifest())
	if err = errors.Join(err, f.Close()); err != nil || !job.Owns(f.Name()) {
		return errConflict
	}
	_, err = d.control("bootstrap", d.domain, f.Name())
	return err
}

// HandoffStatus is read-only. A receipt from a disconnected or previous
// registration cannot make another worker appear to be pending.
func HandoffStatus(home, build string) string {
	d, e := newDock(home)
	if e != nil {
		return ""
	}
	u, e := readRecord[upgrade](d.file("upgrade.json"))
	if e != nil || u.Boot != bootTime() || uuid.Validate(u.ID) != nil {
		return ""
	}
	if build == "" {
		build, e = lifecycle.Digest(d.binary)
	}
	if e != nil || build == "" || u.Build != build {
		return ""
	}
	r, e := readRecord[progress](d.file("status.json"))
	if e != nil || r.Generation != u.Generation || r.Boot != u.Boot {
		return ""
	}
	switch u.Phase {
	case "restart-pending", "restarting":
		if d.jobPID(u.label()) > 1 {
			return u.Phase
		}
		if u.original(r) || u.Phase == "restarting" {
			return "restart-failed"
		}
	case "restart-failed":
		if u.original(r) || !u.replaced(r) {
			return u.Phase
		}
	case "reconnect-required":
		if (u.original(r) || u.replaced(r)) && !attachedDesktop(desktopPID(), r, DefaultSocket(home)) {
			return u.Phase
		}
	case "completed":
		if u.replaced(r) && u.Worker == r.Job && u.Server == r.Service && serverChild(r.Job, r.Service) {
			return u.Phase
		}
	}
	return ""
}

func RunHandoff(ctx context.Context, home string) error {
	d, e := newDock(home)
	if e != nil || !d.owns() || !privateDir(home) {
		return errConflict
	}
	exe, e := os.Executable()
	if e != nil || exe != d.binary {
		return errConflict
	}
	u, e := readRecord[upgrade](d.file("upgrade.json"))
	if e != nil || uuid.Validate(u.ID) != nil || u.Phase != "restart-pending" || u.Boot != bootTime() ||
		u.Version != release.Version || d.jobPID(u.label()) != os.Getpid() {
		return errConflict
	}
	// A unique, once-only Aqua job. No registration in ~/Library/LaunchAgents.
	defer d.control("remove", u.label())
	return d.awaitIdle(ctx, &u)
}
