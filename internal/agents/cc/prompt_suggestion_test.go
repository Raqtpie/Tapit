//go:build !windows

package cc

import (
	"slices"
	"strings"
	"testing"
	"time"

	"tapit/protocol/message"
	"tapit/protocol/session"
)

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
