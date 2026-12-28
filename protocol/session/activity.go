package session

// Activity is a navigation hint only. No approval or command can be built
// from it. In particular, pending can require action on the desktop.
type Activity string

const (
	Unknown   Activity = "unknown"
	Idle      Activity = "idle"
	Running   Activity = "running"
	Pending   Activity = "pending"
	Cancelled Activity = "cancelled"
	Failed    Activity = "failed"
)

func (a Activity) known() bool {
	switch a {
	case Idle, Running, Pending, Cancelled, Failed:
		return true
	}
	return false
}

// Summary covers the returned page, never the entire computer implicitly.
// Incomplete includes both missing pages and rows with unobservable state.
type Summary struct {
	AsOfMS     int64 `json:"as_of_ms"`
	Running    int   `json:"running"`
	Pending    int   `json:"pending"`
	Unknown    int   `json:"unknown"`
	Incomplete bool  `json:"incomplete"`
}

// PrepareActivity counts only reported activity. Missing state is unknown.
func (s *Snapshot) PrepareActivity(q List, nowMS int64) {
	s.Summary = nil
	if !q.IncludeActivity {
		for i := range s.Sessions {
			s.Sessions[i].Activity = ""
		}
		return
	}
	a := &Summary{AsOfMS: nowMS, Incomplete: s.More || q.Offset > 0}
	for i := range s.Sessions {
		v := &s.Sessions[i]
		if !v.Activity.known() {
			v.Activity = Unknown
		}
		a.count(v.Activity)
	}
	s.Summary = a
}

func (a *Summary) count(status Activity) {
	switch status {
	case Running:
		a.Running++
	case Pending:
		a.Pending++
	case Unknown:
		a.Unknown++
		a.Incomplete = true
	}
}
