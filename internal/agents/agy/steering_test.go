package agy

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"testing"
	"time"

	"tapit/internal/agents"
	"tapit/protocol/message"
)

func TestSteerRequiresVerifiedInvocation(t *testing.T) {
	c := &Client{sessionID: "one"}
	q := message.Steer{SessionID: "one", TurnID: "0", Text: "  仅补充原文\n  "}
	if slices.Contains(c.Capabilities(), "message.steer") || !errors.Is(c.Steer(t.Context(), q), agents.ErrPromptNotSubmitted) {
		t.Fatal("older Link enabled steering")
	}
	c.GuideBound = true
	if !slices.Contains(c.Capabilities(), "message.steer") {
		t.Fatal("missing capability")
	}
	for _, invalid := range []message.Steer{
		{SessionID: "two", TurnID: "0", Text: "text"},
		{SessionID: "one", TurnID: "idle", Text: "text"},
		{SessionID: "one", TurnID: "0", Text: " /not-a-command"},
	} {
		if !errors.Is(c.Steer(t.Context(), invalid), agents.ErrPromptNotSubmitted) {
			t.Fatal("invalid request reached Link")
		}
	}
	if runtime.GOOS == "windows" {
		t.Skip("Unix Link")
	}
	dir, err := os.MkdirTemp("/tmp", "agymid-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	c.socket = filepath.Join(dir, "s")
	socket, err := net.Listen("unix", c.socket)
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	for _, tc := range []struct {
		json string
		want error
	}{
		{`{"ok":true,"data":{"steered":true,"phase":"PreInvocation"}}`, nil},
		{`{"ok":true,"data":{"steered":true,"phase":"PostInvocation"}}`, nil},
		{`{"ok":true,"data":{"not_submitted":true}}`, agents.ErrPromptNotSubmitted},
		{`{"ok":true,"data":{"steered":true,"phase":"queued"}}`, ErrUnavailable},
		{`{"ok":true,"data":{"not_submitted":true,"steered":true}}`, ErrUnavailable},
		{`{"ok":false,"error":"host_timeout"}`, ErrUnavailable},
		{"", ErrUnavailable},
	} {
		done := make(chan error, 1)
		go func() { done <- c.Steer(t.Context(), q) }()
		if err := socket.(*net.UnixListener).SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		conn, err := socket.Accept()
		if err != nil {
			t.Fatal(err)
		}
		var body struct {
			Op   string
			Body message.Steer
		}
		if err := json.NewDecoder(conn).Decode(&body); err != nil || body.Op != "message.steer" || !reflect.DeepEqual(body.Body, q) {
			conn.Close()
			t.Fatal("lost or changed the user message", err)
		}
		if tc.json != "" {
			_, err = conn.Write([]byte(tc.json + "\n"))
		}
		conn.Close()
		if err != nil {
			t.Fatal(err)
		}
		if got := <-done; !errors.Is(got, tc.want) {
			t.Fatalf("wrong submission classification %v, want %v", got, tc.want)
		}
	}
}
