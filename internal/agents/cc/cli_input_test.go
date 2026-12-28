package cc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

// Only the known arguments of the host request and the Mod observation
// must agree. Claude may attach additional metadata to either side.
func TestCLIHostInputExtensions(t *testing.T) {
	for _, tc := range []struct {
		name, tool, checked, native string
		ok                          bool
	}{
		{"command-metadata", "Bash", `{"command":"echo demo","timeout":50}`, `{"extra":{"nested":true},"timeout":50,"command":"echo demo"}`, true},
		{"both-sides", "Bash", `{"command":"echo demo","extra":1}`, `{"command":"echo demo","extra":2}`, true},
		{"extra-permission", "Bash", `{"command":"echo demo"}`, `{"command":"echo demo","extraPermission":true}`, false},
		{"extra-disabled", "Bash", `{"command":"echo demo"}`, `{"command":"echo demo","extraPermission":false}`, true},
		{"extra-invalid", "Bash", `{"command":"echo demo"}`, `{"command":"echo demo","extraPermission":null}`, false},
		{"description", "Bash", `{"command":"echo demo","description":"d"}`, `{"command":"echo demo"}`, false},
		{"case-alias", "Bash", `{"command":"echo demo"}`, `{"command":"echo demo","COMMAND":"echo demo"}`, false},
		{"duplicate-checked", "Bash", `{"command":"other","comm\u0061nd":"echo demo"}`, `{"command":"echo demo"}`, false},
		{"duplicate-native", "Bash", `{"command":"echo demo"}`, `{"command":"echo demo","extra":1,"extra":2}`, false},
		{"write-metadata", "Write", `{"file_path":"/fixture","content":"hello"}`, `{"file_path":"/fixture","content":"hello","other":true,"append":false}`, true},
		{"append", "Write", `{"file_path":"/fixture","content":"hello"}`, `{"file_path":"/fixture","content":"hello","append":true}`, false},
		{"append-type", "Write", `{"file_path":"/fixture","content":"hello"}`, `{"file_path":"/fixture","content":"hello","append":"false"}`, false},
		{"content", "Write", `{"file_path":"/fixture","content":"hello"}`, `{"file_path":"/fixture","content":"other","extra":true}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := event{Call: "demo", CLIInput: json.RawMessage(tc.checked), Path: "/fixture", Content: "hello"}
			if tc.tool == "Bash" {
				v.Command, v.Content = true, "echo demo"
			}
			p := cliPrompt{Kind: "can_use_tool", Tool: tc.tool, Call: v.Call, Input: json.RawMessage(tc.native)}
			if p.matches(v) != tc.ok {
				t.Fatal("wrong input comparison")
			}
		})
	}
}

func TestCLIControlEnvelopeDuplicates(t *testing.T) {
	for _, raw := range []string{
		`{"request":{},"request":{}}`,
		`{"request_id":"first","request_\u0069d":"second","request":{}}`,
		`{"request":{"tool_name":"Write","TOOL_NAME":"Bash"}}`,
		`{"request":{"matched_ask_rule":{"source":"settings","source":"flagSettings"}}}`,
	} {
		if validCLIControlFrame([]byte(raw), "control_request") {
			t.Fatal("accepted ambiguous control frame", raw)
		}
	}
	if !validCLIControlFrame([]byte(`{"request":{"extra":1,"matched_ask_rule":{"future":true}},"new":{}}`), "control_request") {
		t.Fatal("rejected new metadata")
	}
}

// Deliberately not safe for concurrent Write and Close. The worker must
// serialize all calls, including the write that opens a conversation.
type cliStalledPipe struct {
	first, resume chan struct{}
	records       chan []byte
	closed        bool
}

func (p *cliStalledPipe) Write(line []byte) (int, error) {
	if p.first != nil {
		close(p.first)
		<-p.resume
		p.first = nil
	}
	if p.closed {
		return 0, io.ErrClosedPipe
	}
	p.records <- bytes.Clone(line)
	return len(line), nil
}

func (p *cliStalledPipe) Close() error {
	p.closed = true
	return nil
}

func TestCLIStdoutDrainsDuringStalledDenial(t *testing.T) {
	first := make(chan struct{})
	pipe := &cliStalledPipe{first: first, resume: make(chan struct{}), records: make(chan []byte, 2)}
	resume := sync.OnceFunc(func() { close(pipe.resume) })
	defer resume()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := &cliRun{input: pipe, cancel: cancel, done: make(chan struct{})}
	defer close(r.done)
	s := &cliStream{b: &bridge{cli: cliPool{running: map[string]*cliRun{"worker": r}}}, id: "worker", r: r}
	ids := []string{uuid.NewString(), uuid.NewString()}
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		for _, id := range ids {
			row, _ := json.Marshal(cliEnvelope{Type: "control_request", RequestID: id, Request: cliPrompt{Kind: "can_use_tool", Tool: "Write"}})
			_, _ = s.Write(append(row, '\n'))
		}
		_, _ = s.Write([]byte(`{"type":"assistant","text":"` + strings.Repeat("x", 256<<10) + "\"}\n"))
	}()
	for _, ready := range []chan struct{}{first, drained} {
		select {
		case <-ready:
		case <-time.After(time.Second):
			t.Fatal("stdout blocked on a pending stdin write")
		}
	}
	resume()
	for _, id := range ids {
		select {
		case line := <-pipe.records:
			if !bytes.Contains(line, []byte(id)) || !bytes.Contains(line, []byte(`"behavior":"deny"`)) {
				t.Fatal("missing or reordered denial")
			}
		case <-time.After(time.Second):
			t.Fatal("missing denial")
		}
	}
	r.closeInput()
	if !pipe.closed || ctx.Err() != nil {
		t.Fatal("normal backpressure should not stop the worker")
	}
}

func TestCLIInputConcurrentClose(t *testing.T) {
	first := make(chan struct{})
	pipe := &cliStalledPipe{first: first, resume: make(chan struct{}), records: make(chan []byte, 2)}
	r := &cliRun{input: pipe, cancel: func() {}}
	finished := make(chan error, 2)
	write := func() {
		_, err := r.writeInput(t.Context(), []byte("line\n"))
		finished <- err
	}
	go write()
	<-first
	go write()
	closed := make(chan struct{})
	go func() { r.closeInput(); close(closed) }()
	close(pipe.resume)
	<-closed
	for range 2 {
		if err := <-finished; err != nil && !errors.Is(err, io.ErrClosedPipe) {
			t.Fatal(err)
		}
	}
	if !pipe.closed || len(pipe.records) == 0 {
		t.Fatal("input closed during the first write")
	}
	if _, err := r.writeInput(t.Context(), []byte("late\n")); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal("wrote after close", err)
	}
}

func TestCLIInputTimeout(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	// The only reader never drains. Cancelling the worker closes that end.
	cancelled := make(chan struct{})
	r := &cliRun{input: writer, cancel: sync.OnceFunc(func() { close(cancelled); _ = reader.Close() })}
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Millisecond)
	defer cancel()
	start := time.Now()
	n, err := r.writeInput(ctx, make([]byte, 4<<20))
	if err == nil || n == 4<<20 || time.Since(start) > time.Second {
		t.Fatal("write did not respect caller deadline", err, n)
	}
	select {
	case <-cancelled:
	default:
		t.Fatal("blocked worker left running")
	}
	if n, err := r.writeInput(t.Context(), []byte("next\n")); n != 0 || !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal("tried to append to a partial frame")
	}
}

func TestCompletedCLIShutdown(t *testing.T) {
	reader, writer := io.Pipe()
	defer reader.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &cliRun{input: writer, done: make(chan struct{}), cancel: cancel}
	defer close(r.done)
	e := &engine{current: turn{State: "running"}}
	if r.finishCompleted(e) {
		t.Fatal("running task was treated as idle")
	}
	e.current.State = "completed"
	r.control.pending = &cliPending{}
	if r.finishCompleted(e) {
		t.Fatal("pending permission lost its separate shutdown path")
	}
	r.control.pending = nil
	if !r.finishCompleted(e) || r.finishCompleted(e) {
		t.Fatal("expected one graceful close")
	}
	read := make(chan error, 1)
	go func() { _, err := reader.Read(make([]byte, 1)); read <- err }()
	select {
	case err := <-read:
		if err != io.EOF || ctx.Err() != nil {
			t.Fatalf("want EOF before cancellation, got %v and %v", err, ctx.Err())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("worker stdin not closed")
	}
}
