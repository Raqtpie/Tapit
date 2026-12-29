package agy

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"tapit/protocol/session"
)

func TestAGYSessionSkillFixture(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS Link")
	}
	cmd := exec.CommandContext(t.Context(), "/usr/bin/python3", "-IB", "testdata/commands.py")
	cmd.Env = []string{"HOME=" + t.TempDir(), "PATH=/usr/bin:/bin"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("native skills: %v\n%s", err, out)
	}
}

func TestAGYSessionSkillBinding(t *testing.T) {
	request := session.CommandsRead{SessionID: "sid", Project: "p"}
	invoke := session.RunCommand{SessionID: "sid", Project: "p", ID: "offer", Args: "任务", Confirmed: true}
	// Shell command approval delegation never enables slash skills.
	for _, c := range []*Client{
		{sessionID: "sid", CommandsEnabled: true, NativeCommandEnabled: true},
		{sessionID: "another", ReadCommands: true},
	} {
		if _, e := c.Commands(t.Context(), request); !errors.Is(e, ErrUnavailable) {
			t.Fatal("unexpected menu access", e)
		}
		if _, e := c.RunCommand(t.Context(), invoke); !errors.Is(e, ErrUnavailable) {
			t.Fatal("unexpected invocation", e)
		}
	}
	if runtime.GOOS == "windows" {
		t.Skip("Unix Link")
	}
	dir, e := os.MkdirTemp("/tmp", "agy-skill-")
	if e != nil {
		t.Fatal(e)
	}
	defer os.RemoveAll(dir)
	c := &Client{sessionID: "sid", socket: filepath.Join(dir, "s"), ReadCommands: true}
	listener, e := net.Listen("unix", c.socket)
	if e != nil {
		t.Fatal(e)
	}
	defer listener.Close()
	unconfirmed := invoke
	unconfirmed.Confirmed = false
	if _, e = c.RunCommand(t.Context(), unconfirmed); !errors.Is(e, ErrUnavailable) {
		t.Fatal("unconfirmed invocation", e)
	}
	for _, test := range []struct {
		read bool
		raw  string
		ok   bool
	}{
		{true, `{"ok":true,"data":{"command_list":{"session_id":"sid","project":"p","items":[{"id":"offer","name":"draft","source":"skill","args":true}]}}}`, true},
		{true, `{"ok":true,"data":{"command_list":{"session_id":"other","project":"p","items":[]}}}`, false},
		{true, `{"ok":true,"data":{"command_list":{"session_id":"sid","project":"other","items":[]}}}`, false},
		{false, `{"ok":true,"data":{"command_result":{"session_id":"sid","project":"p","id":"offer","started":true}}}`, true},
		{false, `{"ok":true,"data":{"command_result":{"session_id":"sid","project":"p","id":"stale","started":true}}}`, false},
		{false, `{"ok":true,"data":{"command_result":{"session_id":"sid","project":"p","id":"offer","text":"not a receipt"}}}`, false},
		{false, "", false},
	} {
		done := make(chan error, 1)
		go func() {
			if test.read {
				_, err := c.Commands(t.Context(), request)
				done <- err
			} else {
				_, err := c.RunCommand(t.Context(), invoke)
				done <- err
			}
		}()
		if err := listener.(*net.UnixListener).SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
			t.Fatal(err)
		}
		conn, err := listener.Accept()
		if err != nil {
			t.Fatal(err)
		}
		var frame struct {
			Op   string
			Body json.RawMessage
		}
		err = json.NewDecoder(conn).Decode(&frame)
		if err == nil && test.raw != "" {
			_, err = conn.Write([]byte(test.raw + "\n"))
		}
		conn.Close()
		if err != nil {
			t.Fatal(err)
		}
		if test.read {
			var got session.CommandsRead
			if frame.Op != request.Kind() || json.Unmarshal(frame.Body, &got) != nil || got != request {
				t.Fatal("wrong command query")
			}
		} else {
			var got session.RunCommand
			if frame.Op != invoke.Kind() || json.Unmarshal(frame.Body, &got) != nil || got != invoke {
				t.Fatal("expected a structured invocation")
			}
		}
		if result := <-done; (result == nil) != test.ok {
			t.Fatal(test.raw, result)
		}
	}
}
