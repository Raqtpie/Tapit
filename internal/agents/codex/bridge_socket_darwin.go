//go:build darwin && cgo

package codex

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/sys/unix"
	"tapit/internal/localipc"
)

func bridgePrivate(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Geteuid() && info.Mode().Perm()&0077 == 0
}

// A normal CLI exit removes the endpoint. After a crash, accept only a
// private, unchanged socket that explicitly refuses a local connection.
// The bundled CLI can publish a link into its private per-user directory.
// Do not remove files, chase arbitrary links, or probe a foreign endpoint.
func bridgeSocketFree(ctx context.Context, path string) bool {
	if ctx.Err() != nil || !filepath.IsAbs(path) || !privateDir(filepath.Dir(path)) {
		return false
	}
	entry, err := os.Lstat(path)
	if err != nil {
		return os.IsNotExist(err)
	}
	if entry.Mode()&os.ModeSymlink != 0 {
		link, err := os.Readlink(path)
		st, ok := entry.Sys().(*syscall.Stat_t)
		if err != nil || !ok || int(st.Uid) != os.Geteuid() || !bridgeDaemonLink(link) {
			return false
		}
		parent, err := os.Lstat(filepath.Dir(link))
		if err != nil && !os.IsNotExist(err) || err == nil && (!parent.IsDir() || !bridgePrivate(parent)) {
			return false
		}
		target, err := os.Lstat(link)
		if os.IsNotExist(err) {
			// Reboot may clear the vendor's temporary directory while
			// leaving the private profile's symlink in place.
			final, e := os.Lstat(path)
			return e == nil && os.SameFile(entry, final)
		}
		if err != nil || target.Mode()&os.ModeSocket == 0 {
			return false
		}
	} else if entry.Mode()&os.ModeSocket == 0 {
		return false
	}
	before, err := localipc.PrivateSocket(path)
	if err != nil || !bridgePrivate(before) {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	conn, err := localipc.DialContext(ctx, path)
	if err == nil {
		conn.Close()
		return false
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		return false
	}
	after, err := localipc.PrivateSocket(path)
	final, e := os.Lstat(path)
	return err == nil && e == nil && os.SameFile(entry, final) && os.SameFile(before, after)
}

func bridgeDaemonLink(link string) bool {
	base := filepath.Base(link)
	if filepath.Clean(link) != link || len(base) != 64 {
		return false
	}
	dir := "codex-daemon-" + strconv.Itoa(os.Geteuid())
	if filepath.Dir(link) != "/private/tmp/"+dir && filepath.Dir(link) != "/tmp/"+dir {
		return false
	}
	_, err := hex.DecodeString(base)
	return err == nil
}

// Match the exact connected descriptor before any HTTP or RPC bytes leave
// Tapit. A socket pathname or PID in a receipt is insufficient on its own.
func bridgeConnectionPID(conn net.Conn) (int, error) {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return 0, errBridge
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return 0, errBridge
	}
	var pid int
	var opErr error
	err = raw.Control(func(fd uintptr) {
		pid, opErr = unix.GetsockoptInt(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERPID)
	})
	if err != nil || opErr != nil || pid <= 1 {
		return 0, errBridge
	}
	return pid, nil
}

func bridgeConnect(ctx context.Context, path string, server int) (net.Conn, error) {
	conn, err := localipc.DialContext(ctx, path)
	if err != nil {
		return nil, err
	}
	if pid, e := bridgeConnectionPID(conn); e != nil || pid != server || desktopExecutable(pid) != bundledCLI {
		conn.Close()
		return nil, errBridge
	}
	return conn, nil
}

func bridgeClient(ctx context.Context, cfg settings, server int) (*client, error) {
	if server <= 1 || desktopExecutable(server) != bundledCLI {
		return nil, errBridge
	}
	return dialSocket(ctx, cfg, func(ctx context.Context, path string) (net.Conn, error) {
		return bridgeConnect(ctx, path, server)
	})
}

// The relay starts before its parent execs the signed CLI. Wait for its
// private listener, verify it on both sides of the WebSocket handshake and
// never follow redirects, reconnect a broken stream or use a TCP fallback.
func bridgeDial(ctx context.Context, path string, server int) (*websocket.Conn, error) {
	return retryBridgeStartup(ctx, func() (*websocket.Conn, bool) {
		if os.Getppid() != server {
			return nil, false
		}
		before, err := localipc.PrivateSocket(path)
		if err != nil || !bridgePrivate(before) || desktopExecutable(server) != bundledCLI {
			return nil, true
		}
		conn, err := bridgeConnect(ctx, path, server)
		if err != nil {
			return nil, !errors.Is(err, errBridge)
		}
		ws, retry := bridgeHandshake(ctx, conn)
		if ws == nil {
			return nil, retry
		}
		after, err := localipc.PrivateSocket(path)
		pid, peerErr := bridgeConnectionPID(conn)
		if err != nil || !os.SameFile(before, after) || peerErr != nil || pid != server ||
			desktopExecutable(pid) != bundledCLI || os.Getppid() != server {
			ws.CloseNow()
			return nil, false
		}
		ws.SetReadLimit(bridgeFrameLimit)
		return ws, false
	})
}

// Only the initial handshake can retry. Revalidate the listener and peer on
// every attempt under the original deadline. No frames have been sent yet.
func retryBridgeStartup(ctx context.Context, attempt func() (*websocket.Conn, bool)) (*websocket.Conn, error) {
	for delay := 80 * time.Millisecond; ctx.Err() == nil; delay = min(2*delay, 500*time.Millisecond) {
		ws, retry := attempt()
		if ws != nil {
			return ws, nil
		}
		if !retry || !pause(ctx, delay) {
			break
		}
	}
	return nil, errBridge
}

func bridgeHandshake(ctx context.Context, conn net.Conn) (*websocket.Conn, bool) {
	tr := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return conn, nil
	}}
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	ws, resp, err := websocket.Dial(ctx, "ws://localhost/rpc", &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		conn.Close()
		return nil, resp == nil && transientHandshake(err)
	}
	return ws, false
}

func transientHandshake(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET)
}
