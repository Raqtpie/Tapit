//go:build !windows

package cc

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"tapit/protocol"
	"tapit/protocol/session"
)

func TestLiveReplyRecoveryBeforeCompletion(t *testing.T) {
	for _, scenario := range []string{"lost", "late", "lost receipt"} {
		t.Run(scenario, func(t *testing.T) {
			_, b, v := isolated(t)
			v.TID = "live"
			v.Turn = &turn{TID: v.TID, State: "running"}
			b.handle("/turn", v)
			reader := phoneCursor{Read: session.Read{SessionID: v.ID, Step: -1}}
			send := func(seq int, text string, repair ...deltaRepair) {
				t.Helper()
				v.Seq, v.Text, v.Repair = seq, text, repair
				if b.handle("/delta", v) == nil {
					t.Fatal("rejected", seq)
				}
			}
			send(1, "start")
			reader.read(t, b)
			other := reader
			if scenario == "late" {
				send(3, "tail")
				if d := reader.read(t, b); d.Text != "" || d.Reset || d.Final {
					t.Fatal("displayed a hole")
				}
				send(2, "🌊")
			} else {
				if scenario == "lost receipt" {
					send(2, "🌊")
				}
				send(3, "tail", deltaRepair{Seq: 2, Text: "🌊"})
			}
			for _, p := range []*phoneCursor{&reader, &other} {
				if d := p.read(t, b); d.Final || d.Reset || p.text != "start🌊tail" {
					t.Fatal("did not repair running stream", d)
				}
			}
			send(4, "more")
			if d := reader.read(t, b); d.Reset || d.Final || d.Text != "more" {
				t.Fatal("subsequent streaming stalled", d)
			}
			v.Turn = &turn{TID: v.TID, State: "completed", Snapshot: true}
			v.Text = "authoritative"
			b.handle("/end", v)
			other.finish(t, b, v.Text)
			reader.finish(t, b, v.Text)
		})
	}
}

func TestReplyRepairBoundsAndIsolation(t *testing.T) {
	var r replyText
	if r.appendReply(event{Seq: 2, Text: "end", Repair: []deltaRepair{{Seq: 2, Text: "wrong"}}}) ||
		r.appendReply(event{Seq: 20, Repair: make([]deltaRepair, repairWindow+1)}) || len(r.text) != 0 {
		t.Fatal("invalid repair changed the visible prefix")
	}
	for i := 2; i < 500; i++ {
		r.appendReply(event{Seq: i, Text: "x"})
	}
	if !r.gap || len(r.queued) > repairWindow || len(r.text) != 0 {
		t.Fatal("unbounded reorder window")
	}
	r.finishReply(event{Turn: &turn{TID: "t", State: "cancelled"}})
	if r.queued != nil || string(r.text) != truncatedReply || r.appendReply(event{Seq: 1, Text: "late"}) {
		t.Fatal("late packet or missing truncation")
	}
}

func TestCCLiveTelemetry(t *testing.T) {
	_, b, v := isolated(t)
	for _, cap := range []string{"session.step", "session.context", "session.changes"} {
		if !slices.Contains(b.Capabilities(), cap) {
			t.Fatal("missing capability", cap)
		}
	}
	usage := protocol.ContextRead{SessionID: v.ID}
	if _, err := b.Context(t.Context(), usage); err == nil {
		t.Fatal("reported an unknown measurement")
	}
	read := protocol.StepsRead{SessionID: v.ID, TurnID: "one"}
	v.Turn = &turn{TID: read.TurnID, State: "running"}
	b.handle("/turn", v)
	got, err := b.Steps(t.Context(), read)
	if err != nil || !got.Valid() || len(got.Steps) != 0 {
		t.Fatal("unknown steps are an empty snapshot", got, err)
	}
	v.Timeline = &timelineReport{Steps: []toolObservation{
		{Seq: 1, Tool: "read", Target: "src/main.go", Status: "completed", DurationMS: new(int64(124))},
		{Seq: 2, Tool: "edit", Target: "src/.env", Status: "failed"},
		{Seq: 3, Tool: "read", Target: "/elsewhere/hidden.txt", Status: "completed"},
		{Seq: 4, Tool: "command", Target: "echo hidden", Status: "running", DurationMS: new(int64(12))},
	}}
	v.Context = &contextReport{Tokens: new(int64(91)), Window: new(int64(175))}
	b.handle("/poll", v)
	got, err = b.Steps(t.Context(), read)
	if err != nil || !got.Valid() || len(got.Steps) != 4 || got.Steps[0].Summary != "main.go" ||
		*got.Steps[0].DurationMS != 124 || got.Steps[3].Status != "running" || got.Steps[3].DurationMS != nil {
		t.Fatal(got, err)
	}
	raw, _ := json.Marshal(got)
	if strings.Contains(string(raw), "hidden") || strings.Contains(string(raw), ".env") || strings.Contains(string(raw), "src/") {
		t.Fatal("details leaked into step", string(raw))
	}
	context, err := b.Context(t.Context(), usage)
	if err != nil || !context.Valid() || *context.UsedTokens != 91 || *context.LimitTokens != 175 {
		t.Fatal(context, err)
	}
	*context.UsedTokens, *got.Steps[0].DurationMS = 0, 0
	again, _ := b.Context(t.Context(), usage)
	got, _ = b.Steps(t.Context(), read)
	if *again.UsedTokens != 91 || *got.Steps[0].DurationMS != 124 {
		t.Fatal("mutable result escaped the lock")
	}
	// An old running poll must never revive a completed operation or
	// overwrite the last host measurement with a stale sample.
	end := v
	end.Turn = &turn{TID: read.TurnID, State: "completed"}
	end.Timeline = &timelineReport{Steps: []toolObservation{{Seq: 4, Tool: "command", Status: "completed"}}}
	end.Context = &contextReport{Tokens: new(int64(92))}
	b.handle("/end", end)
	b.handle("/poll", v)
	got, _ = b.Steps(t.Context(), read)
	again, _ = b.Context(t.Context(), usage)
	if len(got.Steps) != 1 || got.Steps[0].Status != "completed" || *again.UsedTokens != 92 || again.LimitTokens != nil {
		t.Fatal("stale observation", got, again)
	}
	end.Context, end.Timeline = &contextReport{}, nil
	b.handle("/poll", end)
	if _, err := b.Context(t.Context(), usage); err == nil {
		t.Fatal("kept the old usage after compaction")
	}
	v.Turn = &turn{TID: "new", State: "running"}
	b.handle("/turn", v)
	if _, err := b.Steps(t.Context(), read); err == nil {
		t.Fatal("read from an unrelated turn")
	}
	read.TurnID = "new"
	got, _ = b.Steps(t.Context(), read)
	if !got.Valid() || len(got.Steps) != 0 {
		t.Fatal("carried old tool calls to the new turn")
	}
	b.engines[v.ID].seen = time.Now().Add(-engineTTL)
	if _, err := b.Steps(t.Context(), read); err == nil {
		t.Fatal("stale host exposed observations")
	}
}

func TestCCBoundChanges(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	_, b, v := isolated(t)
	root := b.cfg.Projects[0].Path
	init := exec.CommandContext(t.Context(), "git", "init", "-q")
	init.Dir, init.Env = root, []string{"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_ALLOW_PROTOCOL="}
	if err := init.Run(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"observed.go", "unrelated.go", ".env"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("package test\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	q := protocol.ChangesRead{SessionID: v.ID, TurnID: "edit", Scope: "turn"}
	v.Turn = &turn{TID: q.TurnID, State: "running"}
	b.handle("/turn", v)
	if _, err := b.Changes(t.Context(), q); err == nil {
		t.Fatal("unknown turn paths exposed a workspace")
	}
	v.Timeline = &timelineReport{
		Steps: []toolObservation{{Seq: 1, Tool: "write", Status: "completed", Target: "observed.go"}},
		Files: []string{"observed.go", "../unrelated.go", ".env", filepath.Join(root, "unrelated.go")},
	}
	b.handle("/poll", v)
	changes, err := b.Changes(t.Context(), q)
	if err != nil || !q.Matches(changes) || len(changes.Files) != 1 || changes.Files[0].Path != "observed.go" || changes.Files[0].Diff == nil {
		t.Fatal(changes, err)
	}
	q.Scope, q.TurnID = "branch", ""
	changes, err = b.Changes(t.Context(), q)
	if err != nil || changes.Scope != "workspace" || len(changes.Files) != 2 {
		t.Fatal("unknown base was not accurately reported", changes, err)
	}
	if err := os.Rename(root, root+".old"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Rename(root+".old", root); err != nil {
			t.Error(err)
		}
	})
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(root) })
	if engine, _, _ := b.changeSource(q); engine != nil {
		t.Fatal("changed project directory inherited access")
	}
}

func TestCCPrivateTelemetryBinding(t *testing.T) {
	_, b, v := isolated(t)
	v.Turn = &turn{TID: "active", State: "running"}
	b.handle("/turn", v)
	post := func(op string, packet any) int {
		t.Helper()
		body, err := json.Marshal(packet)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		b.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "http://localhost/"+op, bytes.NewReader(body)))
		return w.Code
	}
	v.Timeline = &timelineReport{Steps: []toolObservation{{Seq: 1, Tool: "edit", Target: "src/a.go", Status: "running"}}}
	stale := v
	stale.SID = "different"
	if post("poll", stale) != http.StatusConflict {
		t.Fatal("a different engine published a timeline")
	}
	wrong := v
	wrong.Project = "unregistered"
	if post("poll", wrong) != http.StatusForbidden {
		t.Fatal("a different project published a timeline")
	}
	if post("poll", v) != http.StatusOK {
		t.Fatal("local host unavailable")
	}
	for _, invalid := range [][]toolObservation{
		{{Seq: 1, Tool: "hidden", Status: "completed"}},
		{{Seq: 2, Tool: "edit", Status: "completed"}, {Seq: 2, Tool: "edit", Status: "completed"}},
		make([]toolObservation, protocol.MaxTurnSteps+1),
	} {
		v.Timeline.Steps = invalid
		if post("poll", v) != http.StatusOK {
			t.Fatal("invalid telemetry disrupted the regular heartbeat")
		}
	}
	got, err := b.Steps(t.Context(), protocol.StepsRead{SessionID: v.ID, TurnID: v.Turn.TID})
	if err != nil || len(got.Steps) != 1 || got.Steps[0].Summary != "a.go" || got.Steps[0].Status != "running" {
		t.Fatal("invalid report poisoned the last good snapshot", err, got)
	}
	// Exercise the Mod's lower-case JSON fields across the same boundary.
	packet := map[string]any{
		"sid": v.SID, "id": v.ID, "project": v.Project, "tid": "previous", "seq": 2,
		"text": "second", "repair": []any{map[string]any{"seq": 1, "text": "first"}},
	}
	if post("delta", packet) != http.StatusConflict {
		t.Fatal("an old turn repaired the active stream")
	}
	packet["tid"] = v.Turn.TID
	if post("delta", packet) != http.StatusOK {
		t.Fatal("private repair request failed")
	}
	p := phoneCursor{Read: session.Read{SessionID: v.ID}}
	if d := p.read(t, b); d.Final || p.text != "firstsecond" {
		t.Fatal("private repair request changed the host stream", d)
	}
}

func TestCCToolDetailsUseOnlyPublicResults(t *testing.T) {
	_, b, v := isolated(t)
	v.Turn = &turn{TID: "detail", State: "running"}
	b.handle("/turn", v)
	q := protocol.StepsRead{SessionID: v.ID, TurnID: v.Turn.TID}
	v.Timeline = &timelineReport{Steps: []toolObservation{
		{Seq: 1, Tool: "command", Status: "completed", Command: "echo probe", Output: "probe"},
		{Seq: 2, Tool: "read", Status: "completed", Target: "src/code.go", Output: "func test() {\n}", StartLine: 12, EndLine: 13},
		{Seq: 3, Tool: "command", Status: "running", Command: "git status", Output: "not a result yet"},
		{Seq: 4, Tool: "command", Status: "completed", Command: "env", Output: "hidden"},
		{Seq: 5, Tool: "command", Status: "completed", Command: "echo probe", Output: "secret=hidden"},
		{Seq: 6, Tool: "read", Status: "completed", Target: "src/.env", Output: "hidden"},
		{Seq: 7, Tool: "read", Status: "completed", Target: "/private/tmp/code.go", Output: "hidden"},
		{Seq: 8, Tool: "edit", Status: "completed", Target: "src/code.go", Command: "hidden", Output: "hidden"},
		{Seq: 9, Tool: "read", Status: "completed", Target: "src/code.go", Output: strings.Repeat("a", 5000) + "\npassword=hidden"},
		{Seq: 10, Tool: "command", Status: "completed", Command: "echo probe", Output: "<thinking>hidden</thinking>"},
		{Seq: 11, Tool: "read", Status: "completed", Target: "src/auth/token.go", Output: "package auth\npassword=hidden\n// done"},
	}}
	b.handle("/poll", v)
	page, err := b.Steps(t.Context(), q)
	if err != nil || !page.Valid() || len(page.Steps) != 11 {
		t.Fatal("public snapshot", err)
	}
	if got := page.Steps[0]; got.Command != "echo probe" || got.Output != "probe" {
		t.Fatal("expected actual command and output", got)
	}
	if got := page.Steps[1]; got.Summary != "src/code.go:12-13" || got.Output != "func test() {\n}" || got.Command != "" {
		t.Fatal("missing read excerpt", got)
	}
	if got := page.Steps[2]; got.Command != "git status" || got.Output != "" {
		t.Fatal("running status fabricated an output", got)
	}
	if got := page.Steps[8]; got.Output != strings.Repeat("a", protocol.MaxStepOutputBytes) || !got.Truncated {
		t.Fatal("lost safe content preceding a sensitive line")
	}
	if got := page.Steps[10]; got.Summary != "src/auth/token.go" || got.Output != "package auth\n[redacted]\n// done" {
		t.Fatal("lost source file or unmasked credential")
	}
	for _, s := range page.Steps[3:10] {
		if s.Sequence == 9 {
			continue
		}
		if s.Output != "" || s.Command == "env" || s.Command == "hidden" || s.Truncated {
			t.Fatal("private detail was projected", s.Sequence)
		}
	}
	v.Timeline.Steps = nil
	for i := range protocol.MaxTurnSteps {
		v.Timeline.Steps = append(v.Timeline.Steps, toolObservation{Seq: int64(i + 1), Tool: "command", Status: "completed",
			Command: "echo probe", Output: strings.Repeat("🌊", 1200)})
	}
	b.handle("/poll", v)
	page, err = b.Steps(t.Context(), q)
	if err != nil || !page.Valid() || len(page.Steps) != protocol.MaxTurnSteps ||
		page.Steps[0].DetailBytes() != 0 || !page.Steps[protocol.MaxTurnSteps-1].Truncated {
		t.Fatal("did not bound detail bytes and preserve recent observations", err)
	}
}
