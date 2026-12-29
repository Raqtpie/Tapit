package session

import (
	"strings"
	"testing"
)

func TestPanelKindsAndDestinations(t *testing.T) {
	item := PanelItem{Kind: "side", ID: "opaque-row", Title: "Child", CanOpen: true, CanSend: true, SessionID: "child", Project: "project"}
	panel := Panel{SessionID: "parent", Project: "project", Items: []PanelItem{item}}
	if !panel.Valid() {
		t.Fatal("independently authorized side chat")
	}
	for _, edit := range []func(*PanelItem){
		func(i *PanelItem) { i.Kind = "agent" },
		func(i *PanelItem) { i.Kind = "pr" },
		func(i *PanelItem) { i.CanOpen = false },
		func(i *PanelItem) { i.Project = "" },
		func(i *PanelItem) { i.SessionID = "parent" },
		func(i *PanelItem) { i.URL = "file:///tmp/file" },
		func(i *PanelItem) { i.URL = "https://user@example.net" },
		func(i *PanelItem) { i.Title = "title\u202e" },
		func(i *PanelItem) { i.URL = "https://example.net\\tricky/path" },
	} {
		v := item
		edit(&v)
		panel.Items = []PanelItem{v}
		if panel.Valid() {
			t.Fatalf("invalid item accepted: %#v", v)
		}
	}
	item.Kind = "agent"
	item.CanSend = false
	panel.Items = []PanelItem{item}
	if !panel.Valid() {
		t.Fatal("agent history should remain readable")
	}
	panel.Items = append(panel.Items, item)
	if panel.Valid() {
		t.Fatal("duplicate row")
	}
	panel.Items = []PanelItem{{Kind: "pr", ID: "gh-1", Title: "PR 1", URL: "https://github.com/example/repo/pull/1"}}
	if !panel.Valid() {
		t.Fatal("ordinary link")
	}
}

func TestCommandAndSuggestionBoundaries(t *testing.T) {
	q := RunCommand{SessionID: "session", Project: GeneralProject, ID: "id", Args: "review", Confirmed: true}
	if !q.Valid() {
		t.Fatal("valid confirmed command")
	}
	q.Confirmed = false
	if q.Valid() {
		t.Fatal("no confirmation")
	}
	c := Command{ID: "id", Name: "plugin:skill", Source: "plugin"}
	menu := Commands{Project: "project", SessionID: "s", Items: []Command{c}}
	if !menu.Valid() {
		t.Fatal("plugin skill")
	}
	menu.Items = append(menu.Items, c)
	if menu.Valid() {
		t.Fatal("reused ID")
	}
	for _, name := range []string{"/foo", "foo bar", "a\u0000b", "x\ny", ""} {
		c.Name = name
		if c.Valid() {
			t.Fatal(name)
		}
	}
	v := Prediction{Project: "project", SessionID: "s", TurnID: "latest", Text: "再看看小屏幕"}
	if !v.Valid() {
		t.Fatal("valid prediction")
	}
	for _, text := range []string{"/run", "／delete", "abc\ndef", " text", "x\u2028b", strings.Repeat("x", 513)} {
		v.Text = text
		if v.Valid() {
			t.Fatal(text)
		}
	}
}
func TestWorktreeMustPinLocalBranch(t *testing.T) {
	spec := Worktree{Base: "release/0.2.0", Revision: strings.Repeat("a", 40)}
	msg := Start{Agent: "codex", Project: "project", Text: "work", Worktree: &spec}
	if !msg.Valid() {
		t.Fatal("start")
	}
	for _, branch := range []string{"-u", "/main", ".foo", "a/.b", "a..b", "a@{1}", "x.lock", "x//y", "main:next", "main^{}", "HEAD", "x/", ""} {
		b := spec
		b.Base = branch
		if b.Valid() {
			t.Error(branch)
		}
	}
	msg.Project = GeneralProject
	if msg.Valid() {
		t.Fatal("general project")
	}
	for _, rev := range []string{"HEAD", strings.Repeat("a", 39), strings.Repeat("0", 64), strings.Repeat("z", 40)} {
		spec.Revision = rev
		if spec.Valid() {
			t.Error(rev)
		}
	}
}
