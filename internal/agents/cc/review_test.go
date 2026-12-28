//go:build !windows

package cc

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"tapit/protocol/approval"
	"tapit/protocol/session"
)

func sameReviewDetails(a, b approval.Request) bool {
	return a.Details != nil && b.Details != nil && reflect.DeepEqual(*a.Details, *b.Details)
}

func TestCommandReviewRequiresSeparateProjectGrant(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a, b, v := isolatedScope(t, func(a *Adapter) {
		a.CommandRoot, a.WriteRoot, a.Session = a.Projects[0], "", ""
	})
	if !slices.Contains(b.Capabilities(), "approval.decision") {
		t.Fatal("missing command approval")
	}
	v.HostManaged = true
	v.Turn = &turn{TID: "turn", State: "running"}
	b.handle("/turn", v)
	v.TID, v.Call, v.Path, v.Command = "turn", "bash", b.cfg.CommandRoot, true
	for _, text := range []string{"", "echo test;pwd", "echo one && echo two", "echo $HOME", "echo x > file", "echo 1\nwhoami", "a | b", "echo 😀", "echo a &", "bash -c 'echo x'"} {
		v.Content = text
		if b.challenge(v) != nil {
			t.Fatal("ineligible command", text)
		}
	}
	v.Content = "echo hello"
	ask := b.challenge(v)
	if ask == nil || !ask.req.Valid() {
		t.Fatal("command did not reach review")
	}
	if d := ask.req.Details; d == nil || d.Operation != "command" || d.TargetKind != "project" ||
		d.Target != filepath.Base(v.Path) || d.Content != v.Content || d.Negative != "decline" || d.Scoped() {
		t.Fatal(d)
	}
	if b.Decide(t.Context(), approval.Decision{Ref: ask.req.Ref, Choice: "once"}) != nil || b.challenge(v) != nil {
		t.Fatal("not a single grant")
	}
	v.Command, v.Call, v.Path = false, "file", filepath.Join(b.cfg.CommandRoot, "test.txt")
	if b.challenge(v) != nil {
		t.Fatal("command grant implied Write")
	}
	a.CommandRoot = t.TempDir()
	if _, err := a.prepare(); err == nil {
		t.Fatal("accepted unselected command root")
	}
	a.GeneralDir = a.CommandRoot
	if _, err := a.prepare(); err == nil {
		t.Fatal("accepted general command root")
	}
	a.Projects = append(a.Projects, t.TempDir())
	a.CommandRoot = a.Projects[1]
	a.Session = chatID
	if cfg, err := a.prepare(); err != nil || len(cfg.Projects) != 3 || cfg.CommandRoot != cfg.Projects[1].Path {
		t.Fatal("unrelated targets removed or implicitly authorized", err)
	}
	_, old, legacy := isolated(t)
	legacy.Turn, legacy.HostManaged = v.Turn, true
	old.handle("/turn", legacy)
	legacy.Command, legacy.Call, legacy.TID, legacy.Content, legacy.Path = true, "legacy", "turn", "echo test", old.cfg.WriteRoot
	if old.challenge(legacy) != nil {
		t.Fatal("Write grant implied shell")
	}
}

func TestReviewInvalidatedByChangedTarget(t *testing.T) {
	for _, action := range []string{"replaced", "modified", "hard-link", "other-dir"} {
		t.Run(action, func(t *testing.T) {
			_, b, v := isolated(t)
			v.HostManaged = true
			v.Turn = &turn{TID: "t", State: "running"}
			b.handle("/turn", v)
			v.Call, v.TID, v.Path, v.Content = "file", "t", filepath.Join(b.cfg.WriteRoot, "name.txt"), "new"
			if err := os.WriteFile(v.Path, []byte("before"), 0600); err != nil {
				t.Fatal(err)
			}
			ask := b.challenge(v)
			if ask == nil {
				t.Fatal("missing review")
			}
			var err error
			switch action {
			case "modified":
				err = os.WriteFile(v.Path, []byte("changed"), 0600)
			case "replaced":
				if err = os.Rename(v.Path, v.Path+".old"); err == nil {
					err = os.WriteFile(v.Path, []byte("before"), 0600)
				}
			case "hard-link":
				err = os.Link(v.Path, v.Path+".other")
			case "other-dir":
				if err = os.Rename(b.cfg.WriteRoot, b.cfg.WriteRoot+".first"); err == nil {
					err = os.Mkdir(b.cfg.WriteRoot, 0700)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			if b.Decide(t.Context(), approval.Decision{Ref: ask.req.Ref, Choice: "once"}) == nil || ask.choice != "deny" {
				t.Fatal("approved changed file")
			}
			if action == "hard-link" {
				v.Call = "retry"
				if b.challenge(v) != nil {
					t.Fatal("hard-linked target")
				}
			}
		})
	}
}

func TestCommandRootIdentity(t *testing.T) {
	_, b, v := isolatedScope(t, func(a *Adapter) { a.CommandRoot, a.Session = a.Projects[0], "" })
	v.HostManaged = true
	v.Turn = &turn{TID: "turn", State: "running"}
	b.handle("/turn", v)
	v.TID, v.Call, v.Path, v.Command, v.Content = "turn", "cmd", b.cfg.CommandRoot, true, "go test ./..."
	ask := b.challenge(v)
	if ask == nil {
		t.Fatal("missing command review")
	}
	if err := os.Rename(v.Path, v.Path+".first"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(v.Path, 0700); err != nil {
		t.Fatal(err)
	}
	if b.Decide(t.Context(), approval.Decision{Ref: ask.req.Ref, Choice: "once"}) == nil {
		t.Fatal("accepted replacement root")
	}
	if _, err := b.Read(t.Context(), session.Read{SessionID: v.ID}); err != nil {
		t.Fatal(err)
	}
}
