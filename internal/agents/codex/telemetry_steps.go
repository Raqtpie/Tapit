package codex

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"tapit/internal/agents"
	"tapit/internal/agents/stepdetail"
	"tapit/internal/display"
	"tapit/protocol"
	"tapit/protocol/session"
)

var (
	_ agents.StepReader    = (*client)(nil)
	_ agents.ContextReader = (*client)(nil)
)

// Use the commandExecution display fields and public summaries. Never
// decode raw tool arguments or private reasoning as step details.
type stepFields struct {
	Command          string       `json:"command,omitempty"`
	Cwd              string       `json:"cwd,omitempty"`
	AggregatedOutput string       `json:"aggregatedOutput,omitempty"`
	Status           string       `json:"status,omitempty"`
	DurationMS       *int64       `json:"durationMs,omitempty"`
	Summary          []string     `json:"summary,omitempty"`
	CommandActions   []stepAction `json:"commandActions,omitempty"`
}

type stepAction struct {
	Type, Path string
}

// total is cumulative billing usage. last already includes cached input and
// reasoning output, so adding any other counter would double count tokens.
type usageFields struct {
	turn               string
	Last               struct{ TotalTokens *int64 }
	ModelContextWindow *int64
}

type observedStep struct {
	protocol.TurnStep
	started int64
}

type turnTelemetry struct {
	plan           []session.PlanItem
	usage          usageFields
	steps          []observedStep
	sequence       int64
	pendingSummary struct {
		id, text string
		part     int
	}
	changes turnChanges
}

func (c *client) Steps(ctx context.Context, q protocol.StepsRead) (protocol.SessionSteps, error) {
	var none protocol.SessionSteps
	if !q.Valid() {
		return none, errUnavailable
	}
	id := nativeID(q.SessionID)
	unlock, err := c.sessions.acquire(ctx, id)
	if err != nil {
		return none, err
	}
	defer unlock()
	s, err := c.readState(ctx, id)
	if err != nil {
		return none, err
	}
	c.mu.Lock()
	if c.states[id] != s || s.turnID != q.TurnID {
		c.mu.Unlock()
		return none, errUnavailable
	}
	out := protocol.SessionSteps{Plan: slices.Clone(s.telemetry.plan), SessionID: q.SessionID, TurnID: q.TurnID, Steps: make([]protocol.TurnStep, 0, len(s.telemetry.steps))}
	for _, record := range s.telemetry.steps {
		step := record.TurnStep
		step.SessionID, step.TurnID = q.SessionID, q.TurnID
		step.DurationMS = copyCounter(step.DurationMS)
		out.Steps = append(out.Steps, step)
	}
	c.mu.Unlock()
	out.Steps = stepdetail.Bound(out.Steps)
	return out, nil
}

func copyCounter(v *int64) *int64 {
	if v == nil {
		return nil
	}
	n := *v
	return &n
}

func (c *client) Context(ctx context.Context, q protocol.ContextRead) (protocol.SessionContext, error) {
	var none protocol.SessionContext
	if !q.Valid() {
		return none, errUnavailable
	}
	id := nativeID(q.SessionID)
	unlock, err := c.sessions.acquire(ctx, id)
	if err != nil {
		return none, err
	}
	defer unlock()
	s, err := c.readState(ctx, id)
	if err != nil {
		return none, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	usage := s.telemetry.usage
	if c.states[id] != s || s.turnID == "" || usage.turn != s.turnID {
		return none, errUnavailable
	}
	out := protocol.SessionContext{SessionID: q.SessionID, UsedTokens: copyCounter(usage.Last.TotalTokens), LimitTokens: copyCounter(usage.ModelContextWindow)}
	if !out.Valid() {
		out.LimitTokens = nil
		if !out.Valid() {
			return none, errUnavailable
		}
	}
	return out, nil
}

// Provider-assigned call IDs may contain arbitrary strings. Expose only
// an opaque identifier that remains stable across replay.
func stepKey(id string) string {
	key := sha256.Sum256([]byte(id))
	return hex.EncodeToString(key[:12])
}

const maxSummaryInput = 8 << 10

// Summary deltas can split a path or credential at any byte boundary. Only
// publish after the host completes the item, preferring its final summary.
func (v *turnTelemetry) summaryDelta(ev notification) {
	p := &v.pendingSummary
	if ev.ItemID == "" || p.id != stepKey(ev.ItemID) {
		return
	}
	if ev.SummaryIndex != nil {
		part := *ev.SummaryIndex
		if part != p.part && part != p.part+1 {
			p.id, p.text = "", ""
			return
		}
		if part != p.part {
			p.text += " "
			p.part = part
		}
	}
	if len(p.text)+len(ev.Delta) > maxSummaryInput {
		p.id, p.text = "", ""
		return
	}
	p.text += ev.Delta
}

func publicSummary(parts []string) string {
	n := 0
	for _, part := range parts {
		n += len(part) + 1
		if n > maxSummaryInput {
			return ""
		}
	}
	text := strings.Join(parts, " ")
	if !display.SafeText(text) || strings.Contains(text, "$(") || strings.Contains(text, "```") {
		return ""
	}
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > 4 && strings.HasPrefix(text, "**") && strings.HasSuffix(text, "**") {
		text = strings.TrimSpace(text[2 : len(text)-2])
	}
	if len(text) > protocol.MaxStepSummaryBytes {
		text = text[:protocol.MaxStepSummaryBytes-len("…")]
		for !utf8.ValidString(text) {
			text = text[:len(text)-1]
		}
		text += "…"
	}
	return text
}

func (p project) stepTarget(path string) string {
	name := p.changeName(path)
	if name == "" {
		return ""
	}
	return publicSummary([]string{filepath.Base(name)})
}

// Do not infer actions by parsing shell commands, tool names, or arguments.
func (p project) toolStep(i item) (tool, summary string) {
	switch i.Type {
	case "commandExecution":
		if len(i.CommandActions) == 1 {
			action := i.CommandActions[0]
			switch action.Type {
			case "read":
				return "read", p.stepTarget(action.Path)
			case "listFiles", "search":
				return "search", ""
			}
		}
		return "command", ""
	case "fileChange":
		if len(i.Changes) == 1 {
			x := i.Changes[0]
			summary = p.stepTarget(x.Path)
			if x.Kind.Type == "add" {
				return "write", summary
			}
		}
		return "edit", summary
	case "imageView":
		return "read", ""
	case "webSearch":
		return "web", ""
	case "collabAgentToolCall":
		return "agent", ""
	case "mcpToolCall", "dynamicToolCall", "imageGeneration":
		return "other", ""
	}
	return "", ""
}

func stepStatus(status string, done bool) string {
	switch status {
	case "failed", "completed":
		return status
	case "declined", "interrupted", "cancelled":
		return "cancelled"
	case "inProgress":
		return "running"
	case "":
		if done {
			return "completed"
		}
		return "running"
	}
	return ""
}

func (s *state) observeItem(i item, done bool) {
	if i.ID == "" {
		return
	}
	v := &s.telemetry
	key := stepKey(i.ID)
	step := protocol.TurnStep{StepID: key, Type: "tool", Status: stepStatus(i.Status, done)}
	if step.Status == "" {
		return
	}
	if i.Type == "reasoning" {
		p := &v.pendingSummary
		if !done {
			if p.id != key {
				p.id, p.text, p.part = key, "", 0
			}
			return
		}
		if p.id == key {
			if i.Summary == nil {
				i.Summary = []string{p.text}
			}
			p.id, p.text = "", ""
		}
		step.Type, step.Summary = "summary", publicSummary(i.Summary)
		if step.Summary == "" {
			return
		}
	} else {
		step.Tool, step.Summary = s.project.toolStep(i)
		if step.Tool == "" {
			return
		}
	}
	if i.Type == "commandExecution" {
		step = s.project.commandDetail(step, i)
	}
	if step.Status != "running" && i.DurationMS != nil && *i.DurationMS >= 0 && *i.DurationMS < 1<<53 {
		step.DurationMS = i.DurationMS
	}
	if v.record(observedStep{TurnStep: step, started: i.StartedAtMS}, i.CompletedAtMS) &&
		i.Type == "fileChange" && done && i.Status == "completed" {
		v.changes.applied(s.project, key, i.Changes)
	}
}

func (v *turnTelemetry) record(step observedStep, completed int64) bool {
	idx := slices.IndexFunc(v.steps, func(old observedStep) bool { return old.StepID == step.StepID })
	if idx >= 0 {
		old := v.steps[idx]
		// A resume snapshot can be older than a completion read on the
		// same socket. Terminal states never regress to running.
		if old.Status != "running" {
			return false
		}
		step.Sequence = old.Sequence
		if step.started == 0 {
			step.started = old.started
		}
	} else {
		if len(v.steps) == protocol.MaxTurnSteps {
			v.steps = slices.Delete(v.steps, 0, 1)
		}
		v.sequence++
		step.Sequence = v.sequence
		idx = len(v.steps)
		v.steps = append(v.steps, observedStep{})
	}
	if step.DurationMS == nil && step.Status != "running" && session.ValidMessageTime(step.started) && session.ValidMessageTime(completed) && completed >= step.started {
		elapsed := completed - step.started
		step.DurationMS = &elapsed
	}
	v.steps[idx] = step
	return true
}

// Live turn/completed normally has itemsView=summary, which must not erase
// observed steps. Initial full history also goes through this same mapper.
func (s *state) observeTurn(t turn) {
	v := &s.telemetry
	if t.ItemsView == "full" || t.Status == "inProgress" && !s.replaying {
		v.changes.known = true
	}
	// Anchor the order in full history. Live revisions received in parallel
	// with thread/resume may contain both newer states and newer items.
	var live []observedStep
	if s.replaying && t.ItemsView == "full" {
		live, v.steps, v.sequence = v.steps, nil, 0
	}
	for _, i := range t.Items {
		done := i.CompletedAtMS > 0 || i.Status != "" && i.Status != "inProgress" || t.Status == "completed" && i.Status == ""
		s.observeItem(i, done)
	}
	for _, step := range live {
		v.record(step, 0)
	}
	if s.status == "running" {
		return
	}
	v.pendingSummary.id, v.pendingSummary.text = "", ""
	v.steps = slices.DeleteFunc(v.steps, func(step observedStep) bool {
		// Do not claim that an unreported tool succeeded.
		return step.Status == "running"
	})
}
