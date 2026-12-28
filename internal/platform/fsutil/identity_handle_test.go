//go:build unix || windows

package fsutil

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestIdentityAcrossPathAndOpenHandle(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "test.txt")
	if err := os.WriteFile(path, []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	check := func(name string, single bool) FileIdentity {
		t.Helper()
		info, err := os.Lstat(name)
		if err != nil {
			t.Fatal(err)
		}
		initial, ok := IdentityAt(name, info)
		if !ok || initial.SingleLink() != single {
			t.Fatal("unexpected path identity", initial)
		}
		f, err := os.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if !info.IsDir() {
			var buf [1]byte
			if _, err = f.Read(buf[:]); err != nil {
				t.Fatal(err)
			}
		}
		opened, ok := IdentityFile(f)
		if !ok || initial != opened {
			t.Fatalf("identity changed after read: %+v -> %+v", initial, opened)
		}
		return initial
	}
	initial := check(path, true)
	if err := os.WriteFile(path, []byte("longer"), 0600); err != nil {
		t.Fatal(err)
	}
	updated := check(path, true)
	if initial.ID() != updated.ID() || initial == updated {
		t.Fatal("failed to distinguish revision and identity")
	}
	link := filepath.Join(root, "alias.txt")
	if err := os.Link(path, link); err != nil {
		t.Skip("hard links not available", err)
	}
	if check(link, false).ID() != initial.ID() {
		t.Fatal("hard link should denote the same file")
	}
	dir, err := os.Lstat(root)
	if err != nil {
		t.Fatal(err)
	}
	if id, ok := IdentityAt(root, dir); !ok || id.ID() == initial.ID() {
		t.Fatal("directory identity")
	}
}

func TestRegistrationPathSpelling(t *testing.T) {
	tests := map[string]string{"relative/../path": "relative/../path", "/tmp/test": "/tmp/test", "/var/a/../b": "/var/a/../b", "/tmpname": "/tmpname"}
	switch runtime.GOOS {
	case "darwin":
		tests["/tmp/test"] = "/private/tmp/test"
		tests["/var/a/../b"] = "/private/var/a/../b"
	case "windows":
		tests = map[string]string{"d:/Path/Mixed": "D:\\Path\\Mixed", "D:/../candidate": "D:\\..\\candidate", "//host/share/name": "\\\\host\\share\\name"}
	}
	for input, want := range tests {
		if got := RegistrationPath(input); got != want {
			t.Errorf("path %q: got %q, want %q", input, got, want)
		}
	}
}
