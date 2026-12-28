package codex

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"
)

func TestCleanHandoff(t *testing.T) {
	now := time.Unix(234, 0)
	observe := func(ids ...string) sample { return sample{}.observe(ids, true, now) }
	recent := observe(tid, foreign).save(100, "a", now.Add(5*time.Second))
	if !recent.eligible(200, "a") || recent.eligible(100, "a") || recent.eligible(99, "a") || recent.eligible(200, "b") {
		t.Fatal("restore must be confined to a later boot of the same installation")
	}
	for _, s := range []sample{{}, observe(tid, "bad"), observe(), observe("invalid")} {
		if s.save(100, "a", now).eligible(200, "a") {
			t.Error("invalid sample authorized a restart")
		}
	}
	for _, s := range []handoff{{0, "a", true}, {100, "", true}, {100, "a", false}} {
		if s.eligible(200, s.Generation) {
			t.Error("missing boot or generation authorized a restart")
		}
	}
}
func TestDockScope(t *testing.T) {
	a := Adapter{Home: t.TempDir(), Projects: []string{t.TempDir(), t.TempDir()}}
	plan := func() settings {
		t.Helper()
		s, err := a.plan()
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	initial := plan()
	a.Projects[0], a.Projects[1] = a.Projects[1], a.Projects[0]
	if !sameScope(initial, plan()) || !initial.Managed || initial.Socket != DefaultSocket(a.Home) || a.Socket != "" {
		t.Fatal("planning must preserve a managed installation")
	}
	for _, change := range []func(*settings){
		func(s *settings) { s.Commands = true },
		func(s *settings) { s.WriteRoot = s.Projects[0].Dir },
		func(s *settings) { s.Managed = false },
		func(s *settings) { s.Create = true },
		func(s *settings) { s.StopAll = true },
		func(s *settings) { s.Projects[0].Dir = "unrelated" },
	} {
		next := plan()
		change(&next)
		if sameScope(initial, next) {
			t.Error("scope change ignored")
		}
	}
	a.Socket = initial.Socket
	if plan().Managed {
		t.Error("explicit socket must not install a job")
	}
	a.Reopen = true
	if a.Install(t.Context()) == nil {
		t.Fatal("external socket cannot restart Desktop")
	}
}

func TestShutdownChecksContinueAfterDesktopExits(t *testing.T) {
	now := time.Unix(100, 0)
	ids := []string{tid, foreign}
	s := sample{}.observe(ids, true, now)
	if s.save(1, "g", now.Add(11*time.Second)).Armed || s.save(1, "g", now.Add(-time.Second)).Armed {
		t.Error("stale or future evidence")
	}
	for i := 1; i <= 12; i++ {
		stamp := now.Add(time.Duration(i) * 5 * time.Second)
		if s.observe([]string{tid}, false, stamp).save(1, "g", stamp).Armed {
			t.Fatal("a changed set must cancel a closing handoff")
		}
		s = s.observe(ids, false, stamp)
		if !s.save(1, "g", stamp).Armed {
			t.Fatal("lost active monitoring during logout")
		}
	}
	for _, s := range []sample{s, s.observe(ids, false, now.Add(61*time.Second)), sample{}.observe(ids, false, now)} {
		if s.save(1, "g", now.Add(61*time.Second)).Armed {
			t.Fatal("no fresh GUI evidence")
		}
	}
}

func TestRecoverOnlyAnInterruptedShutdownSample(t *testing.T) {
	now := time.Now()
	s := sample{}.observe([]string{tid, foreign}, true, now)
	ctx, stop := context.WithCancel(t.Context())
	stop()
	for _, e := range []error{nil, errBusy, errUnavailable} {
		if s.afterFailure(ctx, e, time.Millisecond).save(1, "g", now).Armed {
			t.Fatal("accepted a negative or inconsistent reply at shutdown")
		}
	}
	err := errors.Join(errBusy, errIdleInterrupted)
	if s.afterFailure(t.Context(), err, time.Millisecond).save(1, "g", now).Armed {
		t.Fatal("a failed poll without shutdown must invalidate the handoff")
	}
	kept := s.afterFailure(ctx, err, time.Second)
	if !kept.save(1, "g", now).Armed || !kept.when.Equal(now) || kept.save(1, "g", now.Add(11*time.Second)).Armed {
		t.Fatal("must preserve, never renew, recent evidence at shutdown")
	}
}

func TestExternalWorkerNeedsNoDesktopHost(t *testing.T) {
	a := Adapter{Home: t.TempDir(), Projects: []string{t.TempDir()}}
	a.Socket = DefaultSocket(a.Home)
	plan, err := a.plan()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(a.path(), raw, 0600); err != nil {
		t.Fatal(err)
	}
	for _, idle := range []bool{true, false} {
		path, status, err := Worker(t.Context(), a.Home, idle)
		if err != nil || path != "" || status != "external" {
			t.Fatalf("external worker %q %q %v", path, status, err)
		}
	}
}
