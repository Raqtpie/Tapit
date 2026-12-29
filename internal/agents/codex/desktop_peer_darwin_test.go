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

func TestDesktopHelperRoles(t *testing.T) {
	paths := map[int]string{
		10: bundle + "/MacOS/ChatGPT",
		11: bundle + "/Frameworks/Codex Framework.framework/Versions/159.0.1/Helpers/Codex (Aperitif).app/Contents/MacOS/Codex (Aperitif)",
		12: spotHelper, 13: bundledCLI, 14: bundledCLI, 15: "/tmp/codex", 16: bundledCLI,
	}
	exe := func(pid int) string { return paths[pid] }
	var roles desktopRoles
	roles.observe(10, 10, 11, false, exe)
	roles.observe(10, 10, 12, false, exe)
	roles.observe(10, 10, 13, true, exe)
	roles.observe(10, 12, 14, true, exe)
	if !roles.main || !roles.spot || len(roles.ui) != 1 || roles.ui[0] != 11 || roles.unknown {
		t.Fatalf("wrong roles %+v", roles)
	}
	for _, test := range [][2]int{{10, 15}, {10, 16}, {12, 16}, {11, 16}, {13, 16}, {10, 17}} {
		extra := roles
		extra.observe(10, test[0], test[1], true, exe)
		if !extra.unknown {
			t.Errorf("accepted ambiguous helper %+v", test)
		}
	}
	var nested desktopRoles
	nested.observe(10, 11, 12, false, exe)
	nested.observe(10, 12, 14, true, exe)
	if !nested.unknown {
		t.Fatal("accepted Spot outside direct children")
	}
	if !desktopPrivate(-1, progress{}, "") || desktopPrivate(0, progress{}, "") {
		t.Fatal("unknown and absent desktop must differ")
	}
}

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
