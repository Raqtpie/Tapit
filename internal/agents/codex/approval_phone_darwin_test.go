package codex

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

// This fixture cannot answer requests. A second, independently registered
// Tapit instance must submit the decision to the real App Server. The test
// checks effects and does not infer the origin of a click from a socket.
func TestIsolatedCodexPhoneApproval(t *testing.T) {
	mode := os.Getenv("TAPIT_CODEX_PHONE_APPROVAL")
	if mode == "" {
		t.Skip("opt in with TAPIT_CODEX_PHONE_APPROVAL=network, file or echo")
	}
	cli := os.Getenv("TAPIT_CODEX_APPROVAL_CLI")
	if !filepath.IsAbs(cli) || mode != "network" && mode != "echo" && mode != "file" {
		t.Fatal("expected absolute official CLI and mode network, file or echo")
	}
	if mode == "network" && os.Getenv("TAPIT_CODEX_OFFLINE_GUEST") != "1" {
		t.Fatal("managed network acceptance requires a disposable offline guest")
	}
	runApprovalFixture(t, cli, mode+"-phone")
}

func runPhoneApprovals(t *testing.T, ctx context.Context, c *client, f *approvalFixture, hits *atomic.Int32, root string, policy string) {
	t.Helper()
	network, file := policy == "network-phone", policy == "file-phone"
	p := c.cfg.Projects[0]
	next := filepath.Join(root, "next")
	read := func(id string) (approval.Request, message.Delta) {
		t.Helper()
		v, e := c.Read(ctx, session.Read{SessionID: id, Step: -1, IncludeNetwork: network, IncludeCommandFile: file})
		if e != nil {
			t.Fatal("read", e)
		}
		switch m := v.(type) {
		case approval.Request:
			card := m
			if !card.Valid() || card.Details == nil || !card.HostManaged {
				t.Fatal("invalid card")
			}
			return card, message.Delta{}
		case message.Delta:
			return approval.Request{}, m
		}
		t.Fatal("unexpected payload")
		return approval.Request{}, message.Delta{}
	}
	start := func(label string) (string, *websocket.Conn) {
		t.Helper()
		s, e := c.Start(ctx, session.Start{Agent: "codex", Project: p.ID, Text: "Tapit approval " + label})
		if e != nil {
			t.Fatal("seed", e)
		}
		for until := time.Now().Add(15 * time.Second); ; time.Sleep(25 * time.Millisecond) {
			card, d := read(s.ID)
			if d.Final && d.State == "completed" {
				break
			}
			if d.Final || card.Details != nil || time.Now().After(until) {
				t.Fatal("seed failed")
			}
		}
		return s.ID, watchApprovals(t, ctx, c.cfg.Socket, nativeID(s.ID))
	}
	id, observer := start("A")
	t.Logf("PHONE_READY socket=%s project=%s trigger=%s", c.cfg.Socket, p.Dir, next)
	run := func(n int, label, expected string, expectedHits int32) {
		t.Helper()
		if expected != "" {
			t.Logf("PHONE_WAIT step=%d thread=%s choice=%s trigger=%s", n, label, expected, next)
			for {
				if e := os.Remove(next); e == nil {
					break
				} else if !os.IsNotExist(e) {
					t.Fatal("trigger", e)
				}
				select {
				case <-ctx.Done():
					t.Fatal("timed out waiting for step trigger")
				case <-time.After(200 * time.Millisecond):
				}
			}
		}
		before := hits.Load()
		f.mu.Lock()
		f.next = "echo"
		if network {
			f.next = "network-phone"
		} else if file {
			f.next = "file"
		}
		f.mu.Unlock()
		if e := c.Send(ctx, message.Send{SessionID: id, Text: fmt.Sprintf("Local approval step %d", n)}); e != nil {
			t.Fatal("send", e)
		}
		var shown bool
		var end message.Delta
		for until := time.Now().Add(4 * time.Minute); ; time.Sleep(125 * time.Millisecond) {
			card, d := read(id)
			if d.Final {
				end = d
				break
			}
			if time.Now().After(until) {
				t.Fatal("timed out waiting for external decision")
			}
			if a := card.Details; a != nil {
				if expected == "" {
					t.Fatal("session grant was not reused")
				}
				if network && (a.Operation != "network" || a.Target != "127.0.0.1" || a.NetworkProtocol != "http" || !a.AllowSession) ||
					file && (a.Operation != "command_file_write" || a.Target != "allowed.txt" || a.AllowSession) ||
					!network && !file && (a.Operation != "command" || a.AllowSession) {
					t.Fatal("wrong operation or session scope")
				}
				if !shown {
					t.Logf("PHONE_CARD step=%d operation=%s allow_session=%t", n, a.Operation, a.AllowSession)
					shown = true
				}
			}
		}
		result := observeApprovalTurn(t, ctx, observer, end.TurnID)
		got := hits.Load() - before
		t.Logf("PHONE_RESULT step=%d thread=%s expected=%q requests=%d offered=%v tool=%s turn=%s hits=%d", n, label, expected, result.requests, result.offered, result.status, result.turn, got)
		if got != expectedHits || result.requests > 1 || (result.requests == 0) != (expected == "") ||
			(file && !slices.Equal(result.offered, []string{"accept", "cancel"})) ||
			(expected == "deny" && result.turn != "interrupted") ||
			(expected != "deny" && (result.status != "completed" || result.turn != "completed")) ||
			(expected != "" && slices.Contains(result.offered, "acceptForSession") != network) {
			t.Fatal("host evidence does not match the requested step")
		}
	}
	if file {
		run(1, "A", "deny", 0)
		verifyCommandFile(t, p.Dir, "seed")
		run(2, "A", "once", 0)
		verifyCommandFile(t, p.Dir, "TAPIT_LOCAL")
		run(3, "A", "deny", 0)
		verifyCommandFile(t, p.Dir, "TAPIT_LOCAL")
		return
	}
	if !network {
		run(1, "A", "deny", 0)
		return
	}
	run(1, "A", "once", 1)
	run(2, "A", "deny", 0)
	id, observer = start("B")
	run(3, "B", "session", 1)
	run(4, "B", "", 1)
	id, observer = start("C")
	run(5, "C", "deny", 0)
}
