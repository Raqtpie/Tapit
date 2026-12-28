package codex

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tapit/internal/agents"
	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

// Hold two actual model calls open. A successful JSON-RPC receipt alone
// cannot establish delivery. Also inspect subsequent model inputs and
// the persisted turn list independently. The patch is always declined.
func TestIsolatedCodexSteer(t *testing.T) {
	const (
		seed   = "TAPIT_STEER_SEED"
		first  = "TAPIT_STEER_FIRST"
		second = "TAPIT_STEER_RECONNECTED"
		never  = "TAPIT_STEER_REFUSED"
	)
	var requests atomic.Int32
	type observation struct {
		n        int32
		prompts  []string
		rejected bool
		image    bool
	}
	seen := make(chan observation, 8)
	gates := []chan struct{}{make(chan struct{}), make(chan struct{})}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/responses" {
			http.NotFound(w, r)
			return
		}
		raw, e := io.ReadAll(io.LimitReader(r.Body, 8<<20))
		var request struct{ Input []json.RawMessage }
		if e != nil || json.Unmarshal(raw, &request) != nil {
			t.Error("bad loopback model input")
			return
		}
		n := requests.Add(1)
		got := observation{n: n, rejected: strings.Contains(string(raw), never)}
		for _, msg := range request.Input {
			var m struct {
				Role    string
				Content []struct {
					Text, Type string
					ImageURL   string `json:"image_url"`
				}
			}
			if json.Unmarshal(msg, &m) != nil || m.Role != "user" {
				continue
			}
			for _, part := range m.Content {
				if part.Type == "input_image" && strings.HasPrefix(part.ImageURL, "data:image/") {
					got.image = true
				}
				if strings.Contains(part.Text, "TAPIT_STEER_") {
					got.prompts = append(got.prompts, part.Text)
				}
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(kind string, body object) {
			body["type"] = kind
			b, _ := json.Marshal(body)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, b)
			w.(http.Flusher).Flush()
		}
		id := fmt.Sprintf("steer_%d", n)
		send("response.created", object{"response": object{"id": id, "status": "in_progress"}})
		select {
		case seen <- got:
		case <-r.Context().Done():
			return
		}
		if n <= 2 {
			select {
			case <-gates[n-1]:
			case <-r.Context().Done():
				return
			}
		}
		item := object{"type": "message", "id": id, "role": "assistant", "content": []object{{"type": "output_text", "text": "Confirmed."}}}
		// An accepted steer can cancel the current model stream. Request
		// the approval only after both steer messages have landed.
		if n == 3 {
			item = object{"id": id, "type": "custom_tool_call", "name": "apply_patch", "call_id": "decline", "input": approvalPatch}
		}
		send("response.output_item.added", object{"item": item, "output_index": 0})
		send("response.output_item.done", object{"item": item, "output_index": 0})
		send("response.completed", object{"response": object{"id": id, "status": "completed", "output": []object{item}}})
	})
	ctx, c := isolatedTurnServer(t, "TAPIT_CODEX_STEER_CLI", ":read-only", handler)
	p := c.cfg.Projects[0]
	info, err := c.Start(ctx, session.Start{Agent: "codex", Project: p.ID, Text: seed})
	if err != nil {
		t.Fatal("start", err)
	}
	id := nativeID(info.ID)
	checkModel := func(n int32, want ...string) {
		t.Helper()
		select {
		case got := <-seen:
			if got.image != (n > 1) {
				t.Errorf("request %d: unexpected image state %t", n, got.image)
			}
			if got.n != n || got.rejected || !slices.Equal(got.prompts, want) {
				t.Fatalf("unexpected model input %d: %d user messages, rejected=%t", got.n, len(got.prompts), got.rejected)
			}
		case <-time.After(6 * time.Second):
			t.Fatalf("waiting for model request %d", n)
		}
	}
	read := func() any {
		t.Helper()
		v, e := c.Read(ctx, session.Read{SessionID: info.ID, Step: -1, IncludeChanges: true})
		if e != nil {
			t.Fatal("read", e)
		}
		return v
	}
	checkModel(1, seed)
	active, ok := read().(message.Delta)
	if !ok || active.Final || active.State != "running" || active.TurnID == "" {
		t.Fatal("no running turn")
	}
	turnID := active.TurnID
	steer := func(turn, text string) error {
		return c.Steer(ctx, message.Steer{SessionID: info.ID, TurnID: turn, Text: text})
	}
	if !errors.Is(steer(foreign, never), agents.ErrPromptNotSubmitted) {
		t.Fatal("wrong turn not rejected")
	}
	var picture bytes.Buffer
	if err = png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 16, 16))); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(p.Dir, "steering.png")
	if err = os.WriteFile(path, picture.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if err = c.Steer(ctx, message.Steer{SessionID: info.ID, TurnID: turnID, Text: first, LocalImages: []string{path}}); err != nil {
		t.Fatal("first steer", err)
	}
	close(gates[0])
	checkModel(2, seed, first)
	cfg := c.cfg
	c.shutdown()
	if steer(turnID, never) == nil {
		t.Fatal("disconnected transport claimed success")
	}
	c, err = dial(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.shutdown)
	if err = steer(turnID, second); err != nil {
		t.Fatal("steer after reconnect", err)
	}
	close(gates[1])
	checkModel(3, seed, first, second)
	wait := func(what string, ready func() bool) {
		t.Helper()
		for until := time.Now().Add(6 * time.Second); time.Now().Before(until); time.Sleep(15 * time.Millisecond) {
			if ready() {
				return
			}
		}
		t.Fatal("timeout waiting for", what)
	}
	var pending approval.Request
	wait("matching patch approval", func() bool {
		var ok bool
		pending, ok = read().(approval.Request)
		return ok && pending.TurnID == turnID
	})
	if !errors.Is(steer(turnID, never), agents.ErrPromptNotSubmitted) {
		t.Fatal("pending approval did not block steering")
	}
	if again, ok := read().(approval.Request); !ok || again.Ref != pending.Ref {
		t.Fatal("steer changed pending request")
	}
	if err = c.Decide(ctx, approval.Decision{Ref: pending.Ref, Choice: "deny"}); err != nil {
		t.Fatal("decline", err)
	}
	checkModel(4, seed, first, second)
	wait("same completed turn", func() bool {
		d, ok := read().(message.Delta)
		return ok && d.Final && d.TurnID == turnID && d.State == "completed" && d.Text == "Confirmed."
	})
	if !errors.Is(steer(turnID, never), agents.ErrPromptNotSubmitted) {
		t.Fatal("terminal turn accepted a steer")
	}
	turns, err := c.turns(ctx, id, 10, "")
	if err != nil || len(turns.Data) != 1 || turns.NextCursor != "" || turns.Data[0].ID != turnID || turns.Data[0].Status != "completed" || requests.Load() != 4 {
		t.Fatal("unexpected extra turn or request", err)
	}
	var history []string
	for _, i := range turns.Data[0].Items {
		if e, ok := textEntry(i, selection{}); ok && e.Role == "user" {
			history = append(history, e.Text)
		}
	}
	if !slices.Equal(history, []string{seed, first, second}) {
		t.Fatalf("persisted user inputs diverged (%d entries)", len(history))
	}
	if b, e := os.ReadFile(filepath.Join(p.Dir, "fixture.go")); e != nil || string(b) != "package tapit\nvar x = 1\n" || !absent(filepath.Join(p.Dir, "second.go")) {
		t.Fatal("rejected patch took effect")
	}
	t.Log("one native turn, image and text steering confirmed in model input across reconnect; stale ID, offline, pending approval and completed turn rejected")
}
