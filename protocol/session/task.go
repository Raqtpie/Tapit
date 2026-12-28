package session

import (
	"slices"
	"strings"
)

const MaxSuggestedTasks = 8

// SuggestedTask describes a host suggestion. Prompt is its display summary,
// never an executable command. Absent actions make the card read-only.
type SuggestedTask struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Prompt  string   `json:"prompt"`
	Actions []string `json:"actions,omitempty"`
}

func taskField(s string, limit int) bool {
	return fieldOK(s, limit) && !strings.ContainsAny(s, "\u2028\u2029")
}

func taskAction(action string) bool {
	return action == "here" || action == "start" || action == "dismiss"
}

func (v SuggestedTask) Valid() bool {
	if !taskField(v.ID, 256) || !taskField(v.Title, 512) || !displayText(v.Prompt, 16<<10) || len(v.Actions) > 3 {
		return false
	}
	for i, action := range v.Actions {
		if !taskAction(action) || slices.Contains(v.Actions[:i], action) {
			return false
		}
	}
	return true
}

// Task names the original host event, not text from the phone. The host
// must recheck this action against that event before proceeding.
type Task struct {
	SessionID string `json:"session_id"`
	ID        string `json:"id"`
	Action    string `json:"action"`
}

func (Task) Kind() string { return "session.task" }
func (v Task) Valid() bool {
	return taskField(v.SessionID, 256) && taskField(v.ID, 256) && taskAction(v.Action)
}
