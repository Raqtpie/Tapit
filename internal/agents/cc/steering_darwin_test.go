//go:build darwin && cc_offline

package cc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"tapit/internal/agents"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

// Use the production bridge and Mod in the same macOS sandbox as
// TestOfflineClaude. Only the model stream and Desktop MCP tools are local
// substitutes. Neither a submit reply nor a transcript alone proves delivery.
func TestOfflineClaudeSteer(t *testing.T) {
	for _, tc := range []struct {
		point   string
		timeout bool
	}{
		{"DuringTool", false}, {"BeforeRead", false}, {"NoFurtherTool", false},
		{"DuringTool", true}, {"NoFurtherTool", true},
	} {
		name := tc.point
		if tc.timeout {
			name += "AfterTimeout"
		}
		t.Run(name, func(t *testing.T) {
			p := &offlineSteerProbe{point: tc.point, timeout: tc.timeout, entered: make(chan struct{}), release: make(chan struct{})}
			runOfflineClaude(t, desktopTrial{parent: "claude-sonnet-4-6", ask: true, steer: p})
		})
	}
}

const (
	steerText  = "OFFLINE_STEER_CHANGE_OF_PLAN\n\n[Tapit attachments]\n/private/tmp/Tapit/uploads/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/data/chart 1.png"
	steerNever = "MUST_NOT_STEER"
)

type steerObservation struct {
	steers            int
	toolResult, stale bool
}

type offlineSteerProbe struct {
	point            string
	timeout          bool
	entered, release chan struct{}
	once             sync.Once
	mu               sync.Mutex
	seen             []steerObservation
}

func (p *offlineSteerProbe) hold(ctx context.Context) {
	p.once.Do(func() { close(p.entered) })
	select {
	case <-p.release:
	case <-ctx.Done():
	case <-time.After(commandTimeout + 10*time.Second):
	}
}

// Retain only marker counts from actual user-role blocks. Tool output never
// contains the steering marker. The initial warm-up is model request #1.
func (p *offlineSteerProbe) observe(ctx context.Context, rows []offlineMessage) {
	var v steerObservation
	// Content is raw JSON. The attachment block contains escaped newlines
	// and can be wrapped in other text by the engine.
	quoted, _ := json.Marshal(steerText)
	marker := string(quoted[1 : len(quoted)-1])
	for _, row := range rows {
		if row.Role != "user" {
			continue
		}
		x := string(row.Content)
		v.steers += strings.Count(x, marker)
		v.toolResult = v.toolResult || strings.Contains(x, "TOOL_GATE_FINISHED")
		v.stale = v.stale || strings.Contains(x, steerNever)
	}
	p.mu.Lock()
	p.seen = append(p.seen, v)
	n := len(p.seen)
	p.mu.Unlock()
	if n == 2 && p.point != "DuringTool" {
		p.hold(ctx)
	}
}

func (p *offlineSteerProbe) run(t *testing.T, ctx context.Context, b *bridge, h *offlineHost, read session.Read,
	send func(*fixtureObject), wait func(string, func() bool)) {
	current := func() message.Delta {
		v, _ := b.Read(ctx, read)
		d, _ := v.(message.Delta)
		return d
	}
	wait("steer capability", func() bool { return slices.Contains(b.Capabilities(), "message.steer") })
	initial := current().TurnID
	defer func() {
		select {
		case <-p.release:
		default:
			close(p.release)
		}
	}()
	switch p.point {
	case "DuringTool":
		send(&fixtureObject{"name": "mcp__ccd_session_mgmt__offline_gate", "input": fixtureObject{}})
	case "BeforeRead":
		path := filepath.Join(h.project, "read.txt")
		if err := os.WriteFile(path, []byte("TOOL_GATE_FINISHED"), 0600); err != nil {
			t.Fatal(err)
		}
		// Exercise a remote-origin turn as well as a host-origin one.
		h.next.Store(&fixtureObject{"name": "Read", "input": fixtureObject{"file_path": path}})
		if err := b.Send(ctx, message.Send{SessionID: read.SessionID, Text: "Offline fixture via Tapit"}); err != nil {
			t.Fatal("start via Tapit", err)
		}
	case "NoFurtherTool":
		send(nil)
	}
	select {
	case <-p.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("did not reach the controlled step")
	}
	d := current()
	if d.Final || d.TurnID == initial || d.State != "running" {
		t.Fatal("expected a new running turn", d.State)
	}
	steer := func(tid, text string) error {
		return b.Steer(ctx, message.Steer{SessionID: read.SessionID, TurnID: tid, Text: text})
	}
	if !errors.Is(steer(initial, steerNever), agents.ErrPromptNotSubmitted) || !errors.Is(steer(d.TurnID, " /"+steerNever), agents.ErrPromptNotSubmitted) {
		t.Fatal("stale turn or slash command was accepted")
	}
	reply := make(chan error, 1)
	start := time.Now()
	go func() { reply <- steer(d.TurnID, steerText) }()
	wait("steering command handed to Mod", func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		e := b.live(read.SessionID)
		return e != nil && e.job != nil && e.job.Op == "steer" && e.job.taken
	})
	// A distinct history poll must remain possible while submit waits.
	history := func() session.Page {
		page, err := b.History(ctx, session.History{SessionID: read.SessionID, Limit: 20})
		if err != nil {
			t.Fatal("history", err)
		}
		return page
	}
	history()
	var err error
	if p.timeout {
		// Waiting for the Go command deadline does not cancel a submission
		// already held by the host. Never treat timeout as rejection.
		err = <-reply
		if !errors.Is(err, errInactive) || time.Since(start) < commandTimeout {
			t.Fatal("expected uncertain delivery at command timeout", err)
		}
		close(p.release)
	} else {
		select {
		case err := <-reply:
			t.Fatal("submit resolved before the host processed the current step", err)
		default:
		}
		close(p.release)
		err = <-reply
	}
	wait("final response", func() bool { return current().Final })
	// The native host can defer a plugin prompt until after turn.complete.
	// Check the real turn and transcript again after another poll.
	page := history()
	if end := current(); end.TurnID != d.TurnID || end.State != "completed" || !end.Final {
		t.Fatal("steering opened another turn or changed the outcome", end.State)
	}
	for _, entry := range page.Entries {
		if strings.Contains(entry.Text, steerNever) || strings.Contains(entry.Text, steerText) {
			t.Fatal("steering became a separate transcript message")
		}
	}
	if !errors.Is(steer(d.TurnID, steerNever), agents.ErrPromptNotSubmitted) {
		t.Fatal("completed turn accepted steering")
	}
	want := []steerObservation{{}, {}}
	if p.point == "NoFurtherTool" {
		if !p.timeout && !errors.Is(err, agents.ErrPromptNotSubmitted) {
			t.Fatal("expected definite rejection after end_turn", err)
		}
		// Flush the native prompt queue with a new, independent user turn.
		// No deferred text may enter this turn or its conversation context.
		send(nil)
		wait("next user turn", func() bool {
			next := current()
			return next.Final && next.State == "completed" && next.TurnID != d.TurnID
		})
		want = append(want, steerObservation{})
	} else {
		if !p.timeout && err != nil {
			t.Fatal("current turn did not accept steering", err)
		}
		want = append(want, steerObservation{steers: 1, toolResult: true})
	}
	p.mu.Lock()
	seen := slices.Clone(p.seen)
	p.mu.Unlock()
	if !slices.Equal(seen, want) {
		t.Fatalf("unexpected model requests %+v", seen)
	}
	t.Logf("same turn, steering after tool=%t, timed out before release=%t", p.point != "NoFurtherTool", p.timeout)
}
