//go:build darwin && cgo

package codex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"tapit/internal/lifecycle"
	"tapit/internal/release"
)

// Cancel at publication so the test exercises startup and graceful removal
// without ever launching an app, changing a user's environment or running a job.
func TestRegisterDesktopLifecycle(t *testing.T) {
	dir := t.TempDir()
	d := dock{dir: dir, binary: filepath.Join(dir, "tapit"), url: "ws+unix://localhost/example:/rpc"}
	run := func(build, selector string) (string, string) {
		t.Helper()
		if err := os.WriteFile(d.binary, []byte(build), 0700); err != nil {
			t.Fatal(err)
		}
		digest, err := lifecycle.Digest(d.binary)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		setting := selector
		legacy := d.url
		d.control = func(args ...string) (string, error) {
			switch args[0] {
			case "getenv":
				switch args[1] {
				case variable:
					return legacy, nil
				case localFlag:
					return "", nil
				case cliVariable:
					return setting, nil
				}
			case "setenv":
				if slices.Equal(args, []string{"setenv", cliVariable, d.file("codex")}) && setting == "" && legacy == "" {
					setting = args[2]
					cancel()
					return "", nil
				}
			case "unsetenv":
				if args[1] == variable && legacy == d.url {
					legacy = ""
					return "", nil
				}
				if args[1] == cliVariable && setting == d.file("codex") {
					setting = ""
					return "", nil
				}
			}
			t.Fatalf("unexpected launch request %v", args)
			return "", errConflict
		}
		r := progress{Boot: bootTime(), Version: release.Version, Job: os.Getpid(), Generation: "test", Build: digest}
		if err = d.registerDesktop(ctx, r); err != nil {
			t.Fatal(err)
		}
		report, err := readRecord[progress](d.file("status.json"))
		if err != nil || report.Service != 0 || report.Build != digest {
			t.Fatal("wrong registration")
		}
		data, err := os.ReadFile(d.file("codex"))
		if err != nil || string(data) != build {
			t.Fatal("incorrect CLI entry")
		}
		return report.Phase, setting
	}
	if phase, value := run("first", ""); phase != "stopped" || value != "" {
		t.Fatal("selector was not retired")
	}
	if phase, value := run("second", "/other/cli"); phase != "conflict" || value != "/other/cli" {
		t.Fatal("changed foreign configuration")
	}
	if phase, value := run("third", ""); phase != "stopped" || value != "" {
		t.Fatal("conflict recovery failed")
	}
	if err := os.WriteFile(d.file("codex"), []byte("unrelated"), 0700); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(d.installBridge("different"), errConflict) {
		t.Fatal("replaced unrelated file")
	}
}

func TestOfflineDesktopDoesNotDialForeignSocket(t *testing.T) {
	d := newMigrationDock(t)
	a := &Adapter{Home: d.home}
	if !a.Configured() {
		t.Fatal("lost offline installation")
	}
	if _, err := a.Open(t.Context()); !errors.Is(err, errUnavailable) {
		t.Fatalf("unexpected open: %v", err)
	}
	if _, err := a.ProjectCount(t.Context()); !errors.Is(err, errUnavailable) {
		t.Fatalf("unexpected project count: %v", err)
	}
	if err := os.Remove(a.path()); err != nil || a.Configured() {
		t.Fatal("stale installation")
	}
}

func TestConnectionRollbackKeepsOnlyPassthrough(t *testing.T) {
	d := dock{dir: t.TempDir()}
	if err := os.Chmod(d.dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"codex", "plan.json", "peer.json", "tapit"} {
		if err := os.WriteFile(d.file(n), []byte("fixture"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	build, err := lifecycle.Digest(d.file("codex"))
	if err != nil {
		t.Fatal(err)
	}
	if err = atomicRecord(d.file("status.json"), progress{Build: build, Phase: "stopped"}); err != nil {
		t.Fatal(err)
	}
	if err = d.cleanFiles(true); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(d.dir)
	if err != nil || len(entries) != 2 || entries[0].Name() != "codex" || entries[1].Name() != "status.json" {
		t.Fatal("unexpected remaining files")
	}
	if err = os.WriteFile(d.file("codex"), []byte("unrelated"), 0700); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(d.clearRollback(), errConflict) {
		t.Fatal("unrelated program removed")
	}
	if err = os.WriteFile(d.file("codex"), []byte("fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = d.clearRollback(); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(d.dir); !os.IsNotExist(err) {
		t.Fatal("rollback still present")
	}
}
