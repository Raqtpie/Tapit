//go:build darwin && cgo

package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestDesktopBridgeDiagnostics(t *testing.T) {
	for _, args := range [][]string{
		{"app-server", "--new-desktop-option=private-data"},
		{"--config", "flag=true", "app-server", "--new-desktop-option", "private-data"},
	} {
		if out, mode := bridgeArgs(args, "/private/test.sock"); mode != bridgeUnknownFlag || out != nil {
			t.Fatal("unknown option must stay private")
		}
	}
	for _, args := range [][]string{
		{"exec", "app-server", "--future"}, {"app-server", "proxy", "--future"},
		{"app-server", "--print-startup-config"}, {"app-server", "--startup-oauth"},
		{"app-server", "--listen", "tcp://elsewhere"}, {"app-server", "--config", "--bad"},
	} {
		if _, mode := bridgeArgs(args, "/private/test.sock"); mode != bridgePass {
			t.Fatal("unrelated command reported as incompatible")
		}
	}
	d := dock{dir: t.TempDir()}
	d.noteUnknownFlag("gen", 100, 101)
	path := d.file("diagnostic.json")
	v, err := readRecord[bridgeDiagnostic](path)
	if err != nil || !v.matches("gen", 100, bootTime()) || v.matches("other", 100, bootTime()) || v.matches("gen", 102, bootTime()) ||
		v.matches("gen", 100, bootTime()-1) || v.Server != os.Getpid() {
		t.Fatalf("bad diagnostic %+v %v", v, err)
	}
	var keys map[string]any
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &keys) != nil || len(keys) != 6 || keys["Code"] != "unsupported-flag" {
		t.Fatal("unexpected diagnostic fields")
	}
	if d.privateStatus("other", 100, v.Boot) != "private" {
		t.Fatal("stale diagnostic")
	}
}

func TestDesktopBridgeStartupRetries(t *testing.T) {
	for _, err := range []error{io.EOF, io.ErrUnexpectedEOF, syscall.ECONNRESET} {
		if !transientHandshake(fmt.Errorf("dial: %w", err)) {
			t.Fatal(err)
		}
	}
	for _, err := range []error{errBridge, context.Canceled, context.DeadlineExceeded, errors.New("invalid response")} {
		if transientHandshake(err) {
			t.Fatal(err)
		}
	}
	for _, test := range []struct {
		name   string
		reject bool
		want   int
	}{{"EOF before upgrade", false, 2}, {"HTTP rejection", true, 1}} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ws, err := websocket.Accept(w, r, nil)
				if err == nil {
					defer ws.CloseNow()
					ws.Read(ctx)
				}
			}))
			defer srv.Close()
			n := 0
			ws, err := retryBridgeStartup(ctx, func() (*websocket.Conn, bool) {
				n++
				if n > 1 {
					c, e := net.Dial("tcp", srv.Listener.Addr().String())
					if e != nil {
						t.Fatal(e)
					}
					return bridgeHandshake(ctx, c)
				}
				a, b := net.Pipe()
				go func() {
					defer b.Close()
					http.ReadRequest(bufio.NewReader(b))
					if test.reject {
						io.WriteString(b, "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n")
					}
				}()
				return bridgeHandshake(ctx, a)
			})
			if ws != nil {
				ws.CloseNow()
			}
			if n != test.want || (err != nil) != test.reject {
				t.Fatal(n, err)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	n := 0
	_, err := retryBridgeStartup(ctx, func() (*websocket.Conn, bool) { n++; cancel(); return nil, true })
	if n != 1 || err == nil {
		t.Fatal("retry after cancellation")
	}
}
