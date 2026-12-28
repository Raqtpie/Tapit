// Package permission describes a thread's active policy separately from one-off approvals.
package permission

type Read struct {
	IncludeOrigin   bool   `json:"include_origin,omitempty"`
	IncludePlanExit bool   `json:"include_plan_exit,omitempty"`
	SessionID       string `json:"session_id"`
	Reader          string `json:"-"` // Authenticated device, supplied by the daemon.
}

func (Read) Kind() string  { return "permission.read" }
func (v Read) Valid() bool { return v.SessionID != "" && len(v.SessionID) <= 256 }

type Set struct {
	IncludeOrigin   bool   `json:"include_origin,omitempty"`
	ResetToDefault  bool   `json:"reset_to_default,omitempty"`
	IncludePlanExit bool   `json:"include_plan_exit,omitempty"`
	PlanExit        string `json:"plan_exit,omitempty"`
	SessionID       string `json:"session_id"`
	Mode            string `json:"mode"`
	Revision        string `json:"revision"`
	Reader          string `json:"-"` // Authenticated device, supplied by the daemon.
}

func (Set) Kind() string { return "permission.set" }
func (v Set) Valid() bool {
	if v.IncludePlanExit && (v.IncludeOrigin || v.ResetToDefault) {
		return false
	}
	// Exit is a decision about the current plan. It never selects a
	// replacement permission mode on the client's behalf.
	switch v.PlanExit {
	case "":
	case "request", "confirm", "cancel":
		if !v.IncludePlanExit || v.Mode != "plan" {
			return false
		}
	default:
		return false
	}
	return (!v.ResetToDefault || v.IncludeOrigin) && Read{SessionID: v.SessionID}.Valid() && validMode(v.Mode) && v.Mode != "custom" && v.Revision != "" && len(v.Revision) <= 160
}

type Snapshot struct {
	Origin      string   `json:"origin,omitempty"`
	DefaultMode string   `json:"default_mode,omitempty"`
	PlanExit    string   `json:"plan_exit,omitempty"`
	SessionID   string   `json:"session_id"`
	Mode        string   `json:"mode"`
	Sandbox     string   `json:"sandbox,omitempty"`
	Profile     string   `json:"profile,omitempty"`
	Revision    string   `json:"revision"`
	Choices     []string `json:"choices"`
}

func (Snapshot) Kind() string { return "permission.snapshot" }
func validMode(m string) bool {
	switch m {
	case "on-request", "approve-for-me", "full-access", "custom", "default", "acceptEdits", "plan", "auto", "dontAsk", "bypassPermissions", "review", "turbo":
		return true
	}
	return false
}
func (v Snapshot) Valid() bool {
	if !(Read{SessionID: v.SessionID}).Valid() || !validMode(v.Mode) || v.Revision == "" || len(v.Revision) > 160 || v.Choices == nil || len(v.Choices) > 12 {
		return false
	}
	switch v.PlanExit {
	case "":
	case "request", "waiting", "confirm", "desktop":
		if v.Mode != "plan" || v.Origin != "" || v.Sandbox != "" {
			return false
		}
	default:
		return false
	}
	switch v.Origin {
	case "":
		if v.DefaultMode != "" {
			return false
		}
	case "conversation":
		if v.DefaultMode != "" && !validMode(v.DefaultMode) {
			return false
		}
	case "project", "global":
		if v.DefaultMode != v.Mode {
			return false
		}
	default:
		return false
	}
	if len(v.Profile) > 64 || v.Profile != "" && v.Mode != "custom" {
		return false
	}
	switch v.Sandbox {
	case "", "readOnly", "workspaceWrite", "dangerFullAccess", "other":
	default:
		return false
	}
	seen := map[string]bool{}
	for _, m := range v.Choices {
		if m == "custom" || !validMode(m) || seen[m] {
			return false
		}
		seen[m] = true
	}
	return true
}
