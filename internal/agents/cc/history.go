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
	if compactContinuation(text) {
		return session.Entry{}, false
	}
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

// The Desktop transcript view represents its own compaction handoff as a
// user message. Match the complete envelope, including the native reminder,
// even when the summary itself was truncated for the history page.
func compactContinuation(text string) bool {
	const intro = "This session is being continued from a previous conversation that ran out of context. The summary below covers the earlier portion of the conversation."
	rest, ok := strings.CutPrefix(text, intro)
	if !ok || !strings.HasPrefix(rest, "\n") && !strings.HasPrefix(rest, "\r\n") {
		return false
	}
	rest = strings.TrimSpace(rest)
	if strings.HasPrefix(rest, "Summary:") {
		return strings.Contains(rest, "If you need specific details from before compaction") &&
			strings.Contains(rest, "transcript")
	}
	rest, ok = strings.CutPrefix(rest, "<system-reminder>")
	if !ok || !strings.HasPrefix(strings.TrimSpace(rest), "<tools-used-before-summary>") {
		return false
	}
	_, rest, ok = strings.Cut(rest, "</tools-used-before-summary>")
	if !ok {
		return false
	}
	rest, ok = strings.CutPrefix(strings.TrimSpace(rest), "</system-reminder>")
	return ok && strings.HasPrefix(strings.TrimSpace(rest), "Summary:")
}
