//go:build darwin && cgo

package codex

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Run our own test executable in a dedicated helper role. Copies of macOS
// system utilities are not portable test fixtures on signed system volumes.
func TestBackendProcessFixture(t *testing.T) {
	if os.Getenv("TAPIT_TEST_CHILD_PROCESS") != "sleep" {
		return
	}
	time.Sleep(6 * time.Second)
}

func TestChildBackendsAreScoped(t *testing.T) {
	if got := backends(-1); len(got) != 1 || got[0] != -1 {
		t.Fatal(got)
	}
	dir := t.TempDir()
	fixture := filepath.Join(dir, "codex")
	testBin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("/bin/cp", testBin, fixture).Run(); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", "-c", `"$1" -test.run=^TestBackendProcessFixture$ & child=$!; trap 'kill "$child" 2>/dev/null || true; wait "$child" 2>/dev/null; exit 0' TERM; wait "$child"`, "_", fixture)
	cmd.Env = []string{"TAPIT_TEST_CHILD_PROCESS=sleep"}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Signal(syscall.SIGTERM); _ = cmd.Wait() }()
	var got []int
	for i := 0; i < 80; i++ {
		got = backends(cmd.Process.Pid)
		if len(got) == 1 && got[0] > 1 {
			if other := backends(got[0]); len(other) != 0 {
				t.Fatalf("leaf is not a parent %v", other)
			}
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("missing sandboxed child %v", got)
}
