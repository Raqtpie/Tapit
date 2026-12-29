package codex

import (
	"encoding/json"
	"os"
	"testing"
)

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
