//go:build darwin && cgo

package codex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestIdleObservationRequiresFreshMatchingSamples(t *testing.T) {
	now := time.Now()
	previous := idleObservation{at: now, desktop: 83, threads: []string{tid}}
	good := idleObservation{at: now.Add(4 * time.Second), desktop: 83, threads: []string{tid}}
	if !previous.stable(good) {
		t.Fatal("stable observations rejected")
	}
	for _, other := range []idleObservation{
		{}, previous, {at: now.Add(-time.Second), desktop: 83, threads: []string{tid}},
		{at: now.Add(20 * time.Second), desktop: 83, threads: []string{tid}},
		{at: good.at, desktop: 83, threads: []string{foreign}},
		{at: good.at, desktop: 0, threads: []string{tid}},
	} {
		if previous.stable(other) {
			t.Fatalf("accepted stale or changed evidence: %+v", other)
		}
	}
}

func TestLiveHandoff(t *testing.T) {
	old := progress{Job: 10, Service: 11, Phase: "ready", Generation: "profile", Boot: 3, Version: "0.1.0"}
	next := progress{Job: 12, Service: 13, Phase: "ready", Generation: "profile", Boot: 3, Version: "0.1.1", Build: "target"}
	ticket := upgrade{Generation: "profile", Boot: 3, OldWorker: 10, OldServer: 11, Version: "0.1.1", Build: "target"}
	for _, tc := range []struct {
		name                string
		pid                 int
		quitErr, replaceErr error
		restore             bool
		want                string
		calls               []string
	}{
		{"open", 8, nil, nil, true, "completed", []string{"quit", "replace", "reconnect-new"}},
		{"closed", 0, nil, nil, false, "completed", []string{"replace"}},
		{"ambiguous", -1, nil, nil, false, "restart-failed", nil},
		{"typing", 8, errStarting, nil, false, "restart-pending", []string{"quit"}},
		{"refused", 8, errPrivate, nil, false, "restart-failed", []string{"quit"}},
		{"late-work", 8, nil, errBusy, true, "restart-pending", []string{"quit", "replace", "reconnect-old"}},
		{"stop-failed", 8, nil, errUnavailable, true, "restart-failed", []string{"quit", "replace", "reconnect-old"}},
		{"no-peer", 8, nil, nil, false, "reconnect-required", []string{"quit", "replace", "reconnect-new"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := ticket
			var calls []string
			h := liveHandoff{
				quit: func(pid int) error {
					if pid != tc.pid {
						t.Fatal("wrong desktop")
					}
					calls = append(calls, "quit")
					return tc.quitErr
				},
				replace: func() (progress, error) {
					calls = append(calls, "replace")
					if tc.replaceErr != nil {
						return old, tc.replaceErr
					}
					return next, nil
				},
				restore: func(r progress) bool {
					if r == old {
						calls = append(calls, "reconnect-old")
					} else if r == next {
						calls = append(calls, "reconnect-new")
					} else {
						t.Fatal("wrong target")
					}
					return tc.restore
				},
			}
			if got := h.run(t.Context(), &u, old, tc.pid); got != tc.want || !slices.Equal(calls, tc.calls) || u.DesktopRestored != tc.restore {
				t.Fatalf("%s, calls %v, receipt %+v", got, calls, u)
			}
			if tc.want == "completed" && (u.Worker != next.Job || u.Server != next.Service) {
				t.Fatal("unverified worker")
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if (liveHandoff{}).run(ctx, &ticket, old, 8) != "restart-failed" {
		t.Fatal("cancelled handoff started")
	}
	for _, mutate := range []func(*progress){
		func(p *progress) { p.Job = old.Job }, func(p *progress) { p.Service = old.Service },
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
