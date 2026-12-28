package codex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"tapit/protocol/approval"
)

func TestDelegatedChangesBoundToCompletePreview(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix descriptor identity")
	}
	c, s := example(t)
	dir := s.project.Dir
	path := filepath.Join(dir, "src", "main.go")
	if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	before := []byte("package main\nvar n = 1\n")
	write := func(data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(before)
	var change item
	if err := json.Unmarshal([]byte(`{"id":"test","type":"fileChange","changes":[{"path":"src/main.go","kind":{"type":"update","move_path":null},"diff":"@@ -1,2 +1,2 @@\n package main\n-var n = 1\n+var n = 2\n"},{"path":"new.ts","kind":{"type":"add"},"diff":"export const x = 1\n"}]}`), &change); err != nil {
		t.Fatal(err)
	}
	s.syncTurn(turn{ID: "t", Status: "inProgress"})
	s.items["test"] = change
	ask := func(id string) {
		sendEvent(c, "item/fileChange/requestApproval", object{"threadId": tid, "turnId": "t", "itemId": "test"}, id)
	}
	ask("1")
	if len(s.pending) != 0 {
		t.Fatal("write-root alone allowed source edits")
	}
	c.cfg.EditRoot = dir
	ask("2")
	if len(s.pending) != 1 || len(s.pending[0].files) != 2 || len(s.pending[0].msg.Details.Changes) != 2 {
		t.Fatal("incomplete patch")
	}
	old := s.pending[0].msg.Ref
	preview := func(change item) {
		sendEvent(c, "item/fileChange/patchUpdated", object{"threadId": tid, "turnId": "t", "itemId": "test", "changes": change.Changes}, "")
	}
	preview(change)
	if len(s.pending) != 1 || s.pending[0].msg.Ref != old {
		t.Fatal("same preview changed reference")
	}
	change.Changes[1].Diff = "export const x = 2\n"
	// File changes decoded from the wire never share the original backing slice.
	s.items["test"] = item{ID: "test", Type: "fileChange", Changes: append([]fileChange{}, change.Changes...)}
	change.Changes[1].Diff = "export const x = 3\n"
	preview(change)
	if len(s.pending) != 1 || s.pending[0].msg.Ref == old || s.pending[0].msg.Details.Changes[1].Diff != change.Changes[1].Diff {
		t.Fatal("stale preview")
	}
	preview(item{})
	if len(s.pending) != 0 {
		t.Fatal("invalid patch remained actionable")
	}
	preview(change)
	if len(s.pending) != 0 {
		t.Fatal("notification created a request")
	}
	ask("3")
	if len(s.pending) != 1 {
		t.Fatal("missing new request")
	}
	files := s.pending[0].files
	if !files[0].unchanged() || !files[1].unchanged() {
		t.Fatal("intact file rejected")
	}
	write([]byte("package main\nvar n = 3\n"))
	if files[0].unchanged() {
		t.Fatal("different file content confirmed")
	}
	if got, _ := patchReview(dir, change); got != nil {
		t.Fatal("stale diff accepted")
	}
	write(before)
	if err := os.WriteFile(filepath.Join(dir, "new.ts"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if files[1].unchanged() {
		t.Fatal("creation changed to overwrite")
	}
	change.Changes[1].Path = "ok.ts"
	dest := "renamed.ts"
	change.Changes[1].Kind.MovePath = &dest
	if got, _ := patchReview(dir, change); got != nil {
		t.Fatal("undisclosed move accepted")
	}
	change.Changes[1].Kind.MovePath = nil
	for _, target := range []string{"../out.ts", "./out.ts", "src/../../out.ts", "private.pem", ".git/hooks/x.js", "different.exe", "src/main.go"} {
		change.Changes[1].Path = target
		if got, _ := patchReview(dir, change); got != nil {
			t.Fatalf("accepted %q", target)
		}
	}
	change.Changes[1].Path = "ok.ts"
	if err := os.Link(path, filepath.Join(dir, "alias.go")); err != nil {
		t.Fatal(err)
	}
	if got, _ := patchReview(dir, change); got != nil {
		t.Fatal("hard link")
	}
	if err := os.Symlink(filepath.Dir(path), filepath.Join(dir, "other")); err != nil {
		t.Fatal(err)
	}
	change.Changes = change.Changes[1:]
	change.Changes[0].Path = "other/future.ts"
	if got, _ := patchReview(dir, change); got != nil {
		t.Fatal("symlink parent")
	}
}

func TestHostNetworkApproval(t *testing.T) {
	for _, tc := range []struct {
		enabled, session, offered, valid bool
		host, protocol                   string
	}{
		{true, true, true, true, "example.invalid", "https"},
		{true, false, true, true, "::1", "socks5Tcp"},
		{true, true, false, true, "example.invalid", "http"},
		{false, true, true, false, "example.invalid", "https"},
		{true, true, true, false, "*.invalid", "http"},
		{true, true, true, false, "example.invalid/a", "http"},
		{true, true, true, false, "example.invalid", "unknown"},
	} {
		c, s := example(t)
		c.cfg.Commands = false
		c.cfg.NetworkApprovals = tc.enabled
		c.cfg.SessionApprovals = tc.session
		s.syncTurn(turn{ID: "t", Status: "inProgress"})
		options := []string{"accept", "cancel"}
		if tc.offered {
			options = append(options, "acceptForSession")
		}
		params := object{"threadId": tid, "turnId": "t", "itemId": "net", "networkApprovalContext": object{"host": tc.host, "protocol": tc.protocol}, "availableDecisions": options}
		sendEvent(c, "item/commandExecution/requestApproval", params, "1")
		if (len(s.pending) == 1) != tc.valid {
			t.Fatalf("incorrect offer %+v", tc)
		}
		if tc.valid {
			r := s.pending[0]
			if !r.msg.Valid() || r.msg.Details.Operation != "network" || r.msg.Details.Target != tc.host || r.allowSession != (tc.session && tc.offered) || r.negative != "cancel" {
				t.Fatal("network decision scope")
			}
		}
		delete(params, "availableDecisions")
		sendEvent(c, "item/commandExecution/requestApproval", params, "2")
		if (len(s.pending) == 1) != tc.valid {
			t.Fatal("inferred decision")
		}
	}
}

func TestDiffRanges(t *testing.T) {
	input := []byte("a\nb\nc\nd\n")
	for _, text := range []string{"@@ -1,2 +1,2 @@\n a\n-b\n+z\n", "@@ -0,0 +1 @@\n+z\n", "@@ -1 +0,0 @@\n-a\n@@ -4 +3 @@\n-d\n+x\n"} {
		if !matchesDiff(input, text) {
			t.Fatal(text)
		}
	}
	for _, text := range []string{"", "@@ -1 +1 @@\n-wrong\n+z", "@@ -1 +1 @@\n-a", "@@ -1 +2 @@\n-a\n+z", "@@ -4 +4 @@\n d", "@@ -1 +1 @@\n-a\n+b\n@@ -1 +1 @@\n-a\n+c\n", "@@ -" + strings.Repeat("9", 80) + " +1 @@\n-a\n+x"} {
		if matchesDiff(input, text) {
			t.Fatal("mismatch accepted")
		}
	}
}

func TestCommandSessionApprovalRequiresBothOffers(t *testing.T) {
	for _, local := range []bool{true, false} {
		for _, offered := range []bool{true, false} {
			c, s := example(t)
			c.cfg.SessionApprovals = local
			s.syncTurn(turn{ID: "t", Status: "inProgress"})
			options := []string{"accept", "decline"}
			if offered {
				options = append(options, "acceptForSession")
			}
			sendEvent(c, "item/commandExecution/requestApproval", object{"threadId": tid, "turnId": "t", "itemId": "cmd", "cwd": s.project.Dir, "command": "echo ok", "availableDecisions": options}, "7")
			if len(s.pending) != 1 {
				t.Fatal("missing ordinary approval")
			}
			r := s.pending[0]
			if r.allowSession != (local && offered) || r.msg.Details == nil || r.msg.Details.AllowSession != r.allowSession || !r.msg.HostManaged {
				t.Fatal("session offer mismatch")
			}
			if !(approval.Decision{Ref: r.msg.Ref, Choice: "session"}).Valid() {
				t.Fatal("unexpected wire choice")
			}
		}
	}
}
