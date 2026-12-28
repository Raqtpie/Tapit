package lifecycle

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestMaintenanceCrash(t *testing.T) {
	const env = "TAPIT_TEST_MAINTENANCE"
	if os.Getenv(env) == "child" {
		unlock, err := Lock(".")
		if err != nil {
			t.Fatal(err)
		}
		defer unlock()
		fmt.Println("locked")
		_, _ = io.Copy(io.Discard, os.Stdin)
		return
	}
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestMaintenanceCrash$")
	cmd.Dir = dir
	cmd.Env = []string{env + "=child"}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || line != "locked\n" {
		t.Fatalf("child lock: %q %v", line, err)
	}
	path := filepath.Join(dir, ".tapit-maintenance")
	if _, err = Lock(dir); err == nil {
		t.Fatal("cross-process contention lost")
	}
	if err = os.Mkdir(path, 0700); err == nil {
		t.Fatal("directory replaced a held lock")
	}
	if err = cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if _, err = os.Lstat(path); err != nil {
		t.Fatal("test expected a crash residue", err)
	}
	unlock, err := Lock(dir)
	if err != nil {
		t.Fatal("crash recovery", err)
	}
	unlock()
	if err = os.Mkdir(path, 0700); err != nil {
		t.Fatal("foreign directory after normal release", err)
	}
	unlock()
	if _, err = Lock(dir); err == nil {
		t.Fatal("stole a foreign directory lock")
	}
	if err = os.Remove(path); err != nil {
		t.Fatal("modified foreign directory", err)
	}
}

func TestLockRefusesForeignObjects(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".tapit-maintenance")
	if err := os.WriteFile(path, []byte("foreign"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Lock(dir); err == nil {
		t.Fatal("took nonempty file")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "foreign" {
		t.Fatal("modified foreign file")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	other := filepath.Join(dir, "other")
	if err := os.WriteFile(other, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, link := range []func(string, string) error{os.Symlink, os.Link} {
		if err := link(other, path); err != nil {
			t.Fatal(err)
		}
		if _, err := Lock(dir); err == nil {
			t.Fatal("followed a link")
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	unlock, err := Lock(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(other, path); err != nil {
		t.Fatal(err)
	}
	unlock()
	if _, err = os.Lstat(path); err != nil {
		t.Fatal("removed replacement file")
	}
}
