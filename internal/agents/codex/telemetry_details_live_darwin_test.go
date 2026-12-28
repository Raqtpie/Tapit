package codex

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tapit/protocol"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

// The real CLI executes only the literal commands below in the private Git
// project. The outer macOS sandbox keeps the process away from user homes
// and all network destinations other than the fixed loopback model.
func TestIsolatedCodexStepDetails(t *testing.T) {
	model := &approvalFixture{}
	ctx, c := isolatedTurnServer(t, "TAPIT_CODEX_DETAILS_CLI", fullProfile, model)
	p := c.cfg.Projects[0]
	var sid string
	for _, tc := range []struct{ command, summary, want string }{
		{"echo probe", "", "probe\n"},
		{"git status", "", "On branch isolated\n"},
		{"sed -n '2,2p' fixture.go", "fixture.go:2", "var x = 1\n"},
		{"head -n 1 fixture.go", "fixture.go:1", "package tapit\n"},
		{"tail -n +2 fixture.go", "fixture.go:2", "var x = 1\n"},
		{"sed -n '1,8p' fixture.go", "fixture.go:1-2", "package tapit\nvar x = 1\n"},
		{"cat fixture.go", "fixture.go:1-2", "package tapit\nvar x = 1\n"},
	} {
		model.mu.Lock()
		model.next, model.scopeName, model.scopeArgs = "scope", "exec_command", object{"cmd": tc.command, "login": false}
		model.mu.Unlock()
		if sid == "" {
			info, err := c.Start(ctx, session.Start{Agent: "codex", Project: p.ID, Text: "Synthetic display fixture"})
			if err != nil {
				t.Fatal(err)
			}
			sid = info.ID
		} else if err := c.Send(ctx, message.Send{SessionID: sid, Text: "Next display fixture"}); err != nil {
			t.Fatal(err)
		}
		var q protocol.StepsRead
		for until := time.Now().Add(5 * time.Second); ; time.Sleep(15 * time.Millisecond) {
			v, e := c.Read(ctx, session.Read{SessionID: sid, Step: -1})
			if e != nil {
				t.Fatal(e)
			}
			d, ok := v.(message.Delta)
			if !ok || time.Now().After(until) {
				t.Fatal("unexpected approval or stalled turn")
			}
			if d.Final {
				if d.State != "completed" {
					t.Fatal("incomplete native command")
				}
				q = protocol.StepsRead{SessionID: sid, TurnID: d.TurnID}
				break
			}
		}
		check := func(conn *client) {
			t.Helper()
			page, e := conn.Steps(ctx, q)
			if e != nil || !page.Valid() || len(page.Steps) != 1 {
				t.Fatal("missing native command", e)
			}
			s := page.Steps[0]
			if s.Status != "completed" || s.Truncated || !strings.HasPrefix(s.Output, tc.want) || s.Summary != tc.summary {
				t.Fatalf("incorrect excerpt for %q, type=%q status=%q bytes=%d", tc.command, s.Tool, s.Status, len(s.Output))
			}
			if tc.summary == "" {
				if s.Tool != "command" || s.Command != tc.command {
					t.Fatal("unexpected command label")
				}
			} else if s.Tool != "read" || s.Command != "" || s.Output != tc.want {
				t.Fatal("incorrect read detail")
			}
		}
		check(c)
		if tc.command == "cat fixture.go" {
			// The completed thread must still report its actual result after
			// the working file changes. No adapter-side file read is needed.
			if e := os.WriteFile(filepath.Join(p.Dir, "fixture.go"), []byte("new contents\n"), 0600); e != nil {
				t.Fatal(e)
			}
			c.shutdown()
			resumed, e := dial(ctx, c.cfg)
			if e != nil {
				t.Fatal(e)
			}
			defer resumed.shutdown()
			check(resumed)
		}
		t.Log("confirmed host detail", tc.command, tc.summary)
	}
}
