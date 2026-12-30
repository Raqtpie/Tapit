//go:build darwin && cc_offline

package cc

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"tapit/protocol/message"
	"tapit/protocol/session"
)

// Compare the SDK's output to the real Mod's receipts. Only the isolated
// test host owns the SDK stream. Neither Tapit nor the Mod requests a guess.
func TestOfflineClaudePromptDiagnostics(t *testing.T) {
	for _, name := range []string{"SDKDisabled", "SDKEnabled"} {
		t.Run(name, func(t *testing.T) {
			p := &offlinePromptProbe{enabled: name == "SDKEnabled"}
			runOfflineClaude(t, desktopTrial{parent: "claude-sonnet-4-6", ask: true, prompt: p})
		})
	}
}

type offlinePromptProbe struct {
	enabled     bool
	turns       atomic.Int32
	extra       atomic.Int32
	suggestions atomic.Int32
	matched     atomic.Int32
}

const offlineSuggestion = "run the tests"

func (p *offlinePromptProbe) answer(rows []offlineMessage) string {
	if len(rows) > 0 && bytes.Contains(rows[len(rows)-1].Content, []byte("Offline fixture")) {
		return "Ready"
	}
	p.extra.Add(1)
	return offlineSuggestion
}

func (p *offlinePromptProbe) observe(out io.Reader, sid string) {
	stream := json.NewDecoder(out)
	for {
		var event struct {
			Type, UUID, Suggestion string
			SessionID              string `json:"session_id"`
		}
		if stream.Decode(&event) != nil {
			return
		}
		switch event.Type {
		case "result":
			if event.SessionID == sid {
				p.turns.Add(1)
			}
		case "prompt_suggestion":
			if event.SessionID == sid && event.UUID != "" && event.Suggestion == offlineSuggestion {
				p.matched.Add(1)
			}
			p.suggestions.Add(1)
		}
	}
}

func (p *offlinePromptProbe) run(t *testing.T, ctx context.Context, b *bridge, home string, read session.Read,
	send func(*fixtureObject), wait func(string, func() bool)) {
	wait("prompt diagnostics after binding", func() bool {
		report := CreationStatus(ctx, home)
		return report != nil && report.PromptSuggestions != nil && report.PromptSuggestions.Reporting == 1
	})
	read.IncludePromptSuggestion = true
	var previous string
	for turn := int32(1); turn <= 4; turn++ {
		if turn > 1 {
			send(nil)
		}
		wait("SDK result", func() bool { return p.turns.Load() >= turn })
		// Give both groups the same time for optional post-result events.
		time.Sleep(1200 * time.Millisecond)
		v, err := b.Read(ctx, read)
		d, ok := v.(message.Delta)
		if err != nil || !ok || !d.Final || d.TurnID == "" || d.TurnID == previous {
			t.Fatal("missing completed control turn")
		}
		previous = d.TurnID
		if d.PromptSuggestion != "" {
			got := b.creationReport().PromptSuggestions
			if !p.enabled || got.Shown != 1 || got.Accepted != 1 || got.Read != 1 {
				t.Fatal("suggestion returned without a host receipt")
			}
		}
	}
	got := b.creationReport().PromptSuggestions
	t.Logf("turns=%d additional_requests=%d sdk_suggestions=%d matching_fixture=%d diagnostics=%+v",
		p.turns.Load(), p.extra.Load(), p.suggestions.Load(), p.matched.Load(), *got)
	if !p.enabled {
		if p.suggestions.Load() != 0 || *got != (PromptSuggestionCounts{Registered: 1, Reporting: 1}) {
			t.Fatal("unexpected suggestion while disabled")
		}
		return
	}
	if p.suggestions.Load() == 0 {
		t.Skip("SDK returned no suggestions in this sample")
	}
	if p.suggestions.Load() != p.matched.Load() {
		t.Fatal("SDK returned a suggestion outside the fixture")
	}
}
