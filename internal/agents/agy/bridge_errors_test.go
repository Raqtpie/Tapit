package agy

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tapit/protocol/session"
)

func TestLinkStartBudgetAndReasons(t *testing.T) {
	const hostBudget = 5*5*time.Second + 12*time.Second + 500*time.Millisecond
	if callBudget("start") <= hostBudget || callBudget("send") <= 17*time.Second {
		t.Fatal("adapter can time out before Link has exhausted its own waits")
	}
	if !errors.Is(bridgeError(t.Context(), os.ErrDeadlineExceeded), ErrUnavailable) {
		t.Fatal("lost uncertainty classification")
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(bridgeError(cancelled, nil), context.Canceled) {
		t.Fatal("caller cancellation lost")
	}
	for _, code := range []string{"model_changed", "index_busy", "start_unconfirmed", "send_timeout", "PRIVATE", ""} {
		t.Run(code, func(t *testing.T) {
			dir, err := os.MkdirTemp("", "agerr-")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(dir)
			c := Client{CreateEnabled: true, socket: filepath.Join(dir, "bridge.sock")}
			listener, err := net.Listen("unix", c.socket)
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			sent := make(chan error, 1)
			go func() {
				conn, e := listener.Accept()
				if e == nil {
					defer conn.Close()
					var req struct{ Op string }
					if e = json.NewDecoder(conn).Decode(&req); e == nil && req.Op == "start" {
						e = json.NewEncoder(conn).Encode(map[string]any{"ok": false, "error": code})
					}
				}
				sent <- e
			}()
			_, err = c.Start(t.Context(), session.Start{Agent: "agy", Project: "demo", Text: "- item"})
			if !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), "PRIVATE") {
				t.Fatal(err)
			}
			if sendErr := <-sent; sendErr != nil {
				t.Fatal(sendErr)
			}
			var link *LinkError
			_, known := failureDescriptions[code]
			if errors.As(err, &link) != known || known && link.Code != code {
				t.Fatal("incorrect Link failure classification", err)
			}
		})
	}
}
