package approval

// Ref binds one request across restarts. A reused native request ID is insufficient.
type Ref struct {
	ApprovalID string `json:"approval_id"`
	SessionID  string `json:"session_id"`
	InstanceID string `json:"instance_id"`
	TurnID     string `json:"turn_id"`
	CallID     string `json:"call_id"`
}

func (v Ref) Valid() bool {
	return v.ApprovalID != "" && v.SessionID != "" && v.InstanceID != "" && v.TurnID != "" && v.CallID != ""
}

type Request struct {
	Ref
	Details     *Details `json:"details"`
	ExpiresAtMS int64    `json:"expires_at_ms"`
	HostManaged bool     `json:"host_managed,omitempty"`
}

func (Request) Kind() string { return "approval.request" }

// A zero timestamp is never permission to submit on its own. A live
// host request must also be found by full reference at decision time.
func (v Request) ActiveAt(nowMS int64) bool {
	if v.HostManaged {
		return v.ExpiresAtMS == 0
	}
	return v.ExpiresAtMS > 0 && v.ExpiresAtMS > nowMS
}
func (v Request) Valid() bool {
	if !v.Ref.Valid() || !v.ActiveAt(0) || v.Details == nil {
		return false
	}
	if !v.HostManaged && (v.Details.SessionDirectory != "" || v.Details.Scoped()) {
		return false
	}
	return v.Details.Valid()
}

type Decision struct {
	Ref
	// Parent count relative to the live offer, never a user-supplied path.
	DirectoryLevels uint16 `json:"directory_levels,omitempty"`
	Choice          string `json:"choice"`
}

func (Decision) Kind() string { return "approval.decision" }

func (v Decision) Valid() bool {
	return v.Ref.Valid() && (v.DirectoryLevels == 0 || v.Choice == "directory_session") && (v.Choice == "once" || v.Choice == "deny" || v.Choice == "session" || v.Choice == "directory_session" || v.Choice == "persistent")
}
