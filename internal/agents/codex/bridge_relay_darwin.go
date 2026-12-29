//go:build darwin && cgo

package codex

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/coder/websocket"
)

const bridgeFrameLimit = 64 << 20

func (d dock) relay() error {
	lock := os.NewFile(3, "codex")
	if lock == nil || !privateDir(d.home) || !privateDir(d.dir) || !d.bridgeLock(lock) {
		return errors.New("Desktop relay does not own the CLI reservation")
	}
	defer lock.Close()
	p, err := d.readPeer()
	if err != nil || p.Server <= 1 || p.Server != os.Getppid() || p.Relay != 0 ||
		p.Boot <= 0 || p.Boot != bootTime() || p.Generation == "" || p.Desktop <= 1 || p.Parent <= 1 {
		return errors.New("Desktop relay does not match the starting server")
	}
	defer func() {
		d.stopBridgeParent(p)
		d.clearPeer(p)
	}()
	// Let a broken stdout reach the cleanup path as EPIPE.
	signal.Ignore(syscall.SIGPIPE)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGHUP, os.Interrupt)
	defer stop()
	go func(p bridgePeer) {
		for pause(ctx, 500*time.Millisecond) {
			if os.Getppid() != p.Server || !alive(p.Desktop) || !alive(p.Parent) || bridgeOrphan(p.Server) {
				stop()
				return
			}
		}
	}(p)
	start, cancel := context.WithTimeout(ctx, 18*time.Second)
	ws, err := bridgeDial(start, DefaultSocket(d.home), p.Server)
	cancel()
	if err != nil {
		return err
	}
	return frameBridge(ctx, ws, os.Stdin, os.Stdout, func() error {
		if current, err := d.readPeer(); err != nil || current != p ||
			!serverChild(p.Parent, p.Server) || !serverChild(p.Server, os.Getpid()) {
			return errBridge
		}
		next := p
		next.Relay = os.Getpid()
		if atomicRecord(d.file("peer.json"), next) != nil {
			return errBridge
		}
		p = next
		return nil
	})
}

// Desktop may quit between spawning this relay and its first handshake.
// The relay's actual parent is pinned across exec. Never target a listener
// or a PID discovered on disk. Allow the launcher a bounded interval to
// become the signed CLI, and only request normal shutdown of that parent.
func (d dock) stopBridgeParent(p bridgePeer) {
	for until := time.Now().Add(2 * time.Second); ; {
		parent := os.Getppid()
		if parent <= 1 || parent != p.Server || !serverChild(parent, os.Getpid()) {
			return
		}
		switch desktopExecutable(parent) {
		case bundledCLI:
			if !serverChild(p.Parent, parent) && !bridgeOrphan(parent) {
				return
			}
			if os.Getppid() == parent {
				_ = syscall.Kill(parent, syscall.SIGTERM)
			}
			return
		case d.file("codex"), "":
			if time.Now().After(until) {
				return
			}
			time.Sleep(25 * time.Millisecond)
		default:
			return
		}
	}
}

// One Desktop stream, one WebSocket. No RPC injection, request remapping,
// persistent transcript, logging, replay or reconnect on a broken stream.
func frameBridge(ctx context.Context, ws *websocket.Conn, in io.Reader, out io.Writer, ready func() error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer ws.CloseNow()
	done := make(chan error, 1)
	go func() {
		defer cancel()
		lines := bufio.NewScanner(in)
		lines.Buffer(make([]byte, 64<<10), bridgeFrameLimit)
		for lines.Scan() {
			line := lines.Bytes()
			if len(bytes.TrimSpace(line)) == 0 {
				continue
			}
			if !json.Valid(line) || ws.Write(ctx, websocket.MessageText, line) != nil {
				done <- errBridge
				return
			}
		}
		if lines.Err() != nil {
			done <- errBridge
			return
		}
		done <- nil
	}()
	for {
		typ, msg, err := ws.Read(ctx)
		if err != nil {
			select {
			case e := <-done:
				return e
			default:
			}
			if websocket.CloseStatus(err) == websocket.StatusNormalClosure || errors.Is(err, context.Canceled) {
				return nil
			}
			return errBridge
		}
		if typ != websocket.MessageText {
			return errBridge
		}
		if bytes.IndexAny(msg, "\r\n") >= 0 {
			var one bytes.Buffer
			if json.Compact(&one, msg) != nil {
				return errBridge
			}
			msg = one.Bytes()
		} else if !json.Valid(msg) {
			return errBridge
		}
		if _, err := out.Write(append(msg, '\n')); err != nil {
			return errBridge
		}
		if ready != nil {
			var reply packet
			if json.Unmarshal(msg, &reply) != nil {
				return errBridge
			}
			if reply.Method != "" || len(reply.ID) == 0 || string(reply.ID) == "null" || len(reply.Result) == 0 || len(reply.Error) > 0 {
				continue // Notifications and failed requests do not establish readiness.
			}
			if err := ready(); err != nil {
				return err
			}
			ready = nil
		}
	}
}
