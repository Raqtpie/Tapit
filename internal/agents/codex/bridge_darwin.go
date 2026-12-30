//go:build darwin && cgo

package codex

/*
#include <spawn.h>
#include <stdlib.h>

int tapitChildKind(int parent, int pid);
#define TAPIT_RELAY "--tapit-stdio-relay"

// Keep every other inherited Desktop descriptor exclusively on the signed
// CLI. The relay gets stdio, a read-only lock and a fixed environment.
static int spawnRelay(char *exe, int lock) {
	posix_spawnattr_t attr;
	posix_spawn_file_actions_t actions;
	int err = posix_spawnattr_init(&attr);
	if (err) return err;
	err = posix_spawn_file_actions_init(&actions);
	if (!err) {
		err = posix_spawnattr_setflags(&attr, POSIX_SPAWN_CLOEXEC_DEFAULT);
		for (int fd = 0; fd < 3 && !err; fd++)
			err = posix_spawn_file_actions_addinherit_np(&actions, fd);
		if (!err) err = lock == 3
			? posix_spawn_file_actions_addinherit_np(&actions, lock)
			: posix_spawn_file_actions_adddup2(&actions, lock, 3);
		if (!err) {
			pid_t pid;
			char *argv[] = {exe, TAPIT_RELAY, NULL};
			char *env[] = {"PATH=/usr/bin:/bin", "LANG=en_US.UTF-8", NULL};
			err = posix_spawn(&pid, exe, &actions, &attr, argv, env);
		}
		posix_spawn_file_actions_destroy(&actions);
	}
	posix_spawnattr_destroy(&attr);
	return err;
}
*/
import "C"

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
	"tapit/internal/agents"
)

var errBridge = errors.New("could not verify the Desktop App Server transport")

// This receipt contains process identities only. A zero Relay is a reservation,
// never a ready service. The relay publishes its PID after a real RPC reply.
type bridgePeer struct {
	Desktop, Parent, Server, Relay int
	Generation                     string
	Boot                           int64
}

func bridgeParent(root, parent int, executable func(int) string, direct func(int, int) bool) bool {
	if root <= 1 || parent <= 1 {
		return false
	}
	if root == parent {
		return true
	}
	match, _ := filepath.Match(uiHelper, executable(parent))
	return match && direct(root, parent)
}

func bridgeUI(root, parent int) bool {
	return bridgeParent(root, parent, desktopExecutable, func(root, pid int) bool {
		return C.tapitChildKind(C.int(root), C.int(pid)) == 1
	})
}

// A GUI process may still be awaiting reaping after launchd has adopted
// its server. Check actual parentage instead of inferring it from kill(0).
func bridgeOrphan(pid int) bool {
	return pid > 1 && C.tapitChildKind(1, C.int(pid)) == 2
}

func (d dock) readPeer() (bridgePeer, error) {
	name := d.file("peer.json")
	info, err := os.Lstat(name)
	if err != nil {
		return bridgePeer{}, err
	}
	if !info.Mode().IsRegular() || !bridgePrivate(info) {
		return bridgePeer{}, errBridge
	}
	return readRecord[bridgePeer](name)
}

func (d dock) bridgePeer(s settings) (bridgePeer, bool) {
	p, err := d.readPeer()
	ok := err == nil && s.Managed && s.Socket == DefaultSocket(d.home) &&
		p.Generation != "" && p.Generation == s.Generation && p.Boot > 0 && p.Boot == bootTime() &&
		p.Relay > 1 && p.Server > 1 && desktopPID() == p.Desktop && bridgeUI(p.Desktop, p.Parent) &&
		serverChild(p.Parent, p.Server) && desktopExecutable(p.Server) == bundledCLI &&
		serverChild(p.Server, p.Relay) && desktopExecutable(p.Relay) == d.file("codex")
	return p, ok
}

func (d dock) clearPeer(p bridgePeer) {
	// Never remove a replacement registration's receipt on a late exit.
	if current, err := d.readPeer(); err == nil && current == p {
		_ = os.Remove(d.file("peer.json"))
	}
}

// Dispatch by the installed executable, never by argv[0], command flags,
// HOME, or the GUI-wide selector. A normal tapit invocation stays in Cobra.
func DesktopCLI() (bool, error) {
	exe, err := os.Executable()
	if err != nil || !filepath.IsAbs(exe) || filepath.Base(exe) != "codex" || filepath.Base(filepath.Dir(exe)) != "codex-dock" {
		return false, nil
	}
	home := filepath.Dir(filepath.Dir(exe))
	args := os.Args[1:]
	if len(args) == 1 && args[0] == C.TAPIT_RELAY {
		// The relay deliberately has no HOME or Desktop environment.
		return true, (dock{home: home, dir: filepath.Dir(exe)}).relay()
	}
	pass := func() (bool, error) { return true, execBundled(exe, args, nil) }
	changed, mode := bridgeArgs(args, DefaultSocket(home))
	if mode == bridgePass || os.Getenv(variable) != "" || os.Getenv(localFlag) != "" {
		return pass()
	}
	root, parent := desktopPID(), os.Getppid()
	if !bridgeUI(root, parent) {
		return pass()
	}
	d, err := newDock(home)
	if err != nil || exe != d.file("codex") || !privateDir(home) || !privateDir(d.dir) || !d.owns() {
		return pass()
	}
	plan, err := d.readPlan()
	if err != nil || !d.bridgeActive() || os.Getppid() != parent || desktopPID() != root || !bridgeUI(root, parent) {
		return pass()
	}
	if mode == bridgeUnknownFlag {
		// Keep the same private invocation, even when recording fails.
		d.noteUnknownFlag(plan.Generation, root, parent)
		return pass()
	}
	return true, d.startBridge(plan, root, parent, args, changed)
}

// Keep Desktop's normal process environment and executable. Remove only our
// selector to prevent recursive launches. Only the selected server gets the
// explicitly saved launch settings, never the relay or a pass-through CLI.
func bundledEnv(exe string, inherited []string, env agents.LaunchEnv) []string {
	out := make([]string, 0, len(inherited)+len(env))
	for _, entry := range inherited {
		key, value, _ := strings.Cut(entry, "=")
		if key == cliVariable && value == exe {
			continue
		}
		if _, overridden := env[key]; !overridden {
			out = append(out, entry)
		}
	}
	for key, value := range env {
		out = append(out, key+"="+value)
	}
	return out
}

func execBundled(exe string, args []string, env agents.LaunchEnv) error {
	if env.Validate() != nil {
		return errBridge
	}
	return syscall.Exec(bundledCLI, append([]string{bundledCLI}, args...), bundledEnv(exe, os.Environ(), env))
}

// A single open file description, inherited only by the relay, owns the
// reservation from before the socket check until the stdio session ends.
// An abrupt exit releases the lock without a separate stale lock file.
func (d dock) bridgeLock(f *os.File) bool {
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !bridgePrivate(st) || st.Mode()&0100 == 0 {
		return false
	}
	path, err := os.Lstat(d.file("codex"))
	return err == nil && os.SameFile(path, st) && unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) == nil
}

func (d dock) reserveBridge(p bridgePeer) (*os.File, error) {
	fd, err := unix.Open(d.file("codex"), unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, errBridge
	}
	f := os.NewFile(uintptr(fd), "codex")
	if !d.bridgeLock(f) || p.Boot <= 0 || p.Generation == "" || !bridgeSocketFree(context.Background(), DefaultSocket(d.home)) {
		f.Close()
		return nil, errConflict
	}
	old, err := d.readPeer()
	if !os.IsNotExist(err) && (err != nil || old.Generation != p.Generation || old.Boot == p.Boot && (alive(old.Server) || alive(old.Relay))) {
		f.Close()
		return nil, errConflict
	}
	if atomicRecord(d.file("peer.json"), p) != nil {
		f.Close()
		return nil, errBridge
	}
	return f, nil
}

func (d dock) startBridge(plan dockPlan, desktop, parent int, original, args []string) error {
	exe := d.file("codex")
	p := bridgePeer{Desktop: desktop, Parent: parent, Server: os.Getpid(), Generation: plan.Generation, Boot: bootTime()}
	lock, err := d.reserveBridge(p)
	if err != nil {
		// A busy endpoint or simultaneous launch must leave the existing
		// service untouched. Desktop can still use its own private stdio.
		return execBundled(exe, original, plan.Env)
	}
	defer lock.Close()
	_ = os.Remove(d.file("diagnostic.json"))
	defer d.clearPeer(p) // Runs only when exec fails.
	private := func() error {
		d.clearPeer(p)
		return execBundled(exe, original, plan.Env)
	}
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return private()
	}
	defer null.Close()
	path := C.CString(exe)
	defer C.free(unsafe.Pointer(path))
	if os.Getppid() != parent {
		return errBridge
	}
	if C.spawnRelay(path, C.int(lock.Fd())) != 0 {
		return private()
	}
	// exec keeps the signed CLI directly under Desktop and preserves any
	// other descriptors Desktop supplied. Only the relay owns the pipes.
	if unix.Dup2(int(null.Fd()), 0) != nil || unix.Dup2(int(null.Fd()), 1) != nil {
		return errBridge
	}
	return execBundled(exe, args, plan.Env)
}
