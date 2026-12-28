package daemon

import (
	"context"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"tapit/internal/agents"
	repo "tapit/internal/storage/repository"
	"tapit/protocol"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

type telemetryRuntime struct {
	prepareRuntime
	steps   protocol.SessionSteps
	usage   protocol.SessionContext
	changes protocol.SessionChanges
	reads   int
	steered []message.Steer
}

func (a *telemetryRuntime) Steps(context.Context, protocol.StepsRead) (protocol.SessionSteps, error) {
	a.reads++
	return a.steps, a.err
}
func (a *telemetryRuntime) Context(context.Context, protocol.ContextRead) (protocol.SessionContext, error) {
	a.reads++
	return a.usage, a.err
}
func (a *telemetryRuntime) Changes(context.Context, protocol.ChangesRead) (protocol.SessionChanges, error) {
	a.reads++
	return a.changes, a.err
}
func (a *telemetryRuntime) Steer(_ context.Context, q message.Steer) error {
	a.steered = append(a.steered, q)
	return a.err
}

func TestTelemetryUsesCurrentCapabilitiesAndNeverClaimsARead(t *testing.T) {
	caps := []string{"session.step", "session.context", "session.changes", "message.steer"}
	runtime := &telemetryRuntime{prepareRuntime: prepareRuntime{capabilities: caps}}
	reg := agents.Registry{
		prepareAdapter{name: "active", runtime: runtime},
		prepareAdapter{name: "legacy", runtime: &prepareRuntime{capabilities: caps}},
	}
	s := snapshot(t.Context(), reg)
	for _, cap := range caps {
		if !slices.Contains(s.Agents[0].Capabilities, cap) || slices.Contains(s.Agents[1].Capabilities, cap) {
			t.Fatal("advertised capability without implementation or lost live capability", cap)
		}
	}
	db := &stopStore{seen: map[string]bool{}}
	call := func(body protocol.Payload) protocol.Payload {
		t.Helper()
		q := negotiatedRequest(t, "same", "active", body, caps...)
		return deviceReply(t.Context(), db, repo.Link{}, q, reg)
	}
	notAvailable := func(body protocol.Payload) {
		t.Helper()
		if got := call(body); got != (session.Result{Code: "not_available"}) {
			t.Fatalf("expected unavailable for %T, got %T", body, got)
		}
	}
	steps := protocol.StepsRead{SessionID: "s", TurnID: "t"}
	usage := protocol.ContextRead{SessionID: "s"}
	changes := protocol.ChangesRead{SessionID: "s", Scope: "branch"}
	steer := message.Steer{SessionID: "s", TurnID: "t", Text: "hint"}
	runtime.capabilities = nil
	for _, body := range []protocol.Payload{steps, usage, changes, steer} {
		notAvailable(body)
	}
	if runtime.reads != 0 || len(runtime.steered) != 0 || len(db.seen) != 0 {
		t.Fatal("revoked operation dispatched")
	}
	runtime.capabilities = caps
	n := int64(123)
	runtime.steps = protocol.SessionSteps{SessionID: "s", TurnID: "other", Steps: []protocol.TurnStep{}}
	runtime.usage = protocol.SessionContext{SessionID: "another", UsedTokens: &n}
	runtime.changes = protocol.SessionChanges{SessionID: "s", Scope: "turn", TurnID: "t", Files: []protocol.ChangedFile{}}
	for _, body := range []protocol.Payload{steps, usage, changes} {
		notAvailable(body)
	}
	runtime.steps.TurnID = "t"
	runtime.usage.SessionID = "s"
	runtime.changes.Scope, runtime.changes.TurnID = "workspace", ""
	runtime.err = context.DeadlineExceeded
	for _, body := range []protocol.Payload{steps, usage, changes} {
		notAvailable(body)
	}
	runtime.err = nil
	for range 2 {
		if call(steps).Kind() != "session.steps" || call(usage).Kind() != "session.context" || call(changes).Kind() != "session.changes" {
			t.Fatal("read unavailable")
		}
	}
	if len(db.seen) != 0 || runtime.reads != 12 {
		t.Fatal("read consumed command ID or performed extra requests")
	}
	if !call(steer).(session.Result).Accepted || call(steer).(session.Result).Code != "duplicate_or_revoked" ||
		!reflect.DeepEqual(runtime.steered, []message.Steer{steer}) {
		t.Fatal("steer was changed, lost or repeated")
	}
}

func TestStepSnapshotKeepsLatestVisibleRevisions(t *testing.T) {
	q := protocol.StepsRead{SessionID: "s", TurnID: "t"}
	rows := make([]protocol.TurnStep, 0, protocol.MaxTurnSteps+3)
	for i := protocol.MaxTurnSteps + 2; i > 0; i-- {
		rows = append(rows, protocol.TurnStep{
			SessionID: "s", TurnID: "t", StepID: strconv.Itoa(i), Sequence: int64(i),
			Type: "tool", Tool: "read", Status: "running",
		})
	}
	last := rows[len(rows)-1]
	last.Status = "completed"
	last.Sequence = int64(len(rows) + 1)
	last.Summary = "a" + strings.Repeat("测", protocol.MaxStepSummaryBytes)
	rows = append(rows, last)
	page := protocol.SessionSteps{SessionID: "s", TurnID: "t", Steps: rows}
	result, ok := stepSnapshot(q, page)
	if !ok || !result.Valid() || len(result.Steps) != protocol.MaxTurnSteps || result.Steps[0].Sequence != 4 {
		t.Fatal("did not retain latest unique steps")
	}
	end := result.Steps[len(result.Steps)-1]
	if end.StepID != last.StepID || end.Status != "completed" || !utf8.ValidString(end.Summary) ||
		len(end.Summary) != protocol.MaxStepSummaryBytes-2 || !strings.HasPrefix(last.Summary, end.Summary) ||
		end.DurationMS != nil || rows[len(rows)-1].Summary != last.Summary || rows[0].Sequence != protocol.MaxTurnSteps+2 {
		t.Fatal("changed revision, invalid truncation or mutated adapter state")
	}
	rows[0].TurnID = "other"
	if _, ok := stepSnapshot(q, page); ok {
		t.Fatal("mixed turns accepted")
	}
	rows[0].TurnID = "t"
	rows[0].Tool = "raw_call"
	if _, ok := stepSnapshot(q, page); ok {
		t.Fatal("unapproved tool leaked")
	}
}
