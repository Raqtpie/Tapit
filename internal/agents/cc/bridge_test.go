//go:build !windows

package cc

import (
	"context"

	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

const chatID = "local_01020304-0506-0708-090a-0b0c0d0e0f10"
const otherID = "local_11121314-1516-1718-191a-1b1c1d1e1f20"

func isolated(t *testing.T) (*Adapter, *bridge, event) {
	t.Helper()
	return isolatedScope(t, nil)
}

func isolatedScope(t *testing.T, configure func(*Adapter)) (*Adapter, *bridge, event) {
	t.Helper()
	home, err := os.MkdirTemp("/tmp", "tcc-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	projectDir := t.TempDir()
	a := &Adapter{Home: home, Projects: []string{projectDir}, WriteRoot: projectDir, NativeCreate: true, Session: chatID, Redact: true}
	if configure != nil {
		configure(a)
	}
	cfg, err := a.prepare()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(a.root(), 0700); err != nil {
		t.Fatal(err)
	}
	if err = save(filepath.Join(a.root(), "enabled"), cfg); err != nil {
		t.Fatal(err)
	}
	r, err := a.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Shutdown)
	b := r.(*bridge)
	me := session.Info{ID: chatID, Project: cfg.Projects[0].ID, Title: "private title"}
	v := event{Self: &me, Project: me.Project, ID: me.ID, SID: "engine"}
	if cfg.Create {
		var targets []string
		for _, p := range cfg.Projects {
			targets = append(targets, p.ID)
		}
		v.CreateTargets = &targets
	}
	if b.handle("/poll", v) == nil {
		t.Fatal("failed to bind")
	}
	return a, b, v
}

func TestProjectBoundaryAndUninstall(t *testing.T) {
	a, b, v := isolated(t)
	bad := session.Info{ID: otherID, Project: "unauthorized", Title: "outside"}
	v.Rows = []session.Info{*v.Self, bad, {ID: "cli-1", Project: v.Project}, *v.Self}
	b.dispatch("/index", v)
	list, err := b.List(t.Context(), session.List{Agent: "cc"})
	if err != nil || len(list.Sessions) != 1 || !list.Projects[0].CanCreate || list.Sessions[0].Title == v.Self.Title {
		t.Fatalf("%+v: %v", list, err)
	}
	if _, err = b.History(t.Context(), session.History{SessionID: otherID, Wake: true}); err == nil {
		t.Fatal("opened foreign session")
	}
	if _, err = b.Start(t.Context(), session.Start{Agent: "cc", Project: "unlisted", Text: "x"}); err == nil {
		t.Fatal("started outside")
	}
	if _, err = b.Start(t.Context(), session.Start{Agent: "cc", Project: session.GeneralProject, Text: "x"}); err == nil {
		t.Fatal("started general conversation without an explicit directory")
	}
	if _, err = b.Start(t.Context(), session.Start{Agent: "cc", Project: v.Project, Text: "x", Model: "opus", Effort: "high"}); err == nil {
		t.Fatal("ignored unsupported model on first message")
	}
	if err = b.Send(t.Context(), message.Send{SessionID: chatID, Text: "x", Model: "sonnet", Effort: "invalid"}); err == nil {
		t.Fatal("accepted effort")
	}
	if err = os.Remove(filepath.Join(a.root(), "enabled")); err != nil {
		t.Fatal(err)
	}
	if _, err = a.Open(t.Context()); !errors.Is(err, errInactive) {
		t.Fatal(err)
	}
	if _, err = b.Read(t.Context(), session.Read{SessionID: chatID}); err == nil {
		t.Fatal("live after revocation")
	}
}

func TestOutOfOrderDeliveryAndNewTurn(t *testing.T) {
	_, b, v := isolated(t)
	v.Turn = &turn{TID: "first", State: "running"}
	b.handle("/turn", v)
	v.TID, v.Seq, v.Text = "first", 1, strings.Repeat("猫", 9000)
	b.handle("/delta", v)
	body, err := b.Read(t.Context(), session.Read{SessionID: v.ID, Step: -1})
	if err != nil {
		t.Fatal(err)
	}
	d := body.(message.Delta)
	if !d.Reset || !utf8.ValidString(d.Text) || utf8.RuneCountInString(d.Text) != d.Offset || d.Offset != 8192 || d.Final {
		t.Fatalf("bad cursor %d", d.Offset)
	}
	v.Turn = &turn{TID: "next", State: "running"}
	b.handle("/turn", v)
	if b.handle("/delta", v) != nil {
		t.Fatal("stale delta")
	}
	v.Turn = &turn{TID: "first", State: "cancelled"}
	if b.handle("/end", v) != nil {
		t.Fatal("stale completion")
	}
	if err = b.Stop(t.Context(), session.Stop{Target: session.Target{SessionID: v.ID, TurnID: "first"}}); err == nil {
		t.Fatal("stale stop")
	}
	if err = b.Continue(t.Context(), session.Continue{Target: session.Target{SessionID: v.ID, TurnID: "next"}}); err == nil {
		t.Fatal("continued running turn")
	}
	v.Turn = &turn{TID: "next", State: "completed", Step: 5}
	v.Text = "完成"
	b.handle("/end", v)
	body, err = b.Read(t.Context(), session.Read{SessionID: v.ID, TurnID: d.TurnID, Offset: d.Offset})
	if err != nil {
		t.Fatal(err)
	}
	if fin := body.(message.Delta); !fin.Final || !fin.Reset || fin.Text != "完成" || fin.Step != 5 {
		t.Fatalf("%+v", fin)
	}
}

func TestApprovalIsBoundAndSingleUse(t *testing.T) {
	_, b, v := isolated(t)
	v.Turn = &turn{TID: "t", State: "running"}
	b.handle("/turn", v)
	v.Path = filepath.Join(b.cfg.WriteRoot, "sample.txt")
	v.Content = "example"
	v.TID = "t"
	v.Call = "write-1"
	v.HostManaged = true
	a := b.challenge(v)
	if a == nil || b.challenge(v) != a || !a.req.Valid() {
		t.Fatal("no stable request")
	}
	decision := approval.Decision{Ref: a.req.Ref, Choice: "once"}
	forged := decision
	forged.InstanceID = "wrong"
	if b.Decide(t.Context(), forged) == nil {
		t.Fatal("wrong instance")
	}
	if b.Decide(t.Context(), decision) != nil || b.Decide(t.Context(), decision) == nil || b.challenge(v) != nil {
		t.Fatal("failed single use")
	}
	v.Call = "write-2"
	fresh := b.challenge(v)
	if fresh == nil || fresh.req.Ref == a.req.Ref || b.Decide(t.Context(), decision) == nil {
		t.Fatal("wrong approval")
	}
	decision.Ref = fresh.req.Ref
	fresh.lease = time.Now().Add(-time.Minute)
	if b.Decide(t.Context(), decision) == nil {
		t.Fatal("expired")
	}
	v.Call = "write-3"
	v.Path = filepath.Join(b.cfg.WriteRoot, "outside", "sample.txt")
	if b.challenge(v) != nil {
		t.Fatal("nested file")
	}
	v.Path = filepath.Join(b.cfg.WriteRoot, "unsafe.txt")
	if err := os.Symlink(filepath.Join(t.TempDir(), "file"), v.Path); err != nil {
		t.Fatal(err)
	}
	if b.challenge(v) != nil {
		t.Fatal("symbolic link")
	}
	v.Path = filepath.Join(b.cfg.WriteRoot, "regular.md")
	a = b.challenge(v)
	if a == nil {
		t.Fatal("valid file")
	}
	if err := os.WriteFile(v.Path, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if b.Decide(t.Context(), approval.Decision{Ref: a.req.Ref, Choice: "once"}) == nil || a.choice != "deny" {
		t.Fatal("create became replace")
	}
}

func TestBoundCommandAndFilteredHistory(t *testing.T) {
	_, b, v := isolated(t)
	type resp struct {
		page session.Page
		err  error
	}
	result := make(chan resp, 1)
	go func() { p, e := b.History(t.Context(), session.History{SessionID: chatID}); result <- resp{p, e} }()
	var job command
	for i := 0; i < 400; i++ {
		b.mu.Lock()
		got := b.handle("/poll", v)
		b.mu.Unlock()
		if c, ok := got.(command); ok {
			job = c
			break
		}
		time.Sleep(time.Millisecond)
	}
	if job.Op != "history" || job.SID != v.SID {
		t.Fatal("no dispatch")
	}
	b.mu.Lock()
	if _, again := b.handle("/poll", v).(command); again {
		t.Error("delivered twice")
	}
	v.Key = "wrong"
	v.OK = true
	if b.handle("/ack", v) != nil {
		t.Error("bad ack")
	}
	v.Key = job.Key
	v.Page = &session.Page{SessionID: chatID, Entries: []session.Entry{
		{Step: 2, Role: "user", Text: "<system-reminder>host metadata</system-reminder>"},
		{Step: 4, Role: "user", Text: "Background (from the session that started this one):\ncontext\n\nTask:\noriginal\n\nShared notes folder for this group of sessions: secret path"},
		{Step: 6, Role: "assistant"},
		{Step: 7, Role: "assistant", Text: "answer", Model: "reported"},
	}}
	v.Widgets = map[int][]string{4: {"ignored"}, 6: {"<svg/>"}}
	b.handle("/ack", v)
	b.mu.Unlock()
	r := <-result
	if r.err != nil || len(r.page.Entries) != 3 || len(r.page.Entries[0].Outputs) != 0 || len(r.page.Entries[1].Outputs) != 1 ||
		!r.page.Entries[1].Outputs[0].Widget || string(r.page.Entries[1].Outputs[0].Data) != "<svg/>" || r.page.Entries[0].Text != "original" || r.page.Entries[0].Step != 4 {
		t.Fatalf("%+v", r)
	}
}

func TestInstallInputsAndStaging(t *testing.T) {
	a, b, v := isolated(t)
	cfg := b.cfg
	dst := t.TempDir()
	if err := stage(dst, cfg, cfg.Projects[0]); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dst, "tapit-cc/hooks/register.js"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	if !strings.Contains(src, v.Project) || strings.Contains(src, "__TAPIT_SETTINGS__") || strings.Contains(src, chatID) {
		t.Fatal("bad settings template")
	}
	info, err := os.Stat(cfg.Socket)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("socket not private")
	}
	a.Session = "local_bad?command=1"
	if _, err = a.prepare(); err == nil {
		t.Fatal("invalid link")
	}
	if _, err = registrationPolicy("/tmp/test", "/tmp/\\"+"bad"); err == nil {
		t.Fatal("unsafe profile path")
	}
	if _, err = registrationPolicy("relative", "/tmp/abc"); err == nil {
		t.Fatal("relative registry")
	}
	a.Session = ""
	a.WriteRoot = t.TempDir()
	if _, err = a.prepare(); err == nil {
		t.Fatal("outside write root")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if b.Send(ctx, message.Send{SessionID: v.ID, Text: "test"}) == nil {
		t.Error("cancelled command accepted")
	}
}
