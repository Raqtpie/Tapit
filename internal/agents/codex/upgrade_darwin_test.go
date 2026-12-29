//go:build darwin && cgo

package codex

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"tapit/internal/lifecycle"
	"tapit/internal/release"
)

// Both the launchd table and the GUI environment are private to this test.
// Never send a signal. A live fixture exits when the test closes its pipe.
type migrationDock struct {
	dock
	t       *testing.T
	build   string
	env     map[string]string
	loaded  bool
	pid     int
	stopped func()
	actions []string
}

func newMigrationDock(t *testing.T) *migrationDock {
	t.Helper()
	home, err := os.MkdirTemp("/private/tmp", "tapit-activation-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	m := &migrationDock{t: t, env: map[string]string{}, loaded: true}
	m.dock = dock{home: home, dir: filepath.Join(home, "codex-dock"), plist: filepath.Join(home, "test.plist"),
		binary: desktopExecutable(os.Getpid()), domain: "gui/fixture", url: "ws+unix://localhost" + DefaultSocket(home) + ":/rpc", control: m.command}
	if err = os.Mkdir(m.dir, 0700); err != nil {
		t.Fatal(err)
	}
	m.build, err = lifecycle.Digest(m.binary)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(m.plist, m.manifest(), 0600); err != nil {
		t.Fatal(err)
	}
	s := settings{Managed: true, Generation: "test", Socket: DefaultSocket(home), DiscoverProjects: true}
	if err = atomicRecord(m.file("plan.json"), s); err != nil {
		t.Fatal(err)
	}
	if err = atomicRecord(filepath.Join(home, "codex.json"), s); err != nil {
		t.Fatal(err)
	}
	return m
}

func (m *migrationDock) status(r progress) {
	m.t.Helper()
	if err := atomicRecord(m.file("status.json"), r); err != nil {
		m.t.Fatal(err)
	}
}

func stoppedLegacy() progress {
	return progress{Job: 1 << 30, Service: 1<<30 + 1, Phase: "stopped", Generation: "test", Boot: bootTime(), Version: "0.2.0", Build: "old"}
}

func (m *migrationDock) command(args ...string) (string, error) {
	m.t.Helper()
	switch args[0] {
	case "getenv":
		return m.env[args[1]], nil
	case "list":
		table := "PID\tStatus\tLabel\n5\t0\tother.job\n"
		if !m.loaded {
			return table, nil
		}
		pid := "-"
		if m.pid > 0 {
			pid = strconv.Itoa(m.pid)
		}
		return table + pid + "\t0\t" + label + "\n", nil
	case "kill":
		if !slices.Equal(args, []string{"kill", "SIGTERM", m.domain + "/" + label}) || m.pid == 0 || m.stopped == nil {
			m.t.Fatal("unverified stop", args)
		}
		m.actions = append(m.actions, "kill")
		m.stopped()
		m.pid = 0
		delete(m.env, cliVariable)
		return "", nil
	case "kickstart":
		if !m.loaded || m.pid != 0 || !slices.Equal(args, []string{"kickstart", m.domain + "/" + label}) {
			m.t.Fatal("unsafe start", args)
		}
	case "bootstrap":
		if m.loaded || !slices.Equal(args, []string{"bootstrap", m.domain, m.plist}) {
			m.t.Fatal("unverified bootstrap", args)
		}
	default:
		m.t.Fatal("unexpected launch action", args)
	}
	m.actions = append(m.actions, args[0])
	m.loaded, m.pid = true, os.Getpid()
	delete(m.env, variable)
	m.env[cliVariable] = m.file("codex")
	m.status(progress{Phase: "registered", Generation: "test", Job: m.pid, Boot: bootTime(), Version: release.Version, Build: m.build})
	return "", nil
}

func TestMigrationProcessFixture(t *testing.T) {
	home := os.Getenv("TAPIT_MIGRATION_HOME")
	switch os.Getenv("TAPIT_MIGRATION_PROCESS") {
	case "registration":
	case "legacy":
		// Preserve the real parent/child relationship checked by probe.
		server := exec.Command(filepath.Join(home, "codex"), "-test.run=^TestMigrationProcessFixture$")
		server.Env = []string{"TAPIT_MIGRATION_PROCESS=server", "TAPIT_MIGRATION_HOME=" + home}
		server.Stdin, server.Stdout, server.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := server.Run(); err != nil {
			t.Fatal(err)
		}
		return
	case "server":
		path := DefaultSocket(home)
		ln, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		if err = os.Chmod(path, 0600); err != nil {
			t.Fatal(err)
		}
		var checks atomic.Int32
		go http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ws, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer ws.CloseNow()
			for {
				var req packet
				if wsjson.Read(r.Context(), ws, &req) != nil {
					return
				}
				switch req.Method {
				case "initialize":
					checks.Add(1)
				case "initialized":
					continue
				case "thread/loaded/list":
				default:
					return
				}
				if wsjson.Write(r.Context(), ws, object{"id": req.ID, "result": object{"data": []string{}}}) != nil {
					return
				}
			}
		}))
		defer func() {
			if checks.Load() != 2 {
				t.Fatal("expected two independent idle probes", checks.Load())
			}
		}()
	default:
		return
	}
	fmt.Println(os.Getpid())
	_, _ = io.Copy(io.Discard, os.Stdin)
}

func (m *migrationDock) launchFixture(legacy bool) int {
	t := m.t
	t.Helper()
	cmd := exec.Command(m.binary, "-test.run=^TestMigrationProcessFixture$")
	cmd.Env = []string{"TAPIT_MIGRATION_PROCESS=registration"}
	if legacy {
		if err := lifecycle.Copy(filepath.Join(m.home, "codex"), m.binary, m.build); err != nil {
			t.Fatal(err)
		}
		cmd.Env = []string{"TAPIT_MIGRATION_PROCESS=legacy", "TAPIT_MIGRATION_HOME=" + m.home}
	}
	cmd.Stderr = os.Stderr
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	m.pid = cmd.Process.Pid
	m.stopped = func() {
		if cmd.ProcessState == nil {
			_ = input.Close()
			if err := cmd.Wait(); err != nil {
				t.Error(err)
			}
		}
	}
	t.Cleanup(m.stopped)
	var pid int
	if _, err = fmt.Fscan(output, &pid); err != nil {
		t.Fatal(err)
	}
	return pid
}

func TestStageWhileRegistrationRuns(t *testing.T) {
	m := newMigrationDock(t)
	src := m.binary
	m.binary = m.file("tapit")
	if err := lifecycle.Copy(m.binary, src, m.build); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.plist, m.manifest(), 0600); err != nil {
		t.Fatal(err)
	}
	m.launchFixture(false)
	m.env[cliVariable] = m.file("codex")
	m.status(progress{Phase: "registered", Generation: "test", Job: m.pid, Boot: bootTime(), Version: release.Version, Build: m.build})
	if !m.bridgeActive() {
		t.Fatal("fixture not recognized")
	}
	change := lifecycle.Change{Path: m.binary, Source: src, Digest: m.build, Before: m.build}
	if err := lifecycle.Apply([]lifecycle.Change{change}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if !m.bridgeActive() {
		t.Fatalf("staging lost the running registration, executable %q", desktopExecutable(m.pid))
	}
}

func TestManualActivation(t *testing.T) {
	for _, name := range []string{"stopped", "unloaded", "prior-boot", "no-report", "registered", "legacy", "reopen-needed"} {
		t.Run(name, func(t *testing.T) {
			m := newMigrationDock(t)
			r := stoppedLegacy()
			want := []string{"kickstart"}
			switch name {
			case "legacy", "reopen-needed":
				r.Service = m.launchFixture(true)
				m.env[variable] = m.url
				r.Job, r.Phase = m.pid, "ready"
				if name == "reopen-needed" {
					r.Phase = name
				}
				want = []string{"kill", "kickstart"}
			case "registered":
				m.launchFixture(false)
				m.env[cliVariable] = m.file("codex")
				r.Job, r.Service, r.Phase, r.Version = m.pid, 0, "registered", release.Version
				want = []string{"kill", "kickstart"}
			case "stopped":
				m.env[variable] = m.url
			default:
				m.loaded = false
				want = []string{"bootstrap"}
				if name == "prior-boot" {
					r.Boot--
					r.Job = os.Getpid() // A recycled PID must not become a signal target.
				}
			}
			if name != "no-report" {
				m.status(r)
			}
			for _, changed := range []bool{true, false} {
				state, err := m.stageWorker(m.build, changed)
				if err != nil || state != "restart-required" || m.handoffStatus("") != state || m.handoffStatus(m.build) != state || len(m.actions) > 0 {
					t.Fatal("staging should only request manual activation", state, err, m.actions)
				}
			}
			if err := m.restartWorker(t.Context(), m.build, func() int { return 0 }); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(m.actions, want) || m.handoffStatus(m.build) != "completed" {
				t.Fatal("unexpected handoff", m.actions, m.handoffStatus(m.build))
			}
			delete(m.env, cliVariable)
			if m.handoffStatus(m.build) != "" {
				t.Fatal("claimed completion after losing registration")
			}
		})
	}
}

func TestMigrationRefusesSurvivingTrial(t *testing.T) {
	m := newMigrationDock(t)
	m.status(stoppedLegacy())
	m.loaded = false
	path := DefaultSocket(m.home)
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err = os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err = m.restartWorker(t.Context(), m.build, func() int { return 0 }); !errors.Is(err, errBusy) || len(m.actions) != 0 {
		t.Fatal("interfered with a live socket", err, m.actions)
	}
	if _, err = os.Lstat(path); err != nil {
		t.Fatal("removed live socket", err)
	}
	if err = listener.Close(); err != nil {
		t.Fatal(err)
	}
	if err = m.restartWorker(t.Context(), m.build, func() int { return 0 }); err != nil || !slices.Equal(m.actions, []string{"bootstrap"}) {
		t.Fatal("explicit retry after trial exit failed", err, m.actions)
	}
}

func TestMigrationFailsClosed(t *testing.T) {
	for _, name := range []string{
		"desktop", "unknown-desktop", "reopened", "unknown-socket", "foreign-url", "foreign-selector",
		"local-daemon", "lookup-error", "malformed-pid", "late-job", "unrelated-job", "unregistered-job", "orphaned-server",
		"unverified-child", "unverified-registration", "registered-server", "previous-boot-live-job",
		"wrong-generation", "foreign-plist", "external-config", "downgrade", "wrong-build",
	} {
		t.Run(name, func(t *testing.T) {
			m := newMigrationDock(t)
			r := stoppedLegacy()
			desktop := func() int { return 0 }
			build := m.build
			switch name {
			case "desktop":
				desktop = func() int { return 10 }
			case "unknown-desktop":
				desktop = func() int { return -1 }
			case "reopened":
				checks := 0
				desktop = func() int { checks++; return checks - 1 }
			case "unknown-socket":
				if err := os.WriteFile(DefaultSocket(m.home), []byte("unrelated"), 0600); err != nil {
					t.Fatal(err)
				}
			case "foreign-url":
				m.env[variable] = "another"
			case "foreign-selector":
				m.env[cliVariable] = "/some/other/cli"
			case "local-daemon":
				m.env[localFlag] = "1"
			case "lookup-error":
				m.control = func(...string) (string, error) { return "", errors.New("unavailable") }
			case "malformed-pid":
				m.control = func(...string) (string, error) { return "? 0 " + label, nil }
			case "late-job":
				m.control = func(args ...string) (string, error) {
					out, err := m.command(args...)
					if args[0] == "list" {
						m.pid = os.Getpid()
					}
					return out, err
				}
			case "unrelated-job":
				m.pid = os.Getpid()
			case "unregistered-job":
				r.Job = os.Getpid()
			case "orphaned-server":
				r.Service = os.Getpid()
			case "unverified-child":
				r.Phase, r.Job, m.pid = "ready", os.Getpid(), os.Getpid()
				m.env[variable] = m.url
			case "unverified-registration", "registered-server", "previous-boot-live-job":
				r.Phase, r.Job, m.pid, r.Version = "registered", os.Getpid(), os.Getpid(), release.Version
				if name != "registered-server" {
					r.Service = 0
				}
				if name != "unverified-registration" {
					m.env[cliVariable] = m.file("codex")
				}
				if name == "previous-boot-live-job" {
					r.Boot--
				}
			case "wrong-generation":
				r.Generation = "other"
			case "foreign-plist":
				if err := os.WriteFile(m.plist, []byte("<plist/>"), 0600); err != nil {
					t.Fatal(err)
				}
			case "external-config":
				if err := atomicRecord(filepath.Join(m.home, "codex.json"), settings{Generation: "test", Socket: DefaultSocket(m.home), DiscoverProjects: true}); err != nil {
					t.Fatal(err)
				}
			case "downgrade":
				r.Version = "999.0.0"
			case "wrong-build":
				build = "different"
			}
			m.status(r)
			if err := m.restartWorker(t.Context(), build, desktop); err == nil || len(m.actions) != 0 {
				t.Fatal("unsafe activation", err, m.actions)
			}
		})
	}
}

func TestMigrationReceiptScope(t *testing.T) {
	m := newMigrationDock(t)
	r := stoppedLegacy()
	m.status(r)
	u := newUpgrade(r, m.build)
	if err := u.save(m.dock, "restart-required"); err != nil {
		t.Fatal(err)
	}
	if m.handoffStatus("other") != "" {
		t.Fatal("reported another build")
	}
	for _, change := range []func(*upgrade){
		func(u *upgrade) { u.Generation = "other" }, func(u *upgrade) { u.Boot-- },
		func(u *upgrade) { u.Version = "0.2.0" }, func(u *upgrade) { u.Build = "old" },
		func(u *upgrade) { u.OldWorker++ },
	} {
		stale := u
		change(&stale)
		if err := stale.save(m.dock, "restart-required"); err != nil || m.handoffStatus("") != "" {
			t.Fatal("accepted stale receipt", stale, err)
		}
	}
	u.Operator = os.Getpid()
	if err := u.save(m.dock, "restarting"); err != nil || m.handoffStatus(m.build) != "restarting" {
		t.Fatal("missing foreground restart", err)
	}
	u.Operator = r.Job
	if err := u.save(m.dock, "restarting"); err != nil || m.handoffStatus(m.build) != "restart-failed" {
		t.Fatal("lost interrupted restart", err)
	}
	if len(m.actions) > 0 {
		t.Fatal("status changed a job", m.actions)
	}
}

func TestMigrationRejectsWrongReplacementBuild(t *testing.T) {
	m := newMigrationDock(t)
	m.status(stoppedLegacy())
	m.control = func(args ...string) (string, error) {
		out, err := m.command(args...)
		if args[0] == "kickstart" {
			m.status(progress{Phase: "registered", Generation: "test", Job: m.pid, Boot: bootTime(), Version: release.Version, Build: "wrong"})
		}
		return out, err
	}
	err := m.restartWorker(t.Context(), m.build, func() int { return 0 })
	if !errors.Is(err, errConflict) || m.handoffStatus(m.build) != "restart-failed" || !slices.Equal(m.actions, []string{"kickstart"}) {
		t.Fatal("accepted or restarted an unexpected replacement", err, m.actions)
	}
}
