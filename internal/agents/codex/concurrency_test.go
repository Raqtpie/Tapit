package codex

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"tapit/internal/agents"
	"tapit/protocol/approval"
	"tapit/protocol/message"
)

// Multiple registered phones share one adapter. Use a private local socket
// so we can count exactly how many operations actually reach the App Server.
func TestCompetingDevicesOneSubmission(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix socket fixture")
	}
	root, err := os.MkdirTemp("/tmp", "tapit-concurrent-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	dir, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "server.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if err = os.Chmod(sock, 0600); err != nil {
		t.Fatal(err)
	}
	p := project{ID: "project", Native: "native", Dir: dir}
	var starts, decisions atomic.Int32
	svr := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		for {
			_, raw, e := ws.Read(r.Context())
			if e != nil {
				return
			}
			var req packet
			if json.Unmarshal(raw, &req) != nil {
				return
			}
			var result = object{}
			switch req.Method {
			case "initialized":
				continue
			case "initialize":
			case "thread/list":
				result = object{"data": []thread{{ID: tid, Cwd: dir, ProjectID: p.Native}}}
			case "turn/start":
				starts.Add(1)
				result = object{"turn": turn{ID: "turn", Status: "inProgress"}}
			case "":
				if string(req.ID) != "932" || len(req.Result) == 0 {
					t.Error("unexpected decision")
				}
				decisions.Add(1)
				continue
			default:
				t.Errorf("unexpected call %q", req.Method)
				return
			}
			reply, _ := json.Marshal(object{"id": req.ID, "result": result})
			if ws.Write(r.Context(), websocket.MessageText, reply) != nil {
				return
			}
		}
	})}
	go svr.Serve(ln)
	defer svr.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	c, err := dial(ctx, settings{Socket: sock, Projects: []project{p}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.shutdown()
	state := c.bind(p, tid)
	compete := func(conflict error, fn func(int) error) {
		t.Helper()
		gate := make(chan struct{})
		const num = 12
		results := make(chan error, num)
		var group sync.WaitGroup
		for i := range num {
			group.Go(func() { <-gate; results <- fn(i) })
		}
		close(gate)
		group.Wait()
		close(results)
		successes := 0
		for e := range results {
			if e == nil {
				successes++
			} else if !errors.Is(e, conflict) {
				t.Fatalf("unexpected outcome: %v", e)
			}
		}
		if successes != 1 {
			t.Fatalf("accepted %d times", successes)
		}
	}
	compete(agents.ErrTurnBusy, func(i int) error {
		return c.Send(ctx, message.Send{SessionID: prefix + tid, Text: "synthetic"})
	})
	ref := approval.Ref{InstanceID: c.instance, SessionID: prefix + tid, TurnID: "turn", CallID: "call", ApprovalID: "request"}
	c.mu.Lock()
	state.pending = []*request{{id: json.RawMessage("932"), negative: "decline", msg: approval.Request{Ref: ref, Details: &approval.Details{Operation: "command", TargetKind: "project", Target: "Test", Content: "test", Negative: "decline"}, ExpiresAtMS: time.Now().Add(time.Minute).UnixMilli()}}}
	c.mu.Unlock()
	compete(agents.ErrApprovalUnavailable, func(i int) error {
		return c.Decide(ctx, approval.Decision{Ref: ref, Choice: []string{"once", "deny"}[i%2]})
	})
	if starts.Load() != 1 || decisions.Load() != 1 {
		t.Fatalf("starts=%d decisions=%d", starts.Load(), decisions.Load())
	}
}
