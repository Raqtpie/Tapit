//go:build darwin && cgo

package codex

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestDesktopSocketFixture(t *testing.T) {
	path := os.Getenv("TAPIT_TEST_DESKTOP_SOCKET")
	if path == "" {
		return
	}
	c, err := net.DialTimeout("unix", path, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Println("connected")
	_, _ = io.Copy(io.Discard, os.Stdin)
}

func TestDesktopSocketPair(t *testing.T) {
	dir, err := os.MkdirTemp("/private/tmp", "tapit-peer-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "endpoint")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	server := os.Getpid()
	if unixPeer(os.Getppid(), server, path) {
		t.Fatal("listener alone matched")
	}
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "-test.run=^TestDesktopSocketFixture$")
	cmd.Env = append(os.Environ(), "TAPIT_TEST_DESKTOP_SOCKET="+path)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close(); _ = cmd.Wait() }()
	if err = listener.SetDeadline(time.Now().Add(6 * time.Second)); err != nil {
		t.Fatal(err)
	}
	stream, err := listener.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || line != "connected\n" {
		t.Fatal("fixture did not connect", err)
	}
	pid := cmd.Process.Pid
	if !unixPeer(pid, server, path) {
		t.Fatal("live pair not recognized")
	}
	if unixPeer(pid, server, path+"-wrong") || unixPeer(pid, os.Getppid(), path) || unixPeer(server, pid, path) || unixPeer(server, server, path) {
		t.Fatal("matched unrelated endpoint or wrong direction")
	}
	if err = stream.Close(); err != nil {
		t.Fatal(err)
	}
	if unixPeer(pid, server, path) {
		t.Fatal("accepted closed connection")
	}
}
