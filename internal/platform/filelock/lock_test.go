package filelock

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDirectoryContentionAndRelease(t *testing.T) {
	name := t.TempDir()
	open := func() *os.File {
		f, err := os.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close() })
		return f
	}
	a, b := open(), open()
	free, err := LockDir(a, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer free()
	start := time.Now()
	if _, err = LockDir(b, 15*time.Millisecond); !errors.Is(err, ErrBusy) || time.Since(start) < 15*time.Millisecond {
		t.Fatal("did not wait for held directory", err)
	}
	free()
	second, err := LockDir(b, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer second()
	free()
	if _, err = LockDir(a, 0); !errors.Is(err, ErrBusy) {
		t.Fatal("double release affected next owner", err)
	}
	second()
	if files, err := os.ReadDir(name); err != nil || len(files) != 0 {
		t.Fatal("directory left with artifacts", files, err)
	}
}

func TestFileLockPreservesModifiedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "guard")
	f, err := Try(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Try(path); !errors.Is(err, ErrBusy) {
		t.Fatal("contention lost", err)
	}
	if _, err = f.Write([]byte("occupied")); err != nil {
		t.Fatal(err)
	}
	RemoveAndClose(f)
	if b, err := os.ReadFile(path); err != nil || string(b) != "occupied" {
		t.Fatal("modified lock removed", err)
	}
	if _, err = Try(path); !errors.Is(err, ErrUnsafe) {
		t.Fatal("nonempty file claimed", err)
	}
}
