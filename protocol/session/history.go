package session

import "tapit/protocol/textsafe"

// GeneralProject is a host-authorized target for conversations outside named
// projects. An empty or missing project ID never grants creation.
const GeneralProject = "@general"

// Project IDs are opaque host IDs. Folder paths never enter the protocol.
type Project struct {
	StartPermissions []string `json:"start_permissions,omitempty"`
	Origin           string   `json:"origin,omitempty"`
	StartModels      []Model  `json:"start_models,omitempty"`
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	CanCreate        bool     `json:"can_create"`
	CanPrepare       bool     `json:"can_prepare,omitempty"`
}

type Model struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Efforts []string `json:"efforts"`
	// Fast is a catalog option. It does not attest to a billing entitlement.
	Fast bool `json:"fast,omitempty"`
}

// Before is exclusive. Zero starts with the latest visible page.
type History struct {
	// Local pagination identity. Set by the authenticated daemon, never on the wire.
	Reader string `json:"-"`
	// Wake requests one foreground-independent open of an indexed desktop session.
	Wake bool `json:"wake,omitempty"`
	// Set locally from the negotiated telemetry group.
	IncludeTiming        bool   `json:"include_timing,omitempty"`
	IncludeProcess       bool   `json:"-"`
	IncludeSteerPosition bool   `json:"-"`
	IncludeReplies       bool   `json:"-"`
	SessionID            string `json:"session_id"`
	Before               int    `json:"before,omitempty"`
	Limit                int    `json:"limit,omitempty"`
}

func (History) Kind() string { return "session.history" }
func (v History) Valid() bool {
	return v.SessionID != "" && v.Before >= 0 && v.Limit >= 0 && v.Limit <= 50
}

// QuestionReply is transcript content only. It carries no request identity
// and cannot be used to submit, reopen or otherwise act on a question.
type QuestionReply struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

// Process describes public assistant activity only. After is the opaque
// step ID at this position in the timeline, never a tool argument or path.
// Views are distinct from user uploads and final deliverables.
type Process struct {
	Kind     string      `json:"kind"`
	Turn     string      `json:"turn,omitempty"`
	After    string      `json:"after,omitempty"`
	Viewed   int         `json:"viewed,omitempty"`
	Previews []Reference `json:"previews,omitempty"`
}

func (p *Process) Valid(e Entry) bool {
	if p == nil {
		return true
	}
	if e.Role != "assistant" || (p.Turn != "" && !fieldOK(p.Turn, 128)) || (p.After != "" && !fieldOK(p.After, 128)) {
		return false
	}
	if p.Kind != "view" {
		return (p.Kind == "note" || p.Kind == "answer") && p.Viewed == 0 && len(p.Previews) == 0
	}
	if p.Viewed < 1 || p.Viewed > 128 || e.Text != "" || e.Progress != nil || len(e.Files) > p.Viewed || len(e.Outputs) > p.Viewed || len(p.Previews) > len(e.Files) {
		return false
	}
	for _, ref := range p.Previews {
		if !ref.Valid() {
			return false
		}
	}
	return true
}

// SteerPosition only locates a user message among the steps of one turn.
// Through is the last preceding tool sequence, never a history page cursor.
type SteerPosition struct {
	Turn    string `json:"turn"`
	Through int64  `json:"through"`
}

type Entry struct {
	Steer    *SteerPosition `json:"steer,omitempty"`
	ReplyKey string         `json:"reply_key,omitempty"`
	Process  *Process       `json:"process,omitempty"`
	// Outputs are assistant artifacts from completed native tool calls. The
	// daemon exchanges their bytes for scoped file handles before encoding.
	Outputs        []Output        `json:"-"`
	DeliveredFiles []string        `json:"-"` // Completed native file deliveries. Only opaque handles leave the daemon.
	InputImages    []InputImage    `json:"-"` // Local to the adapter and authenticated daemon.
	Files          []Reference     `json:"files,omitempty"`
	Progress       *Progress       `json:"progress,omitempty"`
	Step           int             `json:"step"`
	Role           string          `json:"role"`
	Text           string          `json:"text"`
	Replies        []QuestionReply `json:"replies,omitempty"`
	Model          string          `json:"model,omitempty"`
	Effort         string          `json:"effort,omitempty"`
	Truncated      bool            `json:"truncated,omitempty"`
	// An assistant item known to be progress, even if the next row is
	// user input inserted into this same turn. Absence carries no finality.
	Intermediate bool `json:"intermediate,omitempty"`
	// SentAtMS is a native Unix timestamp. DurationMS is the elapsed time for
	// the full turn and belongs only on the final assistant response.
	SentAtMS   int64 `json:"sent_at_ms,omitempty"`
	DurationMS int64 `json:"duration_ms,omitempty"`
}

// ValidMessageTime excludes zero, accidental Unix seconds, and microseconds.
func ValidMessageTime(ms int64) bool {
	return ms >= 946684800000 && ms < 4102444800000
}

// PrepareTiming omits unavailable timing. The caller owns the returned page.
func (v *Page) PrepareTiming(include bool) {
	for i := range v.Entries {
		e := &v.Entries[i]
		if !include || !ValidMessageTime(e.SentAtMS) {
			e.SentAtMS = 0
		}
		if !include || e.Role != "assistant" || e.DurationMS < 0 || e.DurationMS > 7*24*60*60*1000 {
			e.DurationMS = 0
		}
	}
}

type Page struct {
	SessionID string  `json:"session_id"`
	Entries   []Entry `json:"entries"`
	More      bool    `json:"more"`
}

func (Page) Kind() string { return "session.page" }
func (v Page) Valid() bool {
	if v.SessionID == "" || v.Entries == nil || len(v.Entries) > 50 {
		return false
	}
	last := -1
	for _, e := range v.Entries {
		if s := e.Steer; s != nil && (e.Role != "user" || len(e.Replies) != 0 || !fieldOK(s.Turn, 256) ||
			s.Turn == "idle" || s.Through < 1 || s.Through > 1<<53-1) {
			return false
		}
		if e.ReplyKey != "" && (e.Role != "assistant" || !textsafe.ReplyKey(e.ReplyKey)) {
			return false
		}
		if !e.Process.Valid(e) || (e.Progress != nil && (e.Role != "assistant" || !e.Progress.Valid())) || e.Step <= last || (e.Role != "user" && e.Role != "assistant") {
			return false
		}
		// An image-only message can contain adapter bytes before registration,
		// or opaque references once prepared for the phone.
		if e.Text == "" && len(e.Files) == 0 && len(e.InputImages) == 0 && len(e.Outputs) == 0 && (e.Process == nil || e.Process.Kind != "view") {
			return false
		}
		if len(e.Files) > 128 || len(e.InputImages) != 0 && e.Role != "user" || len(e.Outputs) != 0 && e.Role != "assistant" {
			return false
		}
		for _, image := range e.InputImages {
			if len(image.Data) == 0 {
				return false
			}
		}
		for _, ref := range e.Files {
			if !ref.Valid() || (e.Role == "user") != ref.InputImage() {
				return false
			}
		}
		last = e.Step
		if len(e.Replies) > 0 {
			if e.Role != "user" || len(e.Replies) > 8 || e.Truncated {
				return false
			}
			for _, reply := range e.Replies {
				if reply.Question == "" || reply.Answer == "" {
					return false
				}
			}
		}
	}
	return !v.More || (len(v.Entries) > 0 && v.Entries[0].Step > 0)
}
