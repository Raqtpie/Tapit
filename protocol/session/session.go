// Package session contains project and conversation operations.
package session

import (
	"slices"
	"strings"
	"time"

	"tapit/protocol/attachment"
)

type List struct {
	IncludeDeletePending bool `json:"include_delete_pending,omitempty"`
	// IncludeStartRecovery is read-only. PrepareStart is a separate, explicit
	// request to make a Desktop draft ready. It never carries a prompt.
	IncludeStartRecovery bool   `json:"include_start_recovery,omitempty"`
	PrepareStart         bool   `json:"prepare_start,omitempty"`
	IncludeStartDefault  bool   `json:"include_start_default,omitempty"`
	IncludeOrigins       bool   `json:"include_origins,omitempty"`
	IncludeStartModels   bool   `json:"include_start_models,omitempty"`
	IncludeActivity      bool   `json:"include_activity,omitempty"`
	Offset               int    `json:"offset,omitempty"`
	Agent                string `json:"agent"`
	Project              string `json:"project,omitempty"`
}

func (List) Kind() string { return "session.list" }

func (v List) Valid() bool {
	if v.Agent == "" || v.Offset < 0 {
		return false
	}
	return !v.PrepareStart || (v.IncludeStartRecovery && v.IncludeStartModels && v.Offset == 0 &&
		strings.TrimSpace(v.Project) != "")
}

// DeletePending is only a routing hint for a Desktop request without a
// final receipt. Source is omitted if the caller is outside this catalog.
type DeletePending struct {
	Source string `json:"source,omitempty"`
}

type Info struct {
	DeletePending *DeletePending `json:"delete_pending,omitempty"`
	CanRename     bool           `json:"can_rename,omitempty"`
	CanArchive    bool           `json:"can_archive,omitempty"`
	CanDelete     bool           `json:"can_delete,omitempty"`
	Activity      Activity       `json:"activity,omitempty"`
	Steps         int            `json:"steps,omitempty"`
	Created       bool           `json:"created,omitempty"`
	ID            string         `json:"id"`
	Project       string         `json:"project"`
	Title         string         `json:"title"`
	Model         string         `json:"model,omitempty"`
	Effort        string         `json:"effort,omitempty"`
}

type Snapshot struct {
	StartDefault *StartDefault `json:"start_default,omitempty"`
	Summary      *Summary      `json:"summary,omitempty"`
	Projects     []Project     `json:"projects,omitempty"`
	Models       []Model       `json:"models,omitempty"`
	More         bool          `json:"more,omitempty"`
	Agent        string        `json:"agent"`
	Sessions     []Info        `json:"sessions"`
}

// StartDefault is a hint for a new draft only. Older strict decoders must
// never receive it unless the phone explicitly requested the field.
type StartDefault struct {
	Model  string `json:"model"`
	Effort string `json:"effort,omitempty"`
}

func (d StartDefault) valid(models []Model, projects []Project) bool {
	if d.Model == "" || !slices.ContainsFunc(projects, func(p Project) bool { return p.CanCreate && p.ID != "" }) {
		return false
	}
	found := false
	for _, m := range models {
		if m.ID != d.Model {
			continue
		}
		if found || (d.Effort == "" && len(m.Efforts) != 0) || (d.Effort != "" && !slices.Contains(m.Efforts, d.Effort)) {
			return false
		}
		found = true
	}
	return found
}

func (Snapshot) Kind() string { return "session.snapshot" }

func (v Snapshot) Valid() bool {
	if v.Agent == "" || v.Sessions == nil {
		return false
	}
	if v.StartDefault != nil && !v.StartDefault.valid(v.Models, v.Projects) {
		return false
	}
	for _, p := range v.Projects {
		for i, mode := range p.StartPermissions {
			if !validStartMode(v.Agent, mode) || slices.Contains(p.StartPermissions[:i], mode) {
				return false
			}
		}
	}
	var expected Summary
	for _, s := range v.Sessions {
		if p := s.DeletePending; p != nil && (v.Agent != "cc" || s.CanArchive || s.CanDelete || s.CanRename ||
			p.Source == s.ID || p.Source != "" && !validTarget(p.Source)) {
			return false
		}
		if s.ID == "" || s.Activity != "" && s.Activity != Unknown && !s.Activity.known() {
			return false
		}
		if v.Summary != nil {
			if s.Activity == "" {
				return false
			}
			expected.count(s.Activity)
		}
	}
	if a := v.Summary; a != nil {
		return a.AsOfMS > 0 && a.Pending == expected.Pending && a.Running == expected.Running &&
			a.Unknown == expected.Unknown && (a.Incomplete || !v.More && !expected.Incomplete)
	}
	return true
}

type Start struct {
	Worktree    *Worktree `json:"worktree,omitempty"`
	Attachments []string  `json:"attachments,omitempty"`
	LocalImages []string  `json:"-"` // Resolved by the receiving daemon only.
	Permission  string    `json:"permission,omitempty"`
	Text        string    `json:"text"`
	Model       string    `json:"model,omitempty"`
	Effort      string    `json:"effort,omitempty"`
	Fast        *bool     `json:"fast,omitempty"` // Initial session setting. nil inherits.
	Agent       string    `json:"agent"`
	Project     string    `json:"project"`
}

// FirstTitle is the initial display title until the host supplies a title.
// Whitespace is collapsed before truncating so the result stays on one line.
func FirstTitle(text string) string {
	text = attachment.TitleText(text)
	s := []rune(strings.Join(strings.Fields(text), " "))
	if len(s) > 22 {
		return string(s[:22]) + "…"
	}
	return string(s)
}

// HostBudget includes receipt delivery. Keep the phone's deadline outside
// this window. AGY Link allows 50s for start, 65s with preset, and 95s for
// provisioning a project environment and checking its worktree.
func (v Start) HostBudget() time.Duration {
	switch {
	case v.Agent == "agy" && v.Worktree != nil:
		return 100 * time.Second
	case v.Agent == "agy" && v.Permission != "":
		return 70 * time.Second
	case v.Agent == "agy" || v.Worktree != nil:
		return 55 * time.Second
	default:
		return 33 * time.Second
	}
}

func (Start) Kind() string { return "session.start" }

func (v Start) Valid() bool {
	return (v.Worktree == nil || (WorkspaceRead{v.Agent, v.Project}).Valid() && v.Worktree.Valid()) &&
		attachment.Valid(v.Attachments) && (v.Permission == "" || validStartMode(v.Agent, v.Permission)) &&
		(v.Fast == nil || strings.TrimSpace(v.Model) != "") &&
		v.Agent != "" && strings.TrimSpace(v.Project) != "" && strings.TrimSpace(v.Text) != "" && len(v.Text) <= 16384
}

type Target struct {
	SessionID string `json:"session_id"`
	TurnID    string `json:"turn_id"`
}

func (v Target) Valid() bool { return v.SessionID != "" && v.TurnID != "" }

type Stop struct {
	Target
	FromList bool `json:"from_list,omitempty"`
	All      bool `json:"all,omitempty"`
}

func (v Stop) Valid() bool { return v.Target.Valid() && v.TurnID != "idle" && !(v.All && v.FromList) }
func (Stop) Kind() string  { return "session.stop" }

// Continue targets the last interrupted turn. It cannot convey tool approval.
type Continue struct{ Target }

func (Continue) Kind() string { return "session.continue" }
