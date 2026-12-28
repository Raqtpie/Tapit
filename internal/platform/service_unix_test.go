//go:build darwin || linux

package platform

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const syntheticListen = "127.0.0.1:7453"

func syntheticHome(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	home := filepath.Join(root, `Tapit %x $HOME "quoted" test`)
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	return home
}

func checkService(t *testing.T, manager ServiceManager, home string) {
	t.Helper()
	ctx := t.Context()
	for _, s := range []string{"127.0.0.1:0", "[::1]:0000", "192.0.2.3:80", "other"} {
		if _, err := manager.Install(ctx, home, s); err == nil {
			t.Fatal("unexpected listener", s)
		}
	}
	if v, e := manager.Status(ctx, home); e != nil || v != ServiceNotInstalled {
		t.Fatal("initial state", v, e)
	}
	if fresh, err := manager.Install(ctx, home, syntheticListen); err != nil || !fresh {
		t.Fatal("install", fresh, err)
	}
	if fresh, err := manager.Install(ctx, home, syntheticListen); err != nil || fresh {
		t.Fatal("repeat", fresh, err)
	}
	if v, e := manager.Status(ctx, home); e != nil || v != ServiceLoaded {
		t.Fatal("loaded", v, e)
	}
	if err := manager.Restart(ctx, home, syntheticListen); err != nil {
		t.Fatal("restart", err)
	}
	var logs strings.Builder
	if err := manager.Logs(ctx, home, &logs); err != nil || logs.String() != "sample" {
		t.Fatal("logs", err)
	}
	if err := manager.Uninstall(ctx, home+"-other"); !errors.Is(err, errForeign) {
		t.Fatal("uninstalled another profile", err)
	}
	if err := manager.Logs(ctx, home+"-other", io.Discard); !errors.Is(err, errForeign) {
		t.Fatal("read another profile's logs", err)
	}
	if err := manager.Uninstall(ctx, home); err != nil {
		t.Fatal("uninstall", err)
	}
	if _, err := os.Lstat(filepath.Join(home, "daemon-service")); !os.IsNotExist(err) {
		t.Fatal("left service binary")
	}
	if err := manager.Uninstall(ctx, home); err != nil {
		t.Fatal("repeat uninstall", err)
	}
}

func TestSystemdUserService(t *testing.T) {
	home := syntheticHome(t)
	u, err := unitFor(home)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(u.manifest()), `Tapit %%x $$HOME \"quoted\" test`) {
		t.Fatal("unescaped systemd arguments")
	}
	if _, err := unitFor(home + "\nExecStart=/bin/false"); err == nil {
		t.Fatal("accepted multiline command")
	}
	active := false
	var controls []string
	m := systemdManager{
		control: func(ctx context.Context, w io.Writer, args ...string) error {
			if args[0] == "show" {
				if _, err := os.Stat(u.path); os.IsNotExist(err) {
					_, e := io.WriteString(w, "LoadState=not-found\nActiveState=inactive\nFragmentPath=\nDropInPaths=\n")
					return e
				}
				state := "inactive"
				if active {
					state = "active"
				}
				_, e := fmt.Fprintf(w, "LoadState=loaded\nFragmentPath=%s\nDropInPaths=\nActiveState=%s\n", u.path, state)
				return e
			}
			controls = append(controls, args[0])
			switch args[0] {
			case "daemon-reload":
			case "enable", "restart":
				active = true
			case "disable":
				active = false
			default:
				t.Fatal("unknown action", args)
			}
			return nil
		},
		journal: func(_ context.Context, w io.Writer, args ...string) error {
			if len(args) != 2 || args[0] != "_SYSTEMD_USER_UNIT="+unitName || args[1] != "_EXE="+u.exe {
				t.Fatal("unbound log request", args)
			}
			_, err := io.WriteString(w, "sample")
			return err
		},
		reachable: func(_ context.Context, profile, listen string) bool {
			return active && profile == home && listen == syntheticListen
		},
	}
	checkService(t, m, home)
	if got := strings.Join(controls, ","); got != "daemon-reload,enable,enable,restart,disable,daemon-reload" {
		t.Fatal(got)
	}
}

func TestRefuseForeignSystemdService(t *testing.T) {
	home := syntheticHome(t)
	u, err := unitFor(home)
	if err != nil {
		t.Fatal(err)
	}
	if err = stageService(u.home, u.dir, u.exe, u.path, u.manifest()); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{
		"DropInPaths=/etc/systemd/user/other.conf\n",
		"DropInPaths=\nFragmentPath=/other\n",
		"",
	} {
		m := systemdManager{control: func(_ context.Context, w io.Writer, args ...string) error {
			if args[0] != "show" {
				t.Fatal("changed foreign unit", args)
			}
			_, err := fmt.Fprintf(w, "FragmentPath=%s\nActiveState=active\nLoadState=loaded\n%s", u.path, suffix)
			return err
		}}
		if err := m.Uninstall(t.Context(), home); !errors.Is(err, errForeign) {
			t.Fatal("unexpected result", err)
		}
	}
	if !u.owns() {
		t.Fatal("modified owned unit")
	}
	if err = os.WriteFile(u.path, append(u.manifest(), []byte("Environment=OTHER=1\n")...), 0600); err != nil {
		t.Fatal(err)
	}
	if u.owns() {
		t.Fatal("accepted altered unit")
	}
}
