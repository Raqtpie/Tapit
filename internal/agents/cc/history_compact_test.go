package cc

import (
	"strings"
	"tapit/protocol/session"
	"testing"
)

func TestCompactContinuationVisibility(t *testing.T) {
	const intro = "This session is being continued from a previous conversation that ran out of context. The summary below covers the earlier portion of the conversation."
	const text = intro + "\n\n<system-reminder>\n<tools-used-before-summary>Bash, Read</tools-used-before-summary>\n</system-reminder>\nSummary:\n1. Earlier task"
	for _, body := range []string{text, strings.ReplaceAll(text, "\n", "\r\n"), intro + "\nSummary:\nNotes\nIf you need specific details from before compaction, read the transcript"} {
		if _, ok := visible(session.Entry{Role: "user", Text: body, Truncated: true}); ok {
			t.Fatal("exposed native handoff")
		}
		if _, ok := visible(session.Entry{Role: "assistant", Text: body}); !ok {
			t.Fatal("hid explanation")
		}
	}
	for _, body := range []string{intro, intro + "\nSummary:\nreal question", "Explain this:\n" + text, intro + "\n<system-reminder>note</system-reminder>\nSummary:\nuser"} {
		if _, ok := visible(session.Entry{Role: "user", Text: body}); !ok {
			t.Fatal("hid user message")
		}
	}
}
