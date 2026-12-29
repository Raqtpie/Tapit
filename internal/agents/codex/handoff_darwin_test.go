//go:build darwin && cgo

package codex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
	"tapit/internal/release"
)

func TestStageOnlyRecordsManualRestart(t *testing.T) {
	d := dock{dir: t.TempDir(), control: func(args ...string) (string, error) {
		t.Fatal("staging touched launchd", args)
		return "", nil
	}}
	for _, old := range []progress{
		{Version: "0.1.0", Boot: 3, Generation: "g", Job: 10, Service: 11},
		{Version: release.Version, Build: "older", Boot: 3, Generation: "g", Job: 10, Service: 11},
		{Version: release.Version, Boot: 3, Generation: "g", Job: 10, Service: 11},
	} {
		// A scheduled job from an older CLI must lose its authorization.
		if e := atomicRecord(d.file("upgrade.json"), object{"ID": "legacy", "Phase": "restart-pending"}); e != nil {
			t.Fatal(e)
		}
		for _, changed := range []bool{true, false} {
			state, e := d.recordStage(old, "target", changed)
			if e != nil || state != "restart-required" {
				t.Fatalf("unexpected stage %q, %v", state, e)
			}
			saved, e := readRecord[struct{ ID, Phase, Build string }](d.file("upgrade.json"))
			if e != nil || saved.ID != "" || saved.Phase != state || saved.Build != "target" {
				t.Fatal("incorrect stage record", saved, e)
			}
		}
	}
	current := progress{Version: release.Version, Build: "target", Boot: 3, Generation: "g", Job: 20, Service: 21}
	if got, e := d.recordStage(current, "target", false); got != "" || e != nil {
		t.Fatal("current worker requires restart", got, e)
	}
	files, e := os.ReadDir(d.dir)
	if e != nil || len(files) != 1 || files[0].Name() != "upgrade.json" {
		t.Fatal("unexpected staged files", files, e)
	}
}

func TestExplicitRestartFailsFastAndNeverClosesDesktop(t *testing.T) {
	for _, tc := range []struct {
		name      string
		desktop   int
		failProbe int
		want      error
		checks    int
	}{
		{"open", 15, 0, errDesktopOpen, 0},
		{"unknown", -1, 0, errDesktopOpen, 0},
		{"busy", 0, 1, errBusy, 1},
		{"late-work", 0, 2, errBusy, 2},
		{"changed", 0, 0, errBusy, 2},
		{"reopened", 0, 0, errDesktopOpen, 2},
		{"cancelled", 0, 0, context.Canceled, 0},
		{"closed-idle", 0, 0, nil, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.name == "cancelled" {
				cancel()
			}
			probes, stops := 0, 0
			err := verifyRestart(ctx, func() int {
				if tc.name == "reopened" && probes == 2 {
					return 15
				}
				return tc.desktop
			}, func() ([]string, error) {
				probes++
				if probes == tc.failProbe {
					return nil, errBusy
				}
				if tc.name == "changed" && probes == 2 {
					return []string{foreign}, nil
				}
				return []string{tid}, nil
			}, func() error { stops++; return nil })
			if !errors.Is(err, tc.want) || probes != tc.checks || stops > 1 || (stops == 1) != (tc.want == nil) {
				t.Fatalf("restart error %v, probes %d, stops %d", err, probes, stops)
			}
		})
	}
}

func TestVerifyReplacement(t *testing.T) {
	old := progress{Job: 10, Service: 11, Phase: "ready", Generation: "profile", Boot: 3, Version: "0.1.0"}
	next := progress{Job: 12, Phase: "registered", Generation: "profile", Boot: 3, Version: release.Version, Build: "target"}
	ticket := newUpgrade(old, "target")
	if !ticket.original(old) || !ticket.replaced(next) {
		t.Fatal("valid replacement rejected")
	}
	for _, mutate := range []func(*progress){
		func(p *progress) { p.Job = old.Job }, func(p *progress) { p.Service = old.Service },
		func(p *progress) { p.Job = old.Service }, func(p *progress) { p.Phase = "ready"; p.Service = 13 },
		func(p *progress) { p.Generation = "another" }, func(p *progress) { p.Boot++ },
		func(p *progress) { p.Phase = "starting" }, func(p *progress) { p.Version = "old" },
		func(p *progress) { p.Build = "same-version-but-other-build" },
	} {
		wrong := next
		mutate(&wrong)
		if ticket.replaced(wrong) {
			t.Fatalf("accepted wrong replacement %+v", wrong)
		}
	}
	registered := next
	registered.Job, registered.Build = 15, "earlier"
	ticket = newUpgrade(registered, "target")
	if !ticket.original(registered) || !ticket.replaced(next) {
		t.Fatal("could not activate a new build of the login registration")
	}
}

func TestDispatchLockExcludesHandoffOnly(t *testing.T) {
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, "codex-dock"), 0700); err != nil {
		t.Fatal(err)
	}
	socket := DefaultSocket(home)
	first, e := lockDispatch(socket)
	if e != nil {
		t.Fatal(e)
	}
	second, e := lockDispatch(socket)
	if e != nil {
		t.Fatal(e)
	}
	first()
	if unlock, e := workLock(socket, unix.LOCK_EX); !errors.Is(e, unix.EWOULDBLOCK) {
		if e == nil {
			unlock()
		}
		t.Fatal("handoff competed with a phone send", e)
	}
	second()
	unlock, e := workLock(socket, unix.LOCK_EX)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = lockDispatch(socket); !errors.Is(e, unix.EWOULDBLOCK) {
		t.Fatal("new turn started during the final guard", e)
	}
	unlock()
	release, e := lockDispatch(socket)
	if e != nil {
		t.Fatal(e)
	}
	release()
}
