package cc

import (
	"context"
	"path"
	"path/filepath"
	"slices"
	"strconv"

	"tapit/internal/agents"
	"tapit/internal/agents/stepdetail"
	"tapit/internal/agents/workdiff"
	"tapit/protocol"
	"tapit/protocol/session"
)

// The local Mod projects public tool results onto a bounded snapshot.
// Never read the target again or resolve command/output paths here.
type timelineReport struct {
	Plan  []session.PlanItem
	Steps []toolObservation
	Files []string
}

type toolObservation struct {
	Seq                int64
	Tool, Status       string
	Target             string
	DurationMS         *int64
	Command, Output    string
	Truncated          bool
	StartLine, EndLine int64
}

func (item toolObservation) detail(s protocol.TurnStep) protocol.TurnStep {
	switch s.Tool {
	case "command":
		if item.Command != "" {
			s.Command = item.Command
			if s.Status == "completed" || s.Status == "failed" {
				s.Output, s.Truncated = item.Output, item.Truncated
			}
		}
	case "read":
		if s.Summary == "" || s.Status != "completed" || item.Command != "" || item.Output == "" {
			break
		}
		label := item.Target
		if item.StartLine > 0 && item.StartLine < 1<<32 {
			label += ":" + strconv.FormatInt(item.StartLine, 10)
			if item.EndLine > item.StartLine && item.EndLine < 1<<32 {
				label += "-" + strconv.FormatInt(item.EndLine, 10)
			}
		}
		if len(label) <= protocol.MaxStepSummaryBytes {
			s.Summary, s.Output, s.Truncated = label, item.Output, item.Truncated
		}
	}
	return s // Bound sanitizes the complete snapshot before it is stored.
}

// A present but empty report clears usage on compaction. A missing report is
// a heartbeat on which no reading was taken.
type contextReport struct {
	Tokens, Window *int64
}

type engineObservations struct {
	plan   []session.PlanItem
	rootID string
	tid    string
	steps  []protocol.TurnStep
	files  []string
	usage  contextReport
}

// All calls are under b.mu. A Desktop checkout and the main working tree can
// belong to one project group, but they cannot share a change snapshot.
func (b *bridge) observedRoot(id string, e *engine) (string, bool) {
	if !isCLI(id) {
		return b.desktopRoot(id, e.project)
	}
	p, ok := b.cliProject(e.project)
	return p.Path, ok && b.cli.saved[id].Project == e.project && b.cli.running[id] != nil && b.cli.running[id].spec.Session == e.sid
}

func (b *bridge) observeTelemetry(e *engine, v event) {
	o := &e.observations
	if o.rootID == "" {
		if root, ok := b.observedRoot(v.ID, e); ok {
			o.rootID = hintIdentity(project{Path: root})
		}
	}
	if o.tid != e.current.TID {
		o.plan = nil
		o.tid, o.steps, o.files = e.current.TID, nil, nil
	}
	// The last running heartbeat can arrive after /end, or after a new turn.
	if v.Turn == nil && e.current.TID != "" || v.Turn != nil &&
		(v.Turn.TID != e.current.TID || v.Turn.State != e.current.State) {
		return
	}
	if c := v.Context; c != nil {
		o.usage = contextReport{}
		if c.Tokens != nil && *c.Tokens >= 0 && *c.Tokens < 1<<53 {
			o.usage.Tokens = new(*c.Tokens)
			if c.Window != nil && *c.Window > 0 && *c.Window < 1<<53 {
				o.usage.Window = new(*c.Window)
			}
		}
	}
	image := v.Timeline
	if image == nil || o.tid == "" || len(image.Steps) > protocol.MaxTurnSteps || len(image.Files) > 1024 {
		return
	}
	out := protocol.SessionSteps{SessionID: v.ID, TurnID: o.tid, Steps: make([]protocol.TurnStep, 0, len(image.Steps))}
	for _, item := range image.Steps {
		s := protocol.TurnStep{SessionID: v.ID, TurnID: o.tid, StepID: "cc-" + strconv.FormatInt(item.Seq, 10),
			Sequence: item.Seq, Type: "tool", Tool: item.Tool, Status: item.Status}
		if (s.Tool == "read" || s.Tool == "write" || s.Tool == "edit") && workdiff.SafePath(item.Target) {
			if name := path.Base(item.Target); len(name) <= protocol.MaxStepSummaryBytes {
				s.Summary = name
			}
		}
		if s.Status == "running" && e.current.State != "running" {
			continue
		}
		if item.DurationMS != nil && *item.DurationMS > 0 && s.Status != "running" {
			s.DurationMS = new(*item.DurationMS)
		}
		out.Steps = append(out.Steps, item.detail(s))
	}
	out.Steps = stepdetail.Bound(out.Steps)
	if !out.Valid() {
		return
	}
	var files []string
	for _, name := range image.Files {
		if workdiff.SafePath(name) {
			files = append(files, name)
		}
	}
	o.steps, o.files = out.Steps, files
	o.plan = nil
	if (&session.Progress{Plan: image.Plan}).Valid() {
		o.plan = slices.Clone(image.Plan)
	}
}

func (b *bridge) Steps(ctx context.Context, q protocol.StepsRead) (protocol.SessionSteps, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.live(q.SessionID)
	if ctx.Err() != nil || !q.Valid() || e == nil || e.current.TID != q.TurnID {
		return protocol.SessionSteps{}, errInactive
	}
	out := protocol.SessionSteps{SessionID: q.SessionID, TurnID: q.TurnID, Steps: []protocol.TurnStep{}}
	if e.observations.tid == q.TurnID {
		out.Plan = slices.Clone(e.observations.plan)
		for _, step := range e.observations.steps {
			if step.Status == "running" && e.current.State != "running" {
				continue
			}
			if step.DurationMS != nil {
				step.DurationMS = new(*step.DurationMS)
			}
			out.Steps = append(out.Steps, step)
		}
	}
	out.Steps = stepdetail.Bound(out.Steps)
	return out, nil
}

func (b *bridge) Context(ctx context.Context, q protocol.ContextRead) (protocol.SessionContext, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.live(q.SessionID)
	if ctx.Err() != nil || !q.Valid() || e == nil || e.observations.usage.Tokens == nil {
		return protocol.SessionContext{}, errInactive
	}
	c := e.observations.usage
	out := protocol.SessionContext{SessionID: q.SessionID, UsedTokens: new(*c.Tokens)}
	if c.Window != nil {
		out.LimitTokens = new(*c.Window)
	}
	return out, nil
}

func (b *bridge) changeSource(q protocol.ChangesRead) (*engine, string, []string) {
	e := b.live(q.SessionID)
	if e == nil || e.observations.rootID == "" {
		return nil, "", nil
	}
	root, ok := b.observedRoot(q.SessionID, e)
	if !ok || hintIdentity(project{Path: root}) != e.observations.rootID {
		return nil, "", nil
	}
	if q.Scope == "turn" {
		if q.TurnID != e.current.TID || q.TurnID != e.observations.tid || len(e.observations.files) == 0 {
			return nil, "", nil
		}
		return e, root, slices.Clone(e.observations.files)
	}
	return e, root, nil
}

func (b *bridge) Changes(ctx context.Context, q protocol.ChangesRead) (protocol.SessionChanges, error) {
	if ctx.Err() != nil || !q.Valid() {
		return protocol.SessionChanges{}, errInactive
	}
	b.mu.Lock()
	e, root, files := b.changeSource(q)
	b.mu.Unlock()
	if e == nil || agents.ValidateGeneralDir(root, filepath.Dir(filepath.Dir(b.cfg.Socket))) != nil {
		return protocol.SessionChanges{}, errInactive
	}
	// Never hold the bridge lock while waiting for Git. Recheck the exact
	// binding and turn filter before handing the result to a reader.
	out, err := workdiff.Read(ctx, root, q, files)
	if err != nil {
		return protocol.SessionChanges{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	current, target, paths := b.changeSource(q)
	if current != e || target != root || !slices.Equal(files, paths) || ctx.Err() != nil {
		return protocol.SessionChanges{}, errInactive
	}
	return out, nil
}
