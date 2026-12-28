package codex

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/coder/websocket"

	"tapit/internal/agents"
	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/permission"
	"tapit/protocol/session"
)

// A separate native client creates each disposable thread with its own
// settings. Repeat one fixed patch directly and through Send. The independent
// App Server subscription counts actual authorization callbacks on both turns.
func TestIsolatedCodexNativeApprovalPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, profile, policy, answer string
		writable                      bool
	}{
		{"host_denies", readOnlyProfile, "never", "", false},
		{"host_allows", fullProfile, "never", "", true},
		{"phone_declines", readOnlyProfile, "on-request", "phone", false},
		{"desktop_declines", readOnlyProfile, "on-request", "desktop", false},
		{"unsupported", readOnlyProfile, "on-request", "unsupported", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := &approvalFixture{}
			ctx, c := isolatedTurnServer(t, "TAPIT_CODEX_AUTHORITY_CLI", readOnlyProfile, model)
			p := c.cfg.Projects[0]
			desktop, e := dial(ctx, settings{Socket: c.cfg.Socket})
			if e != nil {
				t.Fatal(e)
			}
			defer desktop.shutdown()
			if tc.answer == "unsupported" {
				c, e = dial(ctx, settings{Socket: c.cfg.Socket, Projects: []project{p}})
				if e != nil {
					t.Fatal(e)
				}
				defer c.shutdown()
			}
			rpc := func(method string, params object, out any) {
				t.Helper()
				if e := desktop.call(ctx, method, params, out); e != nil {
					t.Fatal(method, e)
				}
			}
			var opened threadResult
			rpc("thread/start", object{"cwd": p.Dir, "projectId": p.Native, "historyMode": "paginated", "permissions": tc.profile, "approvalPolicy": tc.policy, "approvalsReviewer": "user"}, &opened)
			id := opened.Thread.ID
			sid := prefix + id
			direct := func(prompt string) string {
				t.Helper()
				var result struct{ Turn turn }
				rpc("turn/start", object{"threadId": id, "input": []object{{"type": "text", "text": prompt, "text_elements": []any{}}}}, &result)
				return result.Turn.ID
			}
			wait := func(label string, test func() bool) {
				t.Helper()
				for end := time.Now().Add(4 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
					if test() {
						return
					}
				}
				t.Fatal("timed out waiting for", label)
			}
			seed := direct("Initialize the isolated comparison.")
			wait("seed", func() bool {
				page, e := desktop.turns(ctx, id, 1, "")
				return e == nil && len(page.Data) == 1 && page.Data[0].ID == seed && page.Data[0].Status == "completed"
			})
			key := func() permissionKey {
				t.Helper()
				var cfg nativePermissions
				rpc("thread/resume", object{"threadId": id, "excludeTurns": true}, &cfg)
				return cfg.key()
			}
			before := key()
			if !before.matchesProfile(tc.profile) || before.policy != `"`+tc.policy+`"` || before.reviewer != "user" {
				t.Fatal("unexpected native baseline", before)
			}
			observer := watchApprovals(t, ctx, c.cfg.Socket, id)
			type outcome struct {
				callbacks  int
				item, turn string
			}
			var baseline outcome
			q := session.Read{SessionID: sid, Step: -1, IncludeChanges: true}
			read := func() any {
				t.Helper()
				x, e := c.Read(ctx, q)
				if e != nil {
					t.Fatal("read", e)
				}
				return x
			}
			for _, viaTapit := range []bool{false, true} {
				const text = "Apply the fixed test patch."
				model.mu.Lock()
				model.next = "patch"
				model.mu.Unlock()
				var tid string
				if viaTapit {
					if err := c.Send(ctx, message.Send{SessionID: sid, Text: text}); err != nil {
						t.Fatal("Send", err)
					}
					c.mu.Lock()
					tid = c.states[id].turnID
					c.mu.Unlock()
				} else {
					tid = direct(text)
				}
				var seen outcome
				var card approval.Request
				for seen.turn == "" {
					_, b, e := observer.Read(ctx)
					if e != nil {
						t.Fatal("observer", e)
					}
					var packet packet
					var ev notification
					if json.Unmarshal(b, &packet) != nil || json.Unmarshal(packet.Params, &ev) != nil || ev.ThreadID != id {
						continue
					}
					if packet.Method == "turn/completed" && ev.Turn.ID == tid {
						seen.turn = ev.Turn.Status
						break
					}
					if ev.TurnID != tid {
						continue
					}
					if viaTapit && tc.answer == "" {
						if _, ok := read().(approval.Request); ok {
							t.Fatal("invented approval")
						}
					}
					switch packet.Method {
					case "item/completed":
						if ev.Item.Type == "fileChange" {
							seen.item = ev.Item.Status
						}
					case "item/commandExecution/requestApproval", "item/permissions/requestApproval", "item/fileChange/requestApproval":
						seen.callbacks++
						if packet.Method != "item/fileChange/requestApproval" || tc.answer == "" || seen.callbacks != 1 || len(packet.ID) == 0 {
							t.Fatal("unexpected native callback")
						}
						if viaTapit {
							if tc.answer != "unsupported" {
								wait("single phone card", func() bool { var ok bool; card, ok = read().(approval.Request); return ok })
								if !card.HostManaged || card.ExpiresAtMS != 0 || card.CallID != ev.ItemID || card.TurnID != tid || card.SessionID != sid || card.Details == nil || card.Details.Operation != "patch" || len(card.Details.Changes) != 2 {
									t.Fatal("mismatched phone request")
								}
							}
							// Read settings again while the callback is pending. A resume
							// replay, a hidden card, or a timed-out poll must not decide it.
							if _, e := c.Permissions(ctx, permission.Read{SessionID: sid}); e != nil {
								t.Fatal(e)
							}
							expired, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
							if _, err := c.Read(expired, q); err == nil {
								t.Fatal("expired poll unexpectedly succeeded")
							}
							cancel()
							if _, err := c.Read(ctx, session.Read{SessionID: sid, Step: -1}); err != nil {
								t.Fatal("older client poll", err)
							}
							for range 4 {
								if v, ok := read().(approval.Request); ok != (tc.answer != "unsupported") || ok && v.Ref != card.Ref {
									t.Fatal("duplicated, removed or unsolicited card")
								}
								time.Sleep(20 * time.Millisecond)
							}
							c.mu.Lock()
							pending, running := len(c.states[id].pending), c.states[id].status == "running"
							c.mu.Unlock()
							if !running || tc.answer == "unsupported" && pending != 0 || tc.answer != "unsupported" && pending != 1 {
								t.Fatal("incorrect native queue", pending, running)
							}
							page, err := desktop.turns(ctx, id, 1, "")
							if err != nil || len(page.Data) != 1 || page.Data[0].ID != tid || page.Data[0].Status != "inProgress" {
								t.Fatal("host callback ended before a decision", err)
							}
						}
						if viaTapit && tc.answer == "phone" {
							if err := c.Decide(ctx, approval.Decision{Ref: card.Ref, Choice: "deny"}); err != nil {
								t.Fatal("phone decline", err)
							}
						} else {
							reply, _ := json.Marshal(object{"id": packet.ID, "result": object{"decision": "decline"}})
							if err := observer.Write(ctx, websocket.MessageText, reply); err != nil {
								t.Fatal("desktop decline", err)
							}
						}
					}
				}
				if seen.turn != "completed" || (seen.callbacks == 1) != (tc.answer != "") || seen.callbacks == 1 && seen.item != "declined" {
					t.Fatal("wrong host outcome", seen)
				}
				if !viaTapit {
					baseline = seen
				} else {
					if seen != baseline {
						t.Fatal("adapter changed the host outcome", baseline, seen)
					}
					wait("retired approval", func() bool { d, ok := read().(message.Delta); return ok && d.Final && d.TurnID == tid })
					if card.Ref.Valid() && !errors.Is(c.Decide(ctx, approval.Decision{Ref: card.Ref, Choice: "once"}), agents.ErrApprovalUnavailable) {
						t.Fatal("declined card remained eligible")
					}
				}
				if key() != before {
					t.Fatal("changed the native permission profile")
				}
				first := filepath.Join(p.Dir, "fixture.go")
				second := filepath.Join(p.Dir, "second.go")
				original := []byte("package tapit\nvar x = 1\n")
				b, e := os.ReadFile(first)
				if e != nil {
					t.Fatal(e)
				}
				if tc.writable {
					if string(b) != "package tapit\nvar x = 2\n" || absent(second) {
						t.Fatal("host approval-free write did not succeed", seen)
					}
					if !viaTapit {
						if e = os.WriteFile(first, original, 0600); e != nil {
							t.Fatal(e)
						}
						if e = os.Remove(second); e != nil {
							t.Fatal(e)
						}
					}
				} else if string(b) != string(original) || !absent(second) {
					t.Fatal("declined patch executed")
				}
			}
			t.Logf("direct and Tapit callbacks=%d each, patch=%q, write=%t, profile preserved", baseline.callbacks, baseline.item, tc.writable)
		})
	}
}
