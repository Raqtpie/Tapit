package cc

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"tapit/internal/platform/filelock"
	"tapit/protocol/approval"
	"tapit/protocol/session"
)

func TestCLIRechecksBindingAcrossMarkerIO(t *testing.T) {
	for _, phase := range []string{"create", "consume"} {
		t.Run(phase, func(t *testing.T) {
			b, p := stubCLI(t)
			b.cfg.CLITools, b.cfg.WriteRoot = true, p.Path
			sid := uuid.NewString()
			id := "cli_" + sid
			info := session.Info{ID: id, Project: p.ID}
			if err := b.remember(info); err != nil {
				t.Fatal(err)
			}
			_, cancel := context.WithCancel(t.Context())
			defer cancel()
			sink := make(cliSink, 1)
			r := &cliRun{spec: launchSpec{Session: sid, Instance: uuid.NewString()}, project: p.ID, input: sink, done: make(chan struct{}), cancel: cancel}
			b.cli.running[id], b.cli.saved[id] = r, info
			defer func() { b.mu.Lock(); delete(b.cli.running, id); close(r.done); b.mu.Unlock() }()
			mode := uint64(2)
			evt := event{ID: id, SID: sid, Launch: r.spec.Instance, Project: p.ID, Self: &info,
				Turn: &turn{TID: "first", State: "running"}, Mode: &modeReport{Value: "default", Version: &mode}}
			if b.dispatch("/poll", evt) == nil {
				t.Fatal("initial poll")
			}
			evt.TID, evt.Call, evt.Path, evt.Content = "first", "tool", filepath.Join(p.Path, "check.txt"), "x"
			evt.CLIInput, _ = json.Marshal(map[string]string{"file_path": evt.Path, "content": evt.Content})
			if b.dispatch("/cli-check", evt) == nil {
				t.Fatal("no native preflight")
			}
			stream := &cliStream{b: b, r: r, id: id}
			request := cliEnvelope{Type: "control_request", RequestID: uuid.NewString(),
				Request: cliPrompt{Kind: "can_use_tool", Tool: "Write", Input: evt.CLIInput, Call: evt.Call}}
			if phase == "consume" {
				stream.handle(request)
			}
			dir, err := os.Open(filepath.Join(filepath.Dir(b.cfg.Socket), cliStateDir))
			if err != nil {
				t.Fatal(err)
			}
			defer dir.Close()
			unlock, err := filelock.LockDir(dir, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer unlock()
			result := make(chan error, 1)
			if phase == "create" {
				go func() { stream.handle(request); result <- nil }()
			} else {
				a := b.engines[id].ask
				if a == nil {
					t.Fatal("no card")
				}
				go func() { result <- b.Decide(t.Context(), approval.Decision{Ref: a.req.Ref, Choice: "once"}) }()
				select {
				case <-a.done:
				case <-time.After(time.Second):
					t.Fatal("decision never reached worker")
				}
			}
			// A different turn can take over while either filesystem operation
			// waits. It must invalidate the old request before the lock opens.
			changed := false
			for end := time.Now().Add(time.Second); !changed && time.Now().Before(end); {
				if b.mu.TryLock() {
					if pending := r.control.pending; pending != nil && (pending.marker == nil) == (phase == "create") {
						b.engines[id].update(turn{TID: "second", State: "running"})
						changed = true
					}
					b.mu.Unlock()
				}
				time.Sleep(time.Millisecond)
			}
			unlock()
			if !changed {
				t.Fatal("bridge was locked or reservation missing")
			}
			select {
			case err := <-result:
				if phase == "consume" && err == nil {
					t.Fatal("accepted a stale choice")
				}
			case <-time.After(time.Second):
				t.Fatal("worker did not finish")
			}
			select {
			case raw := <-sink:
				if !bytes.Contains(raw, []byte(`"behavior":"deny"`)) {
					t.Fatal("superseded decision reached the worker")
				}
			case <-time.After(time.Second):
				t.Fatal("no refusal")
			}
			if b.engines[id].ask != nil || r.control.pending != nil {
				t.Fatal("old card survived a turn change")
			}
		})
	}
}
