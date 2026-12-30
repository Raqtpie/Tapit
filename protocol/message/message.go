package message

import (
	"strings"
	"unicode/utf8"

	"tapit/protocol/attachment"
	"tapit/protocol/textsafe"
)

// Steer adds input to an existing turn. It cannot set a policy, a model,
// grant permission or be retried as a normal send.
type Steer struct {
	Attachments []string `json:"attachments,omitempty"`
	LocalImages []string `json:"-"` // Resolved by the receiving daemon only.
	SessionID   string   `json:"session_id"`
	TurnID      string   `json:"turn_id"`
	Text        string   `json:"text"`
}

func (Steer) Kind() string { return "message.steer" }
func (q Steer) Valid() bool {
	for _, id := range []string{q.SessionID, q.TurnID} {
		if id == "" || len(id) > 256 || !utf8.ValidString(id) || strings.TrimSpace(id) != id || strings.ContainsFunc(id, textsafe.Unsafe) {
			return false
		}
	}
	return attachment.Valid(q.Attachments) && q.TurnID != "idle" && len(q.Text) <= 16384 && strings.TrimSpace(q.Text) != "" && utf8.ValidString(q.Text) && !strings.ContainsFunc(q.Text, textsafe.UnsafeMultiline)
}

type Send struct {
	Attachments []string `json:"attachments,omitempty"`
	LocalImages []string `json:"-"` // Resolved by the receiving daemon only.
	Suggestion  string   `json:"suggestion,omitempty"`
	SessionID   string   `json:"session_id"`
	Text        string   `json:"text"`
	Model       string   `json:"model,omitempty"`
	Effort      string   `json:"effort,omitempty"`
	Fast        *bool    `json:"fast,omitempty"` // One new turn only. nil inherits.
}

func (Send) Kind() string { return "message.send" }

func (v Send) Valid() bool {
	return attachment.Valid(v.Attachments) && (len(v.Attachments) == 0 || v.Suggestion == "") &&
		len(v.Suggestion) <= 256 && !strings.ContainsFunc(v.Suggestion, textsafe.Unsafe) && v.SessionID != "" && v.Text != "" && (v.Fast == nil || strings.TrimSpace(v.Model) != "")
}

type Delta struct {
	ReplyKey               string `json:"reply_key,omitempty"`
	PromptSuggestion       string `json:"prompt_suggestion,omitempty"`
	DesktopApprovalPending bool   `json:"desktop_approval_pending,omitempty"`
	ApprovalExpired        bool   `json:"approval_expired,omitempty"`
	ContinuationBlocked    bool   `json:"continuation_blocked,omitempty"`
	Step                   int    `json:"step"`
	Offset                 int    `json:"offset"`
	Reset                  bool   `json:"reset"`
	State                  string `json:"state,omitempty"`
	SessionID              string `json:"session_id"`
	TurnID                 string `json:"turn_id"`
	Text                   string `json:"text"`
	Final                  bool   `json:"final"`
}

func (Delta) Kind() string { return "message.delta" }

// A host's existing single-line composer hint, never a message or a command.
func ValidPromptSuggestion(s string) bool {
	return len(s) > 0 && len(s) <= 512 && utf8.ValidString(s) && strings.TrimSpace(s) == s &&
		!strings.ContainsFunc(s, textsafe.Unsafe) && !strings.ContainsAny(s, "\u2028\u2029") &&
		!strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "／") && !strings.HasPrefix(s, "!")
}

func (v Delta) CanSuggest() bool {
	return v.Final && v.State == "completed" && v.TurnID != "" && v.TurnID != "idle" &&
		!v.ApprovalExpired && !v.DesktopApprovalPending && !v.ContinuationBlocked
}

func (v Delta) Valid() bool {
	if v.ReplyKey != "" && (v.TurnID == "idle" || !textsafe.ReplyKey(v.ReplyKey)) {
		return false
	}
	if v.PromptSuggestion != "" && (!v.CanSuggest() || !ValidPromptSuggestion(v.PromptSuggestion)) {
		return false
	}
	if v.DesktopApprovalPending && (v.Final || v.State != "running" || v.TurnID == "idle") {
		return false
	}
	if v.ContinuationBlocked && (!v.Final || v.State != "cancelled" || v.TurnID == "idle") {
		return false
	}
	if v.ApprovalExpired && (!v.Final || v.State != "completed" || v.TurnID == "idle") {
		return false
	}
	return v.SessionID != "" && v.TurnID != "" && (v.Text != "" || v.Final || v.State == "running") && v.Offset >= 0 && v.Step >= -1
}
