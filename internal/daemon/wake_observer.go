package daemon

import (
	"context"
	"slices"
	"time"

	"tapit/internal/agents"
	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/question"
	"tapit/protocol/session"
)

// Only the daemon's route lookup sees the real session ID.
type wakeEvent struct{ Agent, SessionID, Event string }

const wakeLongTask = 30 * time.Second

// One polling loop owns this state. A missing agent has no baseline yet.
// Retain only live observations, never titles, replies or approval details.
type wakeObserver struct {
	active map[string]map[string]wakeTask
}

type wakeTask struct {
	since    time.Time
	turn     string
	last     approval.Ref
	desktop  bool
	baseline bool
	unknown  bool
}

func (o *wakeObserver) scan(ctx context.Context, adapters agents.Registry, now time.Time) []wakeEvent {
	if o.active == nil {
		o.active = make(map[string]map[string]wakeTask)
	}
	var events []wakeEvent
	for _, adapter := range adapters {
		if ctx.Err() != nil {
			break
		}
		host, err := adapter.Open(ctx)
		if err != nil || host == nil {
			continue
		}
		events = append(events, o.observe(ctx, host, adapter.Name(), now)...)
		host.Close()
	}
	return events
}

func wakeRows(ctx context.Context, host agents.Runtime, name string) ([]session.Info, bool) {
	if index, ok := host.(interface {
		WakeActivity(context.Context) ([]session.Info, error)
	}); ok {
		rows, err := index.WakeActivity(ctx)
		return rows, err == nil
	}
	q := session.List{Agent: name, IncludeActivity: true, IncludeOrigins: name == "cc"}
	var rows []session.Info
	seen := map[string]bool{}
	for ctx.Err() == nil {
		page, err := host.List(ctx, q)
		if err != nil || page.Agent != name || !page.Valid() {
			return nil, false
		}
		before := len(rows)
		for _, row := range page.Sessions {
			if !seen[row.ID] {
				seen[row.ID] = true
				rows = append(rows, session.Info{ID: row.ID, Activity: row.Activity})
			}
		}
		if !page.More {
			return rows, true
		}
		if len(rows) == before {
			return nil, false
		}
		q.Offset += len(page.Sessions)
	}
	return nil, false
}

func (o *wakeObserver) observe(ctx context.Context, host agents.Runtime, name string, now time.Time) []wakeEvent {
	rows, complete := wakeRows(ctx, host, name)
	if !complete {
		return nil // A partial catalog cannot establish a baseline or retire a task.
	}
	previous := o.active[name]
	next := make(map[string]wakeTask)
	// A questions-only adapter cannot produce approval events. Avoid
	// opening its latest reply merely to distinguish one kind of wait.
	canApprove, desktop := true, false
	if provider, declared := host.(agents.CapabilityProvider); declared {
		caps := provider.Capabilities()
		canApprove = slices.Contains(caps, "approval.decision")
		desktop = name == "cc" && slices.Contains(caps, "approval.desktop-prompt")
	}
	var events []wakeEvent
	for _, row := range rows {
		if ctx.Err() != nil {
			return nil
		}
		task, known := previous[row.ID]
		switch row.Activity {
		case session.Idle, session.Cancelled, session.Failed:
			if known && !task.unknown && now.Sub(task.since) >= wakeLongTask {
				events = append(events, wakeEvent{name, row.ID, "done"})
			}
			continue
		case session.Running, session.Pending:
			if !known {
				task = wakeTask{since: now, baseline: previous == nil}
			} else if task.unknown {
				task.since, task.unknown = now, false
			}
		default:
			if known {
				task.unknown = true
				next[row.ID] = task
			}
			continue
		}
		if row.Activity == session.Pending && canApprove || desktop {
			turn, ref, notice, ok := wakePending(ctx, host, name, row.ID, desktop)
			if !ok {
				next[row.ID] = task // A failed read cannot clear or re-arm a card.
				continue
			}
			if turn != "" {
				if task.turn != "" && turn != task.turn {
					task = wakeTask{since: now}
				}
				task.turn = turn
			}
			if !task.baseline && (notice && !task.desktop || ref.Valid() && ref != task.last) {
				events = append(events, wakeEvent{name, row.ID, "approval"})
			}
			if ref.Valid() {
				task.last = ref
			}
			task.desktop = notice
		}
		task.baseline = false
		next[row.ID] = task
	}
	if ctx.Err() != nil {
		return nil
	}
	o.active[name] = next
	return events
}

// Pending includes questions. CC desktop-only notices can also appear while
// running. Never infer either from text, or use History or PrepareStart.
func wakePending(ctx context.Context, host agents.Runtime, name, id string, desktop bool) (turnID string, card approval.Ref, desktopWait, observed bool) {
	if reader, ok := host.(interface {
		WakeStatus(context.Context, string) (turn string, ref approval.Ref, desktop bool, err error)
	}); ok {
		turn, ref, notice, err := reader.WakeStatus(ctx, id)
		if err != nil || ref != (approval.Ref{}) && (!ref.Valid() || ref.SessionID != id || ref.TurnID != turn || turn == "idle") {
			return "", approval.Ref{}, false, false
		}
		return turn, ref, desktop && notice && turn != "" && turn != "idle", true
	}
	q := session.Read{SessionID: id, Step: -1, IncludeQuestion: true, IncludeDesktopApproval: desktop,
		IncludeApprovalDetails: true, IncludeHostLifetime: true, IncludeSessionChoice: true,
		IncludeChanges: true, IncludeNetwork: true, IncludeCommandFile: true, IncludeApprovalScopes: true}
	switch v := readReply(ctx, host, name, q).(type) {
	case approval.Request:
		return v.TurnID, v.Ref, false, v.TurnID != "idle"
	case question.Request:
		return v.TurnID, approval.Ref{}, false, true
	case message.Delta:
		return v.TurnID, approval.Ref{}, v.DesktopApprovalPending, true
	}
	return "", approval.Ref{}, false, false
}
