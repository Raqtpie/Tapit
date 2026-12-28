//go:build unix

package localipc

import (
	"os"
	"path/filepath"
	"testing"
)

// Renaming the original endpoint is deliberately different from
// unlinking it: both inodes remain live for this identity check.
func TestListenerOnlyRetiresItsOwnSocket(t *testing.T) {
	dir, err := os.MkdirTemp("", "ipc-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	address := filepath.Join(dir, "test.sock")
	first, err := Listen(address)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if _, err = PrivateSocket(address); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(address, address+".old"); err != nil {
		t.Fatal(err)
	}
	second, err := Listen(address)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if err = first.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = PrivateSocket(address); err != nil {
		t.Fatal("closing the original listener removed its replacement", err)
	}
	if err = second.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Lstat(address); !os.IsNotExist(err) {
		t.Fatal("socket left on shutdown", err)
	}
	if err = os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if unexpected, err := Listen(address); err == nil {
		unexpected.Close()
		t.Fatal("bound in a shared directory")
	}
}
