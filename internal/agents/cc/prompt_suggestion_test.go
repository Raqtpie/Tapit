//go:build !windows

package cc

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"tapit/protocol/message"
	"tapit/protocol/session"
)

func TestPromptSuggestionDiagnostics(t *testing.T) {
	a, b, v := isolated(t)
	v.Turn = &turn{TID: "completed-main-turn", State: "completed"}
	v.CanPromptSuggestion = true
	epoch := b.dispatch("/poll", v).(map[string]any)["promptEpoch"].(string)
	const hint = "synthetic private hint"
	check := func(want PromptSuggestionCounts) {
		t.Helper()
		report := CreationStatus(t.Context(), a.Home)
		if report == nil || report.PromptSuggestions == nil || *report.PromptSuggestions != want {
			t.Fatalf("expected %+v, got %+v", want, report)
		}
		raw, err := json.Marshal(report)
		if err != nil {
			t.Fatal(err)
		}
		for _, private := range []string{v.ID, v.SID, v.Turn.TID, epoch, hint} {
			if strings.Contains(string(raw), private) {
				t.Fatal("private data in prompt diagnostics")
			}
		}
	}
	registered := PromptSuggestionCounts{Registered: 1}
	check(registered) // An older Mod has no diagnostic signal.
	for _, invalid := range []promptSignals{
		{Epoch: "other-binding", Received: true, Shown: true},
		{Epoch: epoch, Shown: true},
	} {
		v.PromptSignals = invalid
		b.dispatch("/poll", v)
		check(registered)
	}
	want := PromptSuggestionCounts{Registered: 1, Reporting: 1}
	v.PromptSignals = promptSignals{Epoch: epoch}
	b.dispatch("/poll", v)
	check(want)
	v.PromptSignals.Received = true
	b.dispatch("/poll", v)
	want.Callback = 1
	check(want)
	v.PromptSignals.Shown = true
	v.PromptSuggestion = &nativePrompt{Epoch: epoch, TID: "stale", Text: hint}
	b.dispatch("/poll", v)
	want.Shown = 1
	check(want)
	read := func(include, visible bool) {
		t.Helper()
		result, err := b.Read(t.Context(), session.Read{SessionID: v.ID, TurnID: v.Turn.TID, IncludePromptSuggestion: include})
		d, ok := result.(message.Delta)
		if err != nil || !ok || (d.PromptSuggestion != "") != visible {
			t.Fatal("diagnostics changed suggestion visibility")
		}
	}
	read(true, false)
	check(want)
	v.PromptSuggestion.TID = v.Turn.TID
	b.dispatch("/poll", v)
	read(false, false)
	want.Accepted = 1
	check(want)
	for range 2 {
		b.dispatch("/poll", v)
		read(true, true)
		want.Read = 1
		check(want)
	}
	v.PromptSuggestion = nil
	b.dispatch("/poll", v)
	read(true, false)
	check(want)
	b.engines[v.ID].seen = time.Now().Add(-2 * engineTTL)
	check(PromptSuggestionCounts{})
	b.dispatch("/poll", v)
	check(registered) // The previous binding cannot report for the new engine.
}

func TestCCNativePromptSuggestion(t *testing.T) {
	_, b, v := isolated(t)
	if slices.Contains(b.Capabilities(), "session.prompt-suggestion") {
		t.Fatal("an old Mod advertised suggestions")
	}
	v.Turn = &turn{TID: "finished", State: "completed"}
	v.CanPromptSuggestion = true
	epoch := b.dispatch("/poll", v).(map[string]any)["promptEpoch"].(string)
	if epoch == "" || !slices.Contains(b.Capabilities(), "session.prompt-suggestion") {
		t.Fatal("no bound prompt capability")
	}
	const text = "帮我跑一下测试"
	p := nativePrompt{Epoch: epoch, TID: v.Turn.TID, Text: text}
	v.PromptSuggestion = &p
	b.dispatch("/poll", v)
	read := func(include bool, tid, want string) {
		t.Helper()
		r, err := b.Read(t.Context(), session.Read{SessionID: v.ID, TurnID: tid, IncludePromptSuggestion: include})
		d, ok := r.(message.Delta)
		if err != nil || !ok || !d.Valid() || d.PromptSuggestion != want || d.Text != "" || d.SessionID != v.ID {
			t.Fatalf("wrong suggestion or altered message %+v %v", r, err)
		}
	}
	read(false, p.TID, "")
	read(true, "old", "")
	read(true, p.TID, text)
	if _, err := b.Read(t.Context(), session.Read{SessionID: otherID, IncludePromptSuggestion: true}); err == nil {
		t.Fatal("read an unbound session")
	}
	e := b.engines[v.ID]
	e.promptShown = time.Now().Add(-31 * time.Second)
	b.dispatch("/poll", v)
	read(true, p.TID, "")
	v.PromptSuggestion = nil
	b.dispatch("/poll", v)
	read(true, p.TID, "")
	for _, invalid := range []nativePrompt{
		{Epoch: epoch, TID: "other", Text: text}, {Epoch: "old-engine", TID: p.TID, Text: text},
		{Epoch: epoch, TID: p.TID, Text: "/compact"}, {Epoch: epoch, TID: p.TID, Text: "secret\nsecond line"},
		{Epoch: epoch, TID: p.TID, Text: strings.Repeat("多", 180)}, {Epoch: epoch, TID: p.TID, Text: "password = synthetic"},
	} {
		v.PromptSuggestion = &invalid
		b.dispatch("/poll", v)
		read(true, p.TID, "")
	}
	v.PromptSuggestion = &p
	b.dispatch("/poll", v)
	read(true, p.TID, text)
	e.seen = time.Now().Add(-engineTTL - time.Second)
	b.dispatch("/poll", v)
	read(true, p.TID, "")
	p.Epoch = e.startEpoch
	b.dispatch("/poll", v)
	read(true, p.TID, text)
	next := v
	next.Turn = &turn{TID: "next", State: "running"}
	b.dispatch("/turn", next)
	b.dispatch("/poll", v)
	read(true, "next", "")
	next.Turn = &turn{TID: "next", State: "completed"}
	next.PromptSuggestion = nil
	b.dispatch("/end", next)
	read(true, "next", "")
}
