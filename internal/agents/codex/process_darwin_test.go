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
	dir := t.TempDir()
	fixture := filepath.Join(dir, "codex")
	testBin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("/bin/cp", testBin, fixture).Run(); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(fixture, "-test.run=^TestBackendProcessFixture$")
	cmd.Env = []string{"TAPIT_TEST_CHILD_PROCESS=sleep"}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Signal(syscall.SIGTERM); _ = cmd.Wait() }()
	for i := 0; i < 80; i++ {
		if serverChild(os.Getpid(), cmd.Process.Pid) {
			if serverChild(os.Getppid(), cmd.Process.Pid) || serverChild(cmd.Process.Pid, cmd.Process.Pid) {
				t.Fatal("unrelated parent matched")
			}
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("missing sandboxed child")
}
