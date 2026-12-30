package session

// Read uses a pull cursor measured in Unicode code points within one reply.
type Read struct {
	IncludeReplyKey bool `json:"-"`
	// Follow belongs to the authenticated link, never to an agent RPC.
	Follow                   bool   `json:"-"`
	IncludePromptSuggestion  bool   `json:"include_prompt_suggestion,omitempty"`
	IncludeDesktopApproval   bool   `json:"include_desktop_approval,omitempty"`
	IncludeApprovalScopes    bool   `json:"include_approval_scopes,omitempty"`
	IncludeApprovalExpiry    bool   `json:"include_approval_expiry,omitempty"`
	IncludeContinuationState bool   `json:"include_continuation_state,omitempty"`
	IncludeCommandFile       bool   `json:"include_command_file,omitempty"`
	IncludeNetwork           bool   `json:"include_network,omitempty"`
	IncludeSessionChoice     bool   `json:"include_session_choice,omitempty"`
	IncludeHostLifetime      bool   `json:"include_host_lifetime,omitempty"`
	IncludeChanges           bool   `json:"include_changes,omitempty"`
	IncludeApprovalDetails   bool   `json:"include_approval_details,omitempty"`
	IncludeQuestion          bool   `json:"include_question,omitempty"`
	SessionID                string `json:"session_id"`
	TurnID                   string `json:"turn_id,omitempty"`
	Step                     int    `json:"step"`
	Offset                   int    `json:"offset"`
}

func (Read) Kind() string { return "session.read" }

func (v Read) Valid() bool {
	return v.SessionID != "" && v.Offset >= 0 && v.Step >= -1 && (!v.Follow || v.TurnID != "" && v.TurnID != "idle")
}

type Result struct {
	Accepted bool   `json:"accepted"`
	Code     string `json:"code"`
}

func (Result) Kind() string { return "session.result" }

func (v Result) Valid() bool { return v.Code != "" }
