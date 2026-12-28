//go:build darwin || linux

package cli

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBusyCheckConsultsLiveHook(t *testing.T) {
	// Keep socket names short on Darwin.
	home, e := os.MkdirTemp("/tmp", "tap-m-")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	root := filepath.Join(home, "agy")
	if e = os.Mkdir(root, 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(root, "enabled"), []byte("projects"), 0600); e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(root, "bridge.sock")
	l, e := net.Listen("unix", path)
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	go func() {
		for _, pending := range []bool{true, false} {
			conn, e := l.Accept()
			if e != nil {
				return
			}
			_, _ = bufio.NewReader(conn).ReadString('\n')
			_, _ = fmt.Fprintf(conn, `{"ok":true,"data":{"id":"projects","hook_pending":%t}}`, pending)
			conn.Close()
		}
	}()
	if err := busyCheck(t.Context(), home); err == nil || !strings.Contains(err.Error(), "AGY") {
		t.Fatal("live approval was ignored")
	}
	if err := busyCheck(t.Context(), home); err != nil {
		t.Fatal(err)
	}
}
