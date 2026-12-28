//go:build darwin

package platform

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestOnlyOwnLoginItem(t *testing.T) {
	home := filepath.Join(t.TempDir(), "test & work")
	dir := filepath.Join(home, "daemon-service")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	j := daemonJob{home: home, dir: dir, exe: filepath.Join(dir, "tapit"), plist: filepath.Join(home, "fake.plist")}
	manifest := j.manifest()
	if !bytes.Contains(manifest, []byte("test &amp; work")) || xml.Unmarshal(manifest, new(struct{})) != nil {
		t.Fatal("invalid property list")
	}
	if err := writeNew(j.plist, 0600, bytes.NewReader(manifest)); err != nil || !j.owns() {
		t.Fatal("did not recognize private login item", err)
	}
	if err := writeNew(j.plist, 0600, bytes.NewReader(nil)); err == nil {
		t.Fatal("overwrote existing item")
	}
	other := j
	other.home += " other"
	if other.owns() {
		t.Fatal("accepted different profile")
	}
	if err := os.WriteFile(j.plist, append(manifest, ' '), 0600); err != nil || !j.owns() {
		t.Fatal("rejected equivalent whitespace", err)
	}
	if err := os.WriteFile(j.plist, append(manifest, 'X'), 0600); err != nil || j.owns() {
		t.Fatal("accepted trailing data", err)
	}
	tmp := j.plist + ".orig"
	if err := os.Rename(j.plist, tmp); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tmp, manifest, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tmp, j.plist); err != nil || j.owns() {
		t.Fatal("followed a symbolic link", err)
	}
}

type launchExit int

func (e launchExit) ExitCode() int { return int(e) }
func (e launchExit) Error() string { return "simulated launchctl exit" }

func TestLaunchdLifecycleWithSyntheticController(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("launchd requires a regular user")
	}
	home := syntheticHome(t)
	j, e := newDaemonJob(home)
	if e != nil {
		t.Fatal(e)
	}
	live := false
	loads, stops := 0, 0
	m := launchdManager{
		run: func(ctx context.Context, w io.Writer, path string, args ...string) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			switch path {
			case "/usr/bin/log":
				if args[len(args)-1] != "processImagePath == "+strconv.Quote(j.exe) {
					t.Fatal("unbound log request")
				}
				_, err := io.WriteString(w, "sample")
				return err
			case "/bin/launchctl":
				switch args[0] {
				case "print":
					if !live {
						return launchExit(113)
					}
				case "bootstrap":
					if args[1] != j.domain || args[2] != j.plist || !j.owns() {
						t.Fatal("unowned bootstrap")
					}
					loads++
					live = true
				case "bootout":
					if args[1] != j.domain+"/"+daemonLabel || !j.owns() {
						t.Fatal("unowned bootout")
					}
					stops++
					live = false
				default:
					t.Fatal("unexpected action", args)
				}
			default:
				t.Fatal("unexpected runner", path)
			}
			return nil
		},
		reachable: func(_ context.Context, profile, listen string) bool {
			return live && profile == home && listen == syntheticListen
		},
	}
	checkService(t, m, home)
	if loads != 2 || stops != 2 || live {
		t.Fatal(loads, stops, live)
	}
	if !AutoInstallDaemon() {
		t.Fatal("lost macOS service autostart")
	}
}

func TestLaunchdLookupFailureDoesNotRemove(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("launchd requires a regular user")
	}
	home := syntheticHome(t)
	j, e := newDaemonJob(home)
	if e != nil {
		t.Fatal(e)
	}
	if e = j.stage(); e != nil {
		t.Fatal(e)
	}
	for _, failure := range []error{context.Canceled, context.DeadlineExceeded, launchExit(1)} {
		m := launchdManager{run: func(_ context.Context, _ io.Writer, _ string, args ...string) error {
			if args[0] != "print" {
				t.Fatal("service mutation during unavailable lookup")
			}
			return failure
		}}
		if err := m.Uninstall(t.Context(), home); !errors.Is(err, failure) || !j.owns() {
			t.Fatal("incorrect removal after failed query", err)
		}
	}
}

func TestLaunchdFailureRollsBackOnlyFreshInstall(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("launchd requires a regular user")
	}
	home := syntheticHome(t)
	j, err := newDaemonJob(home)
	if err != nil {
		t.Fatal(err)
	}
	failed := errors.New("synthetic load failure")
	m := launchdManager{
		run: func(_ context.Context, _ io.Writer, _ string, args ...string) error {
			switch args[0] {
			case "print":
				return launchExit(113)
			case "bootstrap":
				return failed
			default:
				t.Fatalf("unexpected mutation %v", args)
			}
			return nil
		},
		reachable: func(context.Context, string, string) bool { return false },
	}
	if created, err := m.Install(t.Context(), home, syntheticListen); created || !errors.Is(err, failed) {
		t.Fatal(created, err)
	}
	for _, path := range []string{j.dir, j.plist} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatal("left staged service", path)
		}
	}
	if err = j.stage(); err != nil {
		t.Fatal(err)
	}
	if created, err := m.Install(t.Context(), home, syntheticListen); created || !errors.Is(err, failed) || !j.owns() {
		t.Fatal("removed existing service", created, err)
	}
}
