package cc

import (
	"strings"

	"tapit/protocol/session"
)

// Desktop puts handoff instructions, command echoes and side-session
// notifications into user rows. Keep native row numbers for paging.
func visible(entry session.Entry) (session.Entry, bool) {
	if entry.Role != "user" {
		return entry, true
	}
	text := strings.TrimSpace(entry.Text)
	for _, tag := range []string{"<side-sessions-event", "<local-command-caveat>", "<local-command-stdout>", "<command-name>", "<system-reminder>", "<task-notification>"} {
		if strings.HasPrefix(text, tag) {
			return entry, false
		}
	}
	const handoff = "Background (from the session that started this one):"
	const footer = "\n\nShared notes folder for this group of sessions"
	if strings.HasPrefix(text, handoff) {
		if _, task, ok := strings.Cut(text, "\n\nTask:\n"); ok {
			text, _, _ = strings.Cut(task, footer)
		}
	}
	if strings.HasPrefix(text, "The ") && strings.Contains(text, " plugin sent a message:") {
		text, _, _ = strings.Cut(text, "\n\nThis is how Claude Code surfaces a prompt")
	}
	entry.Text = strings.TrimSpace(text)
	return entry, entry.Text != "" || len(entry.InputImages) > 0
}
