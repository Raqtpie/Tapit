package cli_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"tapit/internal/cli"
	"tapit/internal/lifecycle"
)

func TestInstallLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix file replacement")
	}
	user := t.TempDir()
	home := filepath.Join(user, "profile")
	t.Setenv("HOME", user)
	t.Setenv("TAPIT_HOME", home)
	dir := filepath.Join(user, "tools")
	path := filepath.Join(dir, "tapit")
	run := func(op string, more ...string) error {
		var b bytes.Buffer
		args := append([]string{op, "--bin-dir", dir}, more...)
		return cli.Run(t.Context(), args, &b, &b, "0.2.1-dev")
	}
	for _, op := range []string{"install", "install", "upgrade"} {
		if e := run(op); e != nil {
			t.Fatal(op, e)
		}
	}
	if _, e := os.Stat(home); !os.IsNotExist(e) {
		t.Fatal("CLI created an identity or configuration")
	}
	t.Setenv("TAPIT_HOME", user)
	if e := run("uninstall"); !errors.Is(e, lifecycle.ErrForeign) {
		t.Fatal("profile mismatch", e)
	}
	t.Setenv("TAPIT_HOME", home)
	if err := os.MkdirAll(home, 0700); err != nil {
		t.Fatal(err)
	}
	if e := os.WriteFile(filepath.Join(home, "keep"), []byte("pairing fixture"), 0600); e != nil {
		t.Fatal(e)
	}
	workerConfig := filepath.Join(home, "codex.json")
	if e := os.WriteFile(workerConfig, []byte("unavailable independent launcher"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := run("upgrade"); e == nil {
		t.Fatal("full upgrade must validate the worker")
	}
	if e := run("upgrade", "--skip-codex-worker"); e != nil {
		t.Fatal(e)
	}
	if data, e := os.ReadFile(workerConfig); e != nil || string(data) != "unavailable independent launcher" {
		t.Fatal("changed worker config")
	}
	if e := run("upgrade", "--skip-daemon"); e == nil {
		t.Fatal("skipping device daemon must still validate Codex")
	}
	if e := os.Remove(workerConfig); e != nil {
		t.Fatal(e)
	}
	service := filepath.Join(home, "daemon-service")
	if e := os.Mkdir(service, 0700); e != nil {
		t.Fatal(e)
	}
	if e := run("upgrade"); e == nil {
		t.Fatal("full upgrade must still validate the shared service")
	}
	if e := run("upgrade", "--skip-daemon"); e != nil {
		t.Fatal(e)
	}
	if e := os.Remove(service); e != nil {
		t.Fatal("skipped daemon directory changed", e)
	}
	if e := run("uninstall"); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Lstat(path); !os.IsNotExist(e) {
		t.Fatal("CLI remained")
	}
	if _, e := os.Stat(filepath.Join(home, "keep")); e != nil {
		t.Fatal("removed profile")
	}
	if e := os.WriteFile(path, []byte("other program"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := run("install"); !errors.Is(e, lifecycle.ErrForeign) {
		t.Fatal("overwrote unmanaged file", e)
	}
}
