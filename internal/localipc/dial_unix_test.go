//go:build unix

package localipc

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPrivateStream(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "ipc-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "service.sock")
	listen := func() net.Listener {
		l, e := net.Listen("unix", path)
		if e != nil {
			t.Fatal(e)
		}
		if e = os.Chmod(path, 0600); e != nil {
			l.Close()
			t.Fatal(e)
		}
		return l
	}
	l := listen()
	defer l.Close()
	before, err := PrivateSocket(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	c, err := DialContext(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.LocalAddr().Network() != "unix" || c.RemoteAddr().String() != path {
		t.Fatal("wrong transport")
	}
	peer, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if err = os.Chmod(path, 0660); err != nil {
		t.Fatal(err)
	}
	if _, err = PrivateSocket(path); !errors.Is(err, os.ErrPermission) {
		t.Fatal("accepted shared path")
	}
	if err = os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	next := listen()
	defer next.Close()
	after, err := PrivateSocket(path)
	if err != nil || os.SameFile(before, after) {
		t.Fatal("missed endpoint replacement")
	}
	file := filepath.Join(dir, "plain")
	if err = os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = PrivateSocket(file); !errors.Is(err, os.ErrPermission) {
		t.Fatal("accepted regular file")
	}
	cancel()
	if _, err = DialContext(ctx, path); !errors.Is(err, context.Canceled) {
		t.Fatal("ignored caller cancellation")
	}
}
