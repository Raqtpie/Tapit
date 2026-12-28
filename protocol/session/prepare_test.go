package session_test

import (
	"bytes"

	"errors"
	"testing"

	"tapit/protocol"
	"tapit/protocol/session"
)

func TestCCPrepareStartRequiresExplicitProjectAndOptions(t *testing.T) {
	base := session.List{Agent: "cc", Project: "p", IncludeStartRecovery: true, IncludeStartModels: true, PrepareStart: true}
	for _, tc := range []struct {
		name   string
		change func(*session.List)
		valid  bool
	}{
		{"named", func(*session.List) {}, true},
		{"general", func(q *session.List) { q.Project = session.GeneralProject }, true},
		{"empty-agent", func(q *session.List) { q.Agent = "" }, false},
		{"opaque-agent", func(q *session.List) { q.Agent = "agy" }, true},
		{"no-project", func(q *session.List) { q.Project = "" }, false},
		{"blank-project", func(q *session.List) { q.Project = " \t\n" }, false},
		{"cli", func(q *session.List) { q.Project = "cli-p" }, true},
		{"cli-with-origins", func(q *session.List) { q.Project = "cli-p"; q.IncludeOrigins = true }, true},
		{"offset", func(q *session.List) { q.Offset = 1 }, false},
		{"negative-offset", func(q *session.List) { q.Offset = -1 }, false},
		{"without-recovery", func(q *session.List) { q.IncludeStartRecovery = false }, false},
		{"without-models", func(q *session.List) { q.IncludeStartModels = false }, false},
		{"no-options", func(q *session.List) { q.IncludeStartRecovery = false; q.IncludeStartModels = false }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := base
			tc.change(&q)
			if q.Valid() != tc.valid {
				t.Fatalf("unexpected validity: %+v", q)
			}
		})
	}
}
func TestCCPrepareStartDoesNotCarryAPromptOrSessionID(t *testing.T) {
	const request = `{"v":1,"id":"draft","type":"session.list","body":{"agent":"cc","project":"p","intent":"prepare-start"`
	f, err := protocol.Decode([]byte(request + "}}"))
	if err != nil || f.Body.(*protocol.SessionList).Intent != "prepare-start" {
		t.Fatal("preparation request rejected", err)
	}
	for _, extra := range []string{"text", "prompt", "model", "effort", "session_id", "folder", "path"} {
		raw := []byte(request + `,"` + extra + `":"invalid"}}`)
		if _, err := protocol.Decode(raw); !errors.Is(err, protocol.ErrInvalid) {
			t.Fatalf("accepted %s in a draft preparation", extra)
		}
	}
	for _, intent := range []string{"", "start-options"} {
		q := protocol.SessionList{Agent: "cc", Project: "p", Intent: intent}
		raw, err := (protocol.Frame{ID: "read", Body: q}).Encode()
		if err != nil || bytes.Contains(raw, []byte("prepare-start")) || bytes.Contains(raw, []byte("include_")) {
			t.Fatal("read request assumed authority", err)
		}
		f, err := protocol.Decode(raw)
		if err != nil || *f.Body.(*protocol.SessionList) != q {
			t.Fatal("read became an action", err)
		}
	}
}
