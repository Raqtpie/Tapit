//go:build darwin && cc_offline

package cc

import (
	"strings"
	"testing"

	"tapit/protocol"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

// The real engine has completed the tool. Only inspect what a phone reader
// would receive. Never use the filesystem or a second command as a source.
func checkOfflineStep(t *testing.T, b *bridge, read session.Read, tool, label, body string) {
	t.Helper()
	v, err := b.Read(t.Context(), read)
	d, ok := v.(message.Delta)
	if err != nil || !ok || !d.Final {
		t.Fatal("no completed tool turn", err)
	}
	page, err := b.Steps(t.Context(), protocol.StepsRead{SessionID: read.SessionID, TurnID: d.TurnID})
	if err != nil || !page.Valid() || len(page.Steps) != 1 {
		t.Fatal("missing native tool observation", err)
	}
	s := page.Steps[0]
	if s.Tool != tool || s.Status != "completed" || s.Truncated || strings.TrimSpace(s.Output) != body ||
		tool == "command" && s.Command != label || tool == "read" && (s.Command != "" || s.Summary != label) {
		t.Fatalf("incorrect %s result: summary=%q, command bytes=%d, output bytes=%d", tool, s.Summary, len(s.Command), len(s.Output))
	}
	t.Logf("verified %s %s with %d bytes of host output", tool, label, len(s.Output))
}
