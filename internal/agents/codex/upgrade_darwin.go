//go:build darwin && cgo

package codex

import (
	"os"
	"strconv"
	"strings"
	"time"

	"tapit/internal/lifecycle"
	"tapit/internal/release"
)

// Only an old, headless worker can have a server child. A registration
// launched by this version never owns the Desktop App Server.
// No launch environment, conversation IDs, or RPC payloads in this receipt.
type upgrade struct {
	Generation, Version, Build string
	Boot                       int64
	OldWorker, OldServer       int
	Worker, Server             int
	Phase                      string
	Operator                   int `json:",omitempty"`
	Updated                    time.Time
}

func (u upgrade) original(r progress) bool {
	if u.Boot <= 0 || u.Generation == "" || u.Generation != r.Generation || u.Boot != r.Boot || u.OldWorker != r.Job || u.OldServer != r.Service {
		return false
	}
	if r.Phase == "offline" {
		return r.Job == 0 && r.Service == 0
	}
	return r.Job > 1 && (r.Service == 0 || r.Service > 1)
}
func (u upgrade) replaced(r progress) bool {
	return u.Boot > 0 && u.Generation != "" && r.Generation == u.Generation && r.Boot == u.Boot &&
		r.Phase == "registered" && r.Service == 0 && r.Job > 1 && r.Job != u.OldWorker && r.Job != u.OldServer &&
		r.Version == u.Version && u.Version == release.Version && r.Build == u.Build && u.Build != ""
}
func (d dock) jobPID(name string) int {
	pid, _, _ := d.lookupJob(name)
	return pid
}

// A failed lookup cannot authorize a bootstrap. A dash means the job is
// loaded but stopped. Only an absent label means it needs to be loaded.
func (d dock) lookupJob(name string) (pid int, loaded bool, err error) {
	// The unfiltered job table has PID, exit code and label only.
	raw, e := d.control("list")
	if e != nil {
		return 0, false, e
	}
	for _, line := range strings.Split(raw, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || f[len(f)-1] != name {
			continue
		}
		if len(f) != 3 || loaded {
			return 0, false, errConflict
		}
		loaded = true
		if f[0] == "-" {
			continue
		}
		pid, e = strconv.Atoi(f[0])
		if e != nil || pid <= 1 {
			return 0, false, errConflict
		}
	}
	return pid, loaded, nil
}
func (u *upgrade) save(d dock, phase string) error {
	u.Phase, u.Updated = phase, time.Now()
	return atomicRecord(d.file("upgrade.json"), u)
}

// StageWorker records that the on-disk copy changed. No job, timer, or
// desktop action is registered. The caller holds the profile lock.
func StageWorker(home, build string, changed bool) (string, error) {
	d, err := newDock(home)
	if err != nil {
		return "", errConflict
	}
	return d.stageWorker(build, changed)
}

func (d dock) upgradePlan() (dockPlan, error) {
	if !d.owns() || !privateDir(d.home) {
		return dockPlan{}, errConflict
	}
	p, e := d.readPlan()
	if e != nil {
		return dockPlan{}, e
	}
	cfg, e := (&Adapter{Home: d.home}).config()
	if e != nil || !cfg.Managed || cfg.Generation != p.Generation || cfg.Socket != p.Socket {
		return dockPlan{}, errConflict
	}
	return p, nil
}

// An owned plist can be unloaded before the first report or still have
// a report from the previous boot. Neither case supplies a PID to signal.
func (d dock) upgradeProgress(generation string) (progress, error) {
	boot := bootTime()
	r, err := readRecord[progress](d.file("status.json"))
	if boot <= 0 || err != nil && !os.IsNotExist(err) {
		return progress{}, errConflict
	}
	if err == nil {
		if r.Generation != generation || r.Boot <= 0 || r.Boot > boot || r.Job <= 1 || r.Phase == "" {
			return progress{}, errConflict
		}
		if r.Service != 0 && (r.Service <= 1 || r.Service == r.Job) {
			return progress{}, errConflict
		}
		if r.Phase == "registered" && (r.Service != 0 || r.Build == "") {
			return progress{}, errConflict
		}
		if err = release.CheckUpgrade(r.Version, release.Version); err != nil {
			return progress{}, err
		}
		if r.Boot == boot {
			return r, nil
		}
	}
	return progress{Phase: "offline", Boot: boot, Generation: generation, Version: r.Version, Build: r.Build}, nil
}

func (d dock) stageWorker(build string, changed bool) (string, error) {
	p, err := d.upgradePlan()
	if err != nil {
		return "", err
	}
	if sum, e := lifecycle.Digest(d.binary); e != nil || sum != build {
		return "", errConflict
	}
	r, err := d.upgradeProgress(p.Generation)
	if err != nil {
		return "", err
	}
	// The legacy job may already have been stopped or unloaded. Its last
	// report still identifies the staged migration for this login session.
	state, err := d.recordStage(r, build, changed)
	if state == "" && err == nil && !alive(r.Job) {
		return "next-login", nil
	}
	return state, err
}

func (d dock) recordStage(r progress, build string, changed bool) (string, error) {
	prior, _ := readRecord[upgrade](d.file("upgrade.json"))
	// Older workers did not report a build digest. Preserve the pending
	// state across a repeated upgrade even when the version did not change.
	pending := prior.original(r) && prior.Build == build
	if r.Version == release.Version && (r.Build == build || r.Build == "" && !changed && !pending) {
		return "", nil
	}
	// Deliberately omit the previous scheduler's ID. A waiting legacy
	// helper must recheck that ID under the same lock before it can act.
	u := newUpgrade(r, build)
	return "restart-required", u.save(d, "restart-required")
}

func newUpgrade(r progress, build string) upgrade {
	return upgrade{Boot: r.Boot, Generation: r.Generation, Version: release.Version, Build: build, OldWorker: r.Job, OldServer: r.Service}
}

// HandoffStatus is read-only. A receipt from a disconnected or previous
// registration cannot make another worker appear to be pending.
func HandoffStatus(home, build string) string {
	d, e := newDock(home)
	if e != nil {
		return ""
	}
	return d.handoffStatus(build)
}

func (d dock) handoffStatus(build string) string {
	u, e := readRecord[upgrade](d.file("upgrade.json"))
	if e != nil || u.Boot <= 0 || u.Boot != bootTime() || u.Version != release.Version ||
		u.Build == "" || build != "" && u.Build != build {
		return ""
	}
	p, e := d.upgradePlan()
	if e != nil || p.Generation != u.Generation {
		return ""
	}
	if installed, err := lifecycle.Digest(d.binary); err != nil || installed != u.Build {
		return ""
	}
	r, e := d.upgradeProgress(p.Generation)
	if e != nil || r.Boot != u.Boot {
		return ""
	}
	if u.Phase == "restarting" && alive(u.Operator) {
		return "restarting"
	}
	if u.Phase == "completed" && u.replaced(r) && u.Worker == r.Job && u.Server == 0 && d.bridgeActive() {
		return "completed"
	}
	if u.Phase == "restart-failed" || u.Phase == "restarting" {
		if !u.replaced(r) || !d.bridgeActive() {
			return "restart-failed"
		}
		return ""
	}
	if u.Phase == "restart-required" && u.original(r) {
		pid, _, err := d.lookupJob(label)
		if err == nil && (pid == r.Job || pid == 0 && !alive(r.Job) && !alive(r.Service)) {
			return "restart-required"
		}
	}
	return ""
}
