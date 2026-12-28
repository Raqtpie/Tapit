package launchagent

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestPlutilRoundTripAndPrivateOwnership(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.plist")
	job := sample
	for _, restart := range []bool{false, true} {
		job.RestartOnFailure = restart
		if err := os.WriteFile(path, job.Manifest(), 0600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("/usr/bin/plutil", "-convert", "xml1", "-o", "-", "--", path)
		cmd.Env = []string{"HOME=" + dir, "PATH=/usr/bin:/bin", "TMPDIR=" + dir}
		raw, err := cmd.CombinedOutput()
		if err != nil || !job.matches(raw) || !job.Owns(path) {
			t.Fatalf("plutil round trip: %v %s", err, raw)
		}
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if job.Owns(path) {
		t.Fatal("public file")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(path, path+".copy"); err != nil || job.Owns(path) {
		t.Fatal("hard link", err)
	}
}
