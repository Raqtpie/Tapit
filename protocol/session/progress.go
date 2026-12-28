package session

import (
	"strings"
	"unicode/utf8"

	"tapit/protocol/textsafe"
)

// Progress contains user-visible information for one assistant response.
// ReplyTo binds text suggestions to the single host event that offered them.
// They never represent a permission decision or a required user input.
type Progress struct {
	Tasks   []SuggestedTask `json:"tasks,omitempty"`
	Plan    []PlanItem      `json:"plan,omitempty"`
	Recap   string          `json:"recap,omitempty"`
	Ask     string          `json:"ask,omitempty"`
	Replies []string        `json:"replies,omitempty"`
	ReplyTo string          `json:"reply_to,omitempty"`
}
type PlanItem struct {
	Text  string `json:"text"`
	State string `json:"state"`
}

func displayText(value string, max int) bool {
	return len(value) <= max && strings.TrimSpace(value) != "" && utf8.ValidString(value) && !strings.ContainsFunc(value, textsafe.UnsafeMultiline)
}
func (v *Progress) Valid() bool {
	if v == nil {
		return true
	}
	if len(v.Plan) > 24 || len(v.Replies) > 6 || (len(v.Replies) > 0) != (v.ReplyTo != "") || (v.Recap != "" && !displayText(v.Recap, 1600)) || (v.Ask != "" && !displayText(v.Ask, 1000)) {
		return false
	}
	if v.ReplyTo != "" && (!displayText(v.ReplyTo, 256) || strings.ContainsFunc(v.ReplyTo, textsafe.Unsafe)) {
		return false
	}
	for _, item := range v.Plan {
		if !displayText(item.Text, 720) || (item.State != "completed" && item.State != "in_progress" && item.State != "pending") {
			return false
		}
	}
	seen := map[string]bool{}
	for _, label := range v.Replies {
		if !displayText(label, 240) || strings.ContainsFunc(label, textsafe.Unsafe) || seen[label] || strings.TrimSpace(label) != label || strings.HasPrefix(label, "/") {
			return false
		}
		seen[label] = true
	}
	if len(v.Tasks) > MaxSuggestedTasks {
		return false
	}
	for i, task := range v.Tasks {
		if !task.Valid() {
			return false
		}
		for _, prior := range v.Tasks[:i] {
			if prior.ID == task.ID {
				return false
			}
		}
	}
	return len(v.Tasks) > 0 || len(v.Plan) > 0 || v.Recap != "" || v.Ask != "" || len(v.Replies) > 0
}
