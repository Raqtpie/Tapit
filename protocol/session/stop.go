package session

// PreviewStop never returns a transcript or wakes an indexed CLI. Only use it
// after a user asks to stop the running sessions on one particular computer.
type PreviewStop struct {
	SessionID string `json:"session_id"`
}

func (PreviewStop) Kind() string  { return "session.stop.preview" }
func (p PreviewStop) Valid() bool { return p.SessionID != "" && len(p.SessionID) <= 256 }

type StopTarget struct{ Target }

func (StopTarget) Kind() string  { return "session.stop.target" }
func (t StopTarget) Valid() bool { return t.Target.Valid() && t.TurnID != "idle" }
