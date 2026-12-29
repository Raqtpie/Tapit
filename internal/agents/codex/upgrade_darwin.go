//go:build darwin && cgo

package codex

import (
	"strconv"
	"strings"
	"time"

	"tapit/internal/lifecycle"
	"tapit/internal/release"
)

// One login session, one registration, one pair of processes, one build.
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

// StageWorker records that the on-disk copy changed. No job, timer, or
// desktop action is registered. The caller holds the profile lock.
func StageWorker(home, build string, changed bool) (string, error) {
	d, err := newDock(home)
	if err != nil || !d.owns() || !privateDir(home) {
		return "", errConflict
	}
	p, err := d.readPlan()
	if err != nil {
		return "", err
	}
	if sum, e := lifecycle.Digest(d.binary); e != nil || sum != build {
		return "", errConflict
	}
	r, err := readRecord[progress](d.file("status.json"))
	if err != nil || r.Generation != p.Generation || r.Boot != bootTime() || !alive(r.Job) {
		return "next-login", nil
	}
	if err = release.CheckUpgrade(r.Version, release.Version); err != nil {
		return "", err
	}
	return d.recordStage(r, build, changed)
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
	u, e := readRecord[upgrade](d.file("upgrade.json"))
	if e != nil || u.Boot != bootTime() {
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
	if u.Phase == "restarting" && alive(u.Operator) {
		return "restarting"
	}
	if u.Phase == "completed" && u.replaced(r) && u.Worker == r.Job && u.Server == r.Service && serverChild(r.Job, r.Service) {
		return "completed"
	}
	if u.Phase == "restart-failed" || u.Phase == "restarting" {
		if !u.replaced(r) || !serverChild(r.Job, r.Service) {
			return "restart-failed"
		}
		return ""
	}
	if r.Job == u.OldWorker && alive(r.Job) {
		return "restart-required"
	}
	return ""
}
