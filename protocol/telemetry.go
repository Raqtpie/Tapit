package protocol

import (
	"encoding/json"
	"io/fs"
	"strconv"
	"strings"
	"tapit/protocol/session"
)

const (
	MaxTurnSteps        = 96
	MaxStepSummaryBytes = 480
	MaxStepCommandBytes = 1024
	MaxStepOutputBytes  = 4096
	MaxStepDetailBytes  = 24576
	// Sequence numbers and counters reach the mobile UI as JSON numbers.
	maxTelemetryInteger = 1<<53 - 1
)

func validTurn(session, turn string) bool {
	return id(session) && id(turn) && turn != "idle"
}

// StepsRead asks for a fresh snapshot of a single turn, never a cached delta.
type StepsRead struct {
	SessionID string `json:"session_id"`
	TurnID    string `json:"turn_id"`
}

func (StepsRead) Kind() string  { return "session.steps.read" }
func (v StepsRead) Valid() bool { return validTurn(v.SessionID, v.TurnID) }

type SessionSteps struct {
	Plan      []session.PlanItem `json:"plan,omitempty"`
	SessionID string             `json:"session_id"`
	TurnID    string             `json:"turn_id"`
	Steps     []TurnStep         `json:"steps"`
}

func (SessionSteps) Kind() string { return "session.steps" }
func (v SessionSteps) Valid() bool {
	if len(v.Plan) > 0 && !(&session.Progress{Plan: v.Plan}).Valid() {
		return false
	}
	if !validTurn(v.SessionID, v.TurnID) || v.Steps == nil || len(v.Steps) > MaxTurnSteps {
		return false
	}
	seen := make(map[string]bool, len(v.Steps))
	var previous int64
	remaining := MaxStepDetailBytes
	for _, s := range v.Steps {
		if s.SessionID != v.SessionID || s.TurnID != v.TurnID || !s.Valid() || seen[s.StepID] || s.Sequence <= previous {
			return false
		}
		seen[s.StepID] = true
		remaining -= s.DetailBytes()
		if remaining < 0 {
			return false
		}
		previous = s.Sequence
	}
	return true
}

// TurnStep is a revision of a user-visible tool step or a host-provided
// public summary. Never include private reasoning or raw tool inputs.
type TurnStep struct {
	SessionID  string `json:"session_id"`
	TurnID     string `json:"turn_id"`
	StepID     string `json:"step_id"`
	Sequence   int64  `json:"sequence"`
	Type       string `json:"type"`
	Tool       string `json:"tool,omitempty"`
	Summary    string `json:"summary,omitempty"`
	Command    string `json:"command,omitempty"`
	Output     string `json:"output,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
	Status     string `json:"status"`
	DurationMS *int64 `json:"duration_ms,omitempty"`
}

func (TurnStep) Kind() string { return "turn.step" }

// DetailBytes counts the actual additional JSON bytes including keys, commas,
// quotation marks and escaping. Empty optional fields contribute nothing.
func (s TurnStep) DetailBytes() int {
	if s.Command == "" && s.Output == "" && !s.Truncated {
		return 0
	}
	raw, _ := json.Marshal(struct {
		Command   string `json:"command,omitempty"`
		Output    string `json:"output,omitempty"`
		Truncated bool   `json:"truncated,omitempty"`
	}{s.Command, s.Output, s.Truncated})
	// Replace the object's braces with one comma before these fields.
	return len(raw) - 1
}

// StepReadPath separates an optional :start or :start-end line range from a
// relative display path. The result is never a file access authorization.
func StepReadPath(summary string) (string, bool) {
	name, lines, hasLines := strings.Cut(summary, ":")
	if !relativeName(name, MaxStepSummaryBytes) || strings.HasPrefix(name, "~/") {
		return "", false
	}
	if hasLines {
		start, end, span := strings.Cut(lines, "-")
		first, err := strconv.ParseUint(start, 10, 32)
		if err != nil || first == 0 {
			return "", false
		}
		if span {
			last, err := strconv.ParseUint(end, 10, 32)
			if err != nil || last < first {
				return "", false
			}
		}
	}
	return name, true
}

func (s TurnStep) validDetail() bool {
	if s.Command == "" && s.Output == "" {
		return !s.Truncated
	}
	if s.Type != "tool" || len(s.Command) > MaxStepCommandBytes || len(s.Output) > MaxStepOutputBytes ||
		s.Command != "" && (!text(s.Command) || strings.TrimSpace(s.Command) == "") ||
		s.Output != "" && (!text(s.Output) || strings.TrimSpace(s.Output) == "") {
		return false
	}
	switch s.Tool {
	case "command":
		return true
	case "read":
		_, ok := StepReadPath(s.Summary)
		return ok && s.Command == ""
	}
	return false
}

func (s TurnStep) Valid() bool {
	if !validTurn(s.SessionID, s.TurnID) || !id(s.StepID) || s.Sequence < 1 || s.Sequence > maxTelemetryInteger ||
		len(s.Summary) > MaxStepSummaryBytes || !text(s.Summary) || !s.validDetail() ||
		s.DurationMS != nil && (*s.DurationMS < 0 || *s.DurationMS > maxTelemetryInteger) {
		return false
	}
	switch s.Status {
	case "running", "completed", "failed", "cancelled":
	default:
		return false
	}
	switch s.Type {
	case "summary":
		return s.Tool == "" && strings.TrimSpace(s.Summary) != ""
	case "tool":
		switch s.Tool {
		case "read", "write", "edit", "search", "command", "web", "agent", "other":
			return true
		}
	}
	return false
}

// Changes are read-only metadata. An omitted diff is unknown, a pointer to an
// empty string is a reported empty diff. The cursor is opaque to the client.
type ChangesRead struct {
	SessionID string `json:"session_id"`
	Cursor    string `json:"cursor,omitempty"`
	Scope     string `json:"scope,omitempty"`
	TurnID    string `json:"turn_id,omitempty"`
}

func validScope(scope, session, turn string) bool {
	switch scope {
	case "turn":
		return validTurn(session, turn)
	case "", "workspace", "branch":
		return id(session) && turn == ""
	}
	return false
}

func (ChangesRead) Kind() string { return "session.changes.read" }
func (v ChangesRead) Valid() bool {
	return validScope(v.Scope, v.SessionID, v.TurnID) && (v.Cursor == "" || id(v.Cursor))
}

// Matches correlates a validated page with its originating request. A missing
// fork point may narrow a first branch read to the workspace. Subsequent pages
// must keep the actual scope and advance the cursor.
func (v ChangesRead) Matches(r SessionChanges) bool {
	if r.SessionID != v.SessionID || r.TurnID != v.TurnID || r.Next != "" && r.Next == v.Cursor {
		return false
	}
	return r.Scope == v.Scope || r.Scope == "workspace" && (v.Scope == "" || v.Scope == "branch" && v.Cursor == "")
}

type ChangedFile struct {
	Path      string  `json:"path"`
	Kind      string  `json:"kind"`
	Diff      *string `json:"diff,omitempty"`
	Truncated bool    `json:"truncated,omitempty"`
	Add       *int    `json:"add,omitempty"`
	Del       *int    `json:"del,omitempty"`
}
type SessionChanges struct {
	SessionID string        `json:"session_id"`
	Files     []ChangedFile `json:"files"`
	Next      string        `json:"next,omitempty"`
	Scope     string        `json:"scope,omitempty"`
	TurnID    string        `json:"turn_id,omitempty"`
	Branch    string        `json:"branch,omitempty"`
}

func (SessionChanges) Kind() string { return "session.changes" }
func (v SessionChanges) Valid() bool {
	if !validScope(v.Scope, v.SessionID, v.TurnID) || v.Files == nil ||
		v.Branch != "" && !relativeName(v.Branch, 256) ||
		v.Next != "" && (!id(v.Next) || len(v.Files) == 0) {
		return false
	}
	paths := map[string]bool{}
	for _, f := range v.Files {
		if !relativeName(f.Path, 1024) || paths[f.Path] || !validCount(f.Add) || !validCount(f.Del) ||
			f.Diff == nil && f.Truncated || f.Diff != nil && !text(*f.Diff) {
			return false
		}
		paths[f.Path] = true
		switch f.Kind {
		case "add", "update", "delete", "rename":
		default:
			return false
		}
	}
	return true
}

// File names use slash-separated workspace-relative components on every OS.
func relativeName(s string, maxBytes int) bool {
	return label(s, maxBytes) && s != "." && fs.ValidPath(s) && !strings.ContainsAny(s, "\\:")
}

func validCount(n *int) bool {
	return n == nil || *n >= 0 && int64(*n) <= maxTelemetryInteger
}

type ContextRead struct {
	SessionID string `json:"session_id"`
}

func (ContextRead) Kind() string  { return "session.context.read" }
func (v ContextRead) Valid() bool { return id(v.SessionID) }

// Token counters are host observations. Do not send a fabricated zero when
// the host does not report a measurement.
type SessionContext struct {
	SessionID   string `json:"session_id"`
	UsedTokens  *int64 `json:"used_tokens"`
	LimitTokens *int64 `json:"limit_tokens,omitempty"`
}

func (SessionContext) Kind() string { return "session.context" }
func (v SessionContext) Valid() bool {
	return id(v.SessionID) && v.UsedTokens != nil && *v.UsedTokens >= 0 && *v.UsedTokens <= maxTelemetryInteger &&
		(v.LimitTokens == nil || *v.LimitTokens > 0 && *v.LimitTokens <= maxTelemetryInteger)
}
