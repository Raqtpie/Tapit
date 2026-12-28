//go:build !windows

package cc

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tapit/internal/agents"
	"tapit/protocol/approval"
)

func editFixture(t *testing.T) (*Adapter, *bridge, event) {
	t.Helper()
	a, b, v := isolatedScope(t, func(a *Adapter) { a.EditRoot = a.Projects[0]; a.WriteRoot = "" })
	v.Turn = &turn{TID: "edit", State: "running"}
	b.handle("/turn", v)
	v.TID, v.Call, v.Path = "edit", "replace", filepath.Join(b.cfg.EditRoot, "demo.go")
	v.Edit, v.HostManaged, v.Old, v.Content = true, true, "X = 1", "X = 2"
	if err := os.WriteFile(v.Path, []byte("package demo\nconst X = 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return a, b, v
}

func pendingEdit(t *testing.T, b *bridge, v *event) *challenge {
	t.Helper()
	v.Review = &reviewReport{}
	start, ok := b.request(t.Context(), *v).(map[string]string)
	if !ok || start["choice"] != "wait" || !pendingToken.MatchString(start["token"]) {
		t.Fatal("missing review handshake")
	}
	v.Review.Token = start["token"]
	ask := b.challenge(*v)
	if ask == nil || !ask.open() {
		t.Fatal("edit not armed")
	}
	return ask
}

func chooseEdit(t *testing.T, b *bridge, ask *challenge) {
	t.Helper()
	b.mu.Lock()
	_, err := b.decide(t.Context(), approval.Decision{Ref: ask.req.Ref, Choice: "once"})
	b.unlockReviews()
	if err != nil {
		t.Fatal(err)
	}
}

func TestSourceEditScopeAndDiff(t *testing.T) {
	a, b, v := editFixture(t)
	for _, name := range []string{".hidden.go", "password.py", "accessToken.go", "Secret.go", "settings.py", "config.go", "env.js", "demo.txt", "DEMO..go"} {
		if err := os.WriteFile(filepath.Join(b.cfg.EditRoot, name), []byte("const X = 1\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(v.Path, filepath.Join(b.cfg.EditRoot, "symlink.go")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".hidden.go", "keys.pem", "password.py", "accessToken.go", "Secret.go", "settings.py", "config.go", "env.js", "demo.txt", "sub/demo.go", "symlink.go", "../demo.go", "DEMO..go"} {
		next := v
		next.Path = b.cfg.EditRoot + "/" + name
		if b.challenge(next) != nil {
			t.Fatal("accepted", name)
		}
	}
	for _, text := range []string{"X = 1", "x\rsecret", "\x00", "\u202e", "\u2066", "const key = apiKey"} {
		next := v
		next.Content = text
		if b.challenge(next) != nil {
			t.Fatal("accepted ambiguous text")
		}
	}
	next := v
	next.Edit = false
	next.Old = ""
	if b.challenge(next) != nil {
		t.Fatal("Edit implied Write")
	}
	next = v
	next.Command = true
	if b.challenge(next) != nil {
		t.Fatal("combined operation")
	}
	next = v
	next.HostManaged = false
	if b.challenge(next) != nil {
		t.Fatal("legacy Edit")
	}
	ask := pendingEdit(t, b, &v)
	r := ask.req
	want := "--- a/demo.go\n+++ b/demo.go\n@@ -1,2 +1,2 @@\n package demo\n-const X = 1\n+const X = 2\n"
	if !r.Valid() || r.Details.Operation != "replace" || r.Details.Content != want || r.Details.Target != "demo.go" || !r.HostManaged || r.ExpiresAtMS != 0 {
		t.Fatal(r)
	}
	if err := b.Decide(t.Context(), approval.Decision{Ref: ask.req.Ref, Choice: "session"}); err == nil {
		t.Fatal("session grant")
	}
	chooseEdit(t, b, ask)
	// A tap between successive /ask long polls is delivered once.
	if got := b.request(t.Context(), v).(map[string]string); got["choice"] != "once" || b.challenge(v) != nil {
		t.Fatal("lost or repeated decision")
	}
	a.EditRoot = t.TempDir()
	a.GeneralDir = a.EditRoot
	if _, err := a.prepare(); err == nil {
		t.Fatal("general directory acquired Edit")
	}
	a.GeneralDir = ""
	if _, err := a.prepare(); err == nil {
		t.Fatal("unselected Edit root")
	}
	a.EditRoot = filepath.Join(a.Projects[0], ".hidden")
	if err := os.Mkdir(a.EditRoot, 0700); err != nil {
		t.Fatal(err)
	}
	a.Projects = append(a.Projects, a.EditRoot)
	if _, err := a.prepare(); err == nil {
		t.Fatal("hidden root")
	}
}

func TestEditChangedBeforeDelivery(t *testing.T) {
	_, b, v := editFixture(t)
	ask := pendingEdit(t, b, &v)
	chooseEdit(t, b, ask)
	if err := os.WriteFile(v.Path, []byte("package changed\nconst X = 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := b.request(t.Context(), v); got != nil {
		t.Fatal("stale edit delivered", got)
	}
}

func TestEditRefusesStaleContentAndAliases(t *testing.T) {
	for _, scenario := range []string{"different-content", "different-file", "different-dir", "hardlink", "hidden", "multiple", "symlink", "executable", "changed-input"} {
		t.Run(scenario, func(t *testing.T) {
			_, b, v := editFixture(t)
			ask := b.challenge(v)
			if ask == nil {
				t.Fatal("no edit")
			}
			source := "package demo\nconst X = 1\n"
			must := func(err error) {
				if err != nil {
					t.Fatal(err)
				}
			}
			switch scenario {
			case "different-content":
				must(os.WriteFile(v.Path, []byte("package test\nconst X = 1\n"), 0600))
				must(os.Chtimes(v.Path, ask.target.file.ModTime(), ask.target.file.ModTime()))
			case "different-file":
				must(os.Rename(v.Path, v.Path+".old"))
				must(os.WriteFile(v.Path, []byte(source), 0600))
			case "different-dir":
				root := b.cfg.EditRoot
				must(os.Rename(root, root+".old"))
				must(os.Mkdir(root, 0700))
				must(os.WriteFile(v.Path, []byte(source), 0600))
			case "hardlink":
				must(os.Link(v.Path, v.Path+".other"))
			case "executable":
				must(os.Chmod(v.Path, 0700))
			case "symlink":
				must(os.Rename(v.Path, v.Path+".old"))
				must(os.Symlink(v.Path+".old", v.Path))
			case "multiple":
				must(os.WriteFile(v.Path, []byte(source+source), 0600))
			case "hidden":
				must(os.WriteFile(v.Path, []byte(source+"\u2066"), 0600))
			case "changed-input":
				v.Old = "X = 2"
				if b.challenge(v) != nil {
					t.Fatal("reused call ID")
				}
			}
			if err := b.Decide(t.Context(), approval.Decision{Ref: ask.req.Ref, Choice: "once"}); err == nil || ask.choice != "deny" {
				t.Fatal("changed target approved")
			}
		})
	}
	if d := unifiedEdit("a.go", "x", ""); !strings.Contains(d, "@@ -1,1 +0,0 @@\n-x\n\\ No newline at end of file\n") {
		t.Fatal("invalid EOF deletion", d)
	}
}

func TestHostManagedCallbackEnds(t *testing.T) {
	for _, scenario := range []string{"aborted", "stale", "restarted", "changed-turn"} {
		t.Run(scenario, func(t *testing.T) {
			_, b, v := editFixture(t)
			ask := b.challenge(v)
			v.PendingCall = v.Call
			b.handle("/poll", v)
			switch scenario {
			case "aborted":
				v.PendingCall = ""
			case "stale":
				ask.lease = time.Now().Add(-time.Second)
			case "restarted":
				b.engines[v.ID].seen = time.Now().Add(-time.Minute)
			case "changed-turn":
				v.Turn = &turn{TID: "other", State: "running"}
				b.handle("/turn", v)
			}
			b.handle("/poll", v)
			err := b.Decide(t.Context(), approval.Decision{Ref: ask.req.Ref, Choice: "once"})
			if !errors.Is(err, agents.ErrApprovalUnavailable) || ask.open() {
				t.Fatal("accepted expired host callback", err)
			}
		})
	}
}
