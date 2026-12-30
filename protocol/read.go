package protocol

import (
	"strings"
	"unicode/utf8"

	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/permission"
	"tapit/protocol/question"
	"tapit/protocol/session"
)

// MaxFollowFrames includes the first reply. The last frame must clear More.
const MaxFollowFrames = 24

// The pull cursor counts Unicode code points. Rendering choices are fixed by
// the connection offer, not supplied by individual reads.
type SessionRead struct {
	SessionID string `json:"session_id"`
	TurnID    string `json:"turn_id,omitempty"`
	Step      int    `json:"step"`
	Offset    int    `json:"offset"`
	Follow    bool   `json:"follow,omitempty"`
}

func (SessionRead) Kind() string { return "session.read" }
func (v SessionRead) Valid() bool {
	return id(v.SessionID) && (v.TurnID == "" || id(v.TurnID)) && v.Step >= -1 && v.Offset >= 0 &&
		(!v.Follow || v.TurnID != "" && v.TurnID != "idle")
}

func (v SessionRead) HostRequest(o Offer) (session.Read, bool) {
	if !v.Valid() || !o.Valid() || !o.Has("controls", "session.read") ||
		v.Follow && (!o.Has("controls", "session.stream") || !o.Has("controls", "agent.route")) {
		return session.Read{}, false
	}
	details := o.Has("approvals", "details")
	lifetime := o.Has("approvals", "host-lifetime")
	resume := o.Has("recovery", "session.continue")
	return session.Read{
		SessionID: v.SessionID, TurnID: v.TurnID, Step: v.Step, Offset: v.Offset, Follow: v.Follow,
		IncludeReplyKey:          o.Has("telemetry", "reply-key"),
		IncludePromptSuggestion:  o.Has("controls", "agent.route") && o.Has("telemetry", "prompt-suggestion"),
		IncludeQuestion:          o.Has("controls", "question.answer"),
		IncludeDesktopApproval:   o.Has("approvals", "desktop-prompt"),
		IncludeApprovalDetails:   details,
		IncludeHostLifetime:      lifetime,
		IncludeApprovalScopes:    details && lifetime && o.Has("approvals", "scopes"),
		IncludeApprovalExpiry:    resume && o.Has("recovery", "approval.expiry"),
		IncludeContinuationState: resume && o.Has("recovery", "session.continuation-state"),
		IncludeSessionChoice:     details && o.Has("approvals", "session-choice"),
		IncludeChanges:           details && o.Has("approvals", "changes"),
		IncludeCommandFile:       details && o.Has("approvals", "command-file"),
		IncludeNetwork:           details && o.Has("approvals", "network"),
	}, true
}

type ReadResult struct {
	More     bool              `json:"more,omitempty"`
	Delta    *message.Delta    `json:"delta,omitempty"`
	Question *question.Request `json:"question,omitempty"`
	Approval *ApprovalRequest  `json:"approval,omitempty"`
}

func (ReadResult) Kind() string { return "session.read.result" }
func (r ReadResult) Valid() bool {
	if r.More && (r.Delta == nil || !canFollow(*r.Delta)) {
		return false
	}
	switch {
	case r.Delta != nil:
		return r.Approval == nil && r.Question == nil && r.Delta.Valid()
	case r.Question != nil:
		return r.Approval == nil && r.Question.Valid()
	default:
		return r.Approval != nil && r.Approval.Valid()
	}
}

func canFollow(d message.Delta) bool {
	return !d.Final && d.State == "running" && !d.DesktopApprovalPending && d.TurnID != "idle" &&
		id(d.SessionID) && id(d.TurnID) && utf8.ValidString(d.Text) && d.Valid()
}

func matchesCursor(q session.Read, d message.Delta) bool {
	from := q.Offset
	if d.Reset {
		from = 0
	} else if d.TurnID != q.TurnID {
		return false
	}
	return d.SessionID == q.SessionID && d.Offset-from == utf8.RuneCountInString(d.Text)
}

// FollowCursor accepts the actual host step, including a same-turn revision
// reset. A heartbeat advances by zero code points. A new turn needs a new read.
func FollowCursor(q session.Read, d message.Delta) (session.Read, bool) {
	if !q.Follow || !q.Valid() || !canFollow(d) || q.TurnID != d.TurnID || !matchesCursor(q, d) {
		return session.Read{}, false
	}
	q.Step, q.Offset = d.Step, d.Offset
	return q, true
}
func (r ReadResult) SessionID() string {
	switch {
	case r.Delta != nil:
		return r.Delta.SessionID
	case r.Question != nil:
		return r.Question.SessionID
	case r.Approval != nil:
		return r.Approval.SessionID
	}
	return ""
}

// HostReadResult accepts a single result for the requested conversation.
func HostReadResult(sessionID string, p Payload) (ReadResult, bool) {
	var out ReadResult
	if !present(p) || !p.Valid() {
		return out, false
	}
	switch v := p.(type) {
	case *message.Delta:
		out.Delta = v
	case message.Delta:
		out.Delta = &v
	case *question.Request:
		out.Question = v
	case question.Request:
		out.Question = &v
	case *approval.Request:
		return HostReadResult(sessionID, *v)
	case approval.Request:
		card, ok := HostApproval(v)
		if !ok {
			return out, false
		}
		out.Approval = &card
	}
	if !out.Valid() || sessionID != out.SessionID() {
		return ReadResult{}, false
	}
	return out, true
}

// A catalog query may enumerate model choices, while preparing a draft can
// wake a host. Negotiation alone must never trigger these actions.
type SessionList struct {
	Agent   string `json:"agent"`
	Project string `json:"project,omitempty"`
	Offset  int    `json:"offset,omitempty"`
	Intent  string `json:"intent,omitempty"`
}

func (SessionList) Kind() string { return "session.list" }
func (v SessionList) Valid() bool {
	if !id(v.Agent) || v.Offset < 0 {
		return false
	}
	switch v.Intent {
	case "", "start-options":
		return true
	case "prepare-start":
		return v.Offset == 0 && strings.TrimSpace(v.Project) != ""
	}
	return false
}

type SessionHistory struct {
	SessionID string `json:"session_id"`
	Before    int    `json:"before,omitempty"`
	Limit     int    `json:"limit,omitempty"`
	Wake      bool   `json:"wake,omitempty"`
}

func (SessionHistory) Kind() string { return "session.history" }
func (v SessionHistory) Valid() bool {
	return id(v.SessionID) && v.Before >= 0 && v.Limit >= 0 && v.Limit <= 50
}

type PermissionRead struct {
	SessionID string `json:"session_id"`
}

func (PermissionRead) Kind() string  { return "permission.read" }
func (v PermissionRead) Valid() bool { return label(v.SessionID, 256) }

type PermissionSet struct {
	SessionID      string `json:"session_id"`
	Mode           string `json:"mode"`
	Revision       string `json:"revision"`
	PlanExit       string `json:"plan_exit,omitempty"`
	ResetToDefault bool   `json:"reset_to_default,omitempty"`
}

func (PermissionSet) Kind() string { return "permission.set" }
func (v PermissionSet) Valid() bool {
	if !label(v.SessionID, 256) || !label(v.Revision, 160) || !id(v.Mode) {
		return false
	}
	switch v.PlanExit {
	case "":
		return true
	case "request", "confirm", "cancel":
		return !v.ResetToDefault
	}
	return false
}

func (v SessionList) HostRequest(o Offer) (session.List, bool) {
	q := session.List{Agent: v.Agent, Project: v.Project, Offset: v.Offset, PrepareStart: v.Intent == "prepare-start",
		IncludeDeletePending: v.Agent == "cc" && o.Has("recovery", "session.delete-pending") && o.Has("controls", "agent.route"),
		IncludeActivity:      o.Has("telemetry", "activity"), IncludeOrigins: o.Has("controls", "session.origins"),
		IncludeStartDefault:  v.Offset == 0 && o.Has("controls", "message.start-default"),
		IncludeStartModels:   v.Intent != "" && o.Has("controls", "message.start-options"),
		IncludeStartRecovery: v.Offset == 0 && o.Has("recovery", "session.prepare-start")}
	return q, v.Valid() && o.Valid() && o.Has("controls", "session.list") && q.Valid() && (v.Intent == "" || q.IncludeStartModels)
}

func (v PermissionSet) HostRequest(o Offer) (permission.Set, bool) {
	q := permission.Set{SessionID: v.SessionID, Mode: v.Mode, Revision: v.Revision, ResetToDefault: v.ResetToDefault, PlanExit: v.PlanExit,
		IncludeOrigin: o.Has("controls", "permission.origin"), IncludePlanExit: o.Has("controls", "permission.plan-exit")}
	return q, v.Valid() && o.Valid() && o.Has("controls", "permission.set") && q.Valid()
}
