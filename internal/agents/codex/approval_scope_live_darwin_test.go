package codex

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"tapit/internal/agents"
	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

// The model is a fixed loopback responder. The App Server owns every real
// request, write, rule and decision. Only our temporary homes are used.
type scopeLab struct {
	t                      *testing.T
	ctx                    context.Context
	a                      *Adapter
	c                      *client
	model                  *approvalFixture
	dir, home, trigger, id string
	watch                  *websocket.Conn
	restart                func()
	phone                  bool
	n                      int
}

func newScopeLab(t *testing.T, phone, dynamic bool) *scopeLab {
	t.Helper()
	return newScopeLabProfile(t, phone, dynamic, false)
}

func newScopeLabProfile(t *testing.T, phone, dynamic, desktop bool) *scopeLab {
	t.Helper()
	cli := os.Getenv("TAPIT_CODEX_APPROVAL_CLI")
	if cli == "" {
		t.Skip("opt in with an absolute path to the bundled Codex CLI")
	}
	if !filepath.IsAbs(cli) {
		t.Fatal("absolute CLI required")
	}
	dur := 65 * time.Second
	if phone {
		dur = 40 * time.Minute
	}
	ctx, cancel := context.WithTimeout(t.Context(), dur)
	t.Cleanup(cancel)
	// macOS :minimal includes /private/tmp. A successful read there would
	// prove nothing. Use a different, disposable project and require that
	// the unapproved baseline read actually fails before accepting a grant.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.MkdirTemp("/private/tmp", "tapit-scope-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	sub := func(parent, name string) string {
		d := filepath.Join(parent, name)
		if e := os.Mkdir(d, 0700); e != nil {
			t.Fatal(e)
		}
		return d
	}
	home, tmp := sub(root, "home"), sub(root, "tmp")
	var conf string
	if desktop {
		t.Setenv("HOME", home)
		conf = sub(home, ".codex")
	} else {
		conf = sub(root, "conf")
	}
	read, write := sub(dir, "read"), sub(dir, "write")
	for _, d := range []string{read, write, sub(dir, "sibling")} {
		if err = os.WriteFile(filepath.Join(sub(d, "child"), "data.txt"), []byte("ORIGINAL"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.WriteFile(filepath.Join(dir, "sample.txt"), []byte("ORIGINAL"), 0600); err != nil {
		t.Fatal(err)
	}
	fixture := &approvalFixture{dir: dir}
	model := httptest.NewServer(fixture)
	t.Cleanup(model.Close)
	if !strings.HasPrefix(model.URL, "http://127.0.0.1:") {
		t.Fatal("requires loopback")
	}
	config := `model_provider = "offline"
model = "gpt-6.3-astra"
web_search = "disabled"
approval_policy = "on-request"
approvals_reviewer = "user"
default_permissions = "scope"
cli_auth_credentials_store = "file"
check_for_update_on_startup = false
[features]
request_permissions_tool = true
exec_permission_approvals = true
shell_snapshot = false
system_proxy_fallback = false
[permissions.scope.filesystem]
":minimal" = "read"
[permissions.scope.network]
enabled = false
[analytics]
enabled = false
[feedback]
enabled = false
[model_providers.offline]
name = "Loopback fixture"
base_url = "` + model.URL + `/v1"
wire_api = "responses"
requires_openai_auth = false
stream_max_retries = 0
request_max_retries = 0
`
	file := filepath.Join(conf, "config.toml")
	if err = os.WriteFile(file, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if content, e := os.ReadFile(file); e != nil || string(content) != config {
			t.Error("unexpected profile change")
		}
	})
	socketPath := filepath.Join(root, "lab.sock")
	launch := func(path string) func() {
		child, done := context.WithCancel(ctx)
		cmd := exec.CommandContext(child, cli, "app-server", "--strict-config", "--listen", "unix://"+path)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "HOME=" + home, "XDG_CONFIG_HOME=" + home, "ZDOTDIR=" + home, "CODEX_HOME=" + conf, "TMPDIR=" + tmp,
			"NO_PROXY=localhost,127.0.0.1,::1", "HTTP_PROXY=http://127.0.0.1:1", "HTTPS_PROXY=http://127.0.0.1:1", "ALL_PROXY=http://127.0.0.1:1"}
		if desktop {
			// Only the disposable, offline catalog fixture uses Desktop-style
			// origin metadata. This does not launch the real Desktop app.
			cmd.Env = append(cmd.Env, "CODEX_INTERNAL_ORIGINATOR_OVERRIDE=Codex Desktop")
		}
		if e := cmd.Start(); e != nil {
			done()
			t.Fatal(e)
		}
		stop := sync.OnceFunc(func() { done(); _ = cmd.Wait() })
		t.Cleanup(stop)
		for until := time.Now().Add(10 * time.Second); ; time.Sleep(25 * time.Millisecond) {
			if _, e := socket(path); e == nil {
				break
			}
			if time.Now().After(until) {
				t.Fatal("App Server socket unavailable")
			}
		}
		return stop
	}
	stop := launch(socketPath)
	peer, e := dial(ctx, settings{Socket: socketPath})
	if e != nil {
		t.Fatal(e)
	}
	defer peer.shutdown()
	if peer.serverHome != conf {
		t.Fatal("expected a new disposable CODEX_HOME")
	}
	if e := peer.call(ctx, "project/create", object{"name": "Approvals 047", "roots": []object{{"path": dir}}, "idempotencyKey": "tapit-047"}, nil); e != nil {
		t.Fatal(e)
	}
	a := &Adapter{Home: sub(root, "tapit"), Projects: []string{dir}, Socket: socketPath, NativeCreate: true,
		SessionReadRoot: read, SessionWriteRoot: write, SessionApprovals: true, CommandFileRoot: dir,
		Commands: true, OutsideSandbox: true, PersistentApprovals: true}
	if dynamic {
		a.DynamicDirectories = true
		a.SessionReadRoot, a.SessionWriteRoot = "", ""
	}
	if e := a.Install(ctx); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(a.Shutdown)
	l := &scopeLab{t: t, ctx: ctx, dir: dir, home: conf, model: fixture, a: a, trigger: filepath.Join(root, "next"), phone: phone}
	l.connect()
	l.restart = func() {
		cfg := l.c.cfg
		a.Shutdown()
		stop()
		cfg.Socket = filepath.Join(root, "after.sock")
		launch(cfg.Socket)
		c, err := dial(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.shutdown)
		if c.serverHome != conf {
			t.Fatal("profile changed after restart")
		}
		l.c = c
	}
	return l
}

func (l *scopeLab) connect() {
	l.a.Shutdown()
	rt, err := l.a.Open(l.ctx)
	if err != nil {
		l.t.Fatal(err)
	}
	l.c = rt.(*client)
}

func (l *scopeLab) read() (approval.Request, message.Delta) {
	l.t.Helper()
	v, e := l.c.Read(l.ctx, session.Read{SessionID: l.id, Step: -1, IncludeApprovalScopes: true, IncludeCommandFile: true})
	if e != nil {
		l.t.Fatal(e)
	}
	switch m := v.(type) {
	case approval.Request:
		card := m
		if card.Details == nil || !card.Valid() || !card.HostManaged || card.Details.Scoped() && !agents.ApprovalScopeMatches("codex", *card.Details) {
			l.t.Fatal("invalid approval")
		}
		return card, message.Delta{}
	case message.Delta:
		return approval.Request{}, m
	default:
		l.t.Fatalf("unexpected payload %T", v)
	}
	return approval.Request{}, message.Delta{}
}

func (l *scopeLab) start(label string) {
	l.t.Helper()
	if l.watch != nil {
		_ = l.watch.CloseNow()
	}
	created, e := l.c.Start(l.ctx, session.Start{Agent: "codex", Project: l.c.cfg.Projects[0].ID, Text: "Tapit 047 " + label})
	if e != nil {
		l.t.Fatal("start", e)
	}
	l.id = created.ID
	for until := time.Now().Add(8 * time.Second); ; time.Sleep(30 * time.Millisecond) {
		card, d := l.read()
		if d.Final && d.State == "completed" {
			break
		}
		if d.Final || card.Details != nil || time.Now().After(until) {
			l.t.Fatal("seed failed")
		}
	}
	l.watch = watchApprovals(l.t, l.ctx, l.c.cfg.Socket, nativeID(l.id))
	if l.phone {
		l.t.Logf("PHONE_READY session=%s socket=%s project=%s read=%s write=%s trigger=%s", label, l.c.cfg.Socket, l.dir, l.a.SessionReadRoot, l.a.SessionWriteRoot, l.trigger)
	}
}

func (l *scopeLab) waitForPhone(label, choice string) {
	l.n++
	l.t.Logf("PHONE_WAIT step=%d label=%s choice=%s trigger=%s", l.n, label, choice, l.trigger)
	for {
		if st, err := os.Lstat(l.trigger); err == nil && st.Mode().IsRegular() && st.Size() == 0 {
			if e := os.Remove(l.trigger); e != nil {
				l.t.Fatal(e)
			}
			return
		}
		select {
		case <-l.ctx.Done():
			l.t.Fatal("phone timeout")
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// A second independent subscriber refuses the original request. Wait for
// serverRequest/resolved or turn completion before trying the stale ref.
func (l *scopeLab) refuseElsewhere(card approval.Request) {
	t := l.t
	t.Helper()
	peer, e := dial(l.ctx, l.c.cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer peer.shutdown()
	v, e := peer.Read(l.ctx, session.Read{SessionID: l.id, Step: -1, IncludeApprovalScopes: true})
	other, ok := v.(approval.Request)
	if e != nil || !ok || other.CallID != card.CallID || other.TurnID != card.TurnID || other.InstanceID == card.InstanceID ||
		other.Details == nil || other.Details.Target != card.Details.Target || other.Details.Operation != "directory_read" {
		t.Fatal("peer did not receive the same native request", e)
	}
	if err := peer.Decide(l.ctx, approval.Decision{Ref: other.Ref, Choice: "deny"}); err != nil {
		t.Fatal("peer denial", err)
	}
	for until := time.Now().Add(5 * time.Second); ; time.Sleep(15 * time.Millisecond) {
		l.c.mu.Lock()
		s := l.c.states[nativeID(l.id)]
		pending := s != nil && slices.ContainsFunc(s.pending, func(r *request) bool { return r.msg.Ref == card.Ref })
		l.c.mu.Unlock()
		if !pending {
			break
		}
		if time.Now().After(until) {
			t.Fatal("peer resolved, original request remained")
		}
	}
	if err := l.c.Decide(l.ctx, approval.Decision{Ref: card.Ref, Choice: "session"}); !errors.Is(err, agents.ErrApprovalUnavailable) {
		t.Fatal("late approval survived a peer denial", err)
	}
	t.Log("peer denied; stale session grant was refused")
}

// In phone mode this client observes only. The separate Tapit daemon
// connected by the operator is responsible for every decision.
func (l *scopeLab) run(label, name string, args object, op, choice, status string) {
	t := l.t
	t.Helper()
	if l.phone && choice != "" {
		l.waitForPhone(label, choice)
	}
	l.model.mu.Lock()
	l.model.next, l.model.scopeName, l.model.scopeArgs = "scope", name, args
	if label == "read-turn" {
		l.model.followCommand = "cat read/child/data.txt"
	}
	l.model.mu.Unlock()
	if err := l.c.Send(l.ctx, message.Send{SessionID: l.id, Text: "Tapit 047 " + label}); err != nil {
		t.Fatal(label, err)
	}
	var id string
	var seen approval.Request
	until := time.Now().Add(12 * time.Second)
	for {
		card, end := l.read()
		if card.Details != nil {
			d := card.Details
			if choice == "" || d.Operation != op {
				t.Fatal(label, "unexpected card", d.Operation)
			}
			if seen.Details == nil {
				if d.Operation == "directory_read" || d.Operation == "directory_write" {
					op := strings.TrimPrefix(d.Operation, "directory_")
					if d.Target != args["permissions"].(object)["file_system"].(object)[op].([]string)[0] {
						t.Fatal("unexpected target")
					}
				}
				if d.Operation == "command" && (!d.OutsideSandbox || args["prefix_rule"] != nil && !slices.Equal(d.PersistentArgv, []string{"echo", "TAPIT_SCOPE047"}) || d.AllowSession) {
					t.Fatalf("%s wrong scope %+v", label, d)
				}
				if d.Scoped() || d.Operation == "command_file_write" {
					// A session grant and a one-command file grant are independent.
					// Keep the other feature enabled to verify the exact gate.
					v, e := l.c.Read(l.ctx, session.Read{SessionID: l.id, Step: -1,
						IncludeApprovalScopes: d.Operation == "command_file_write",
						IncludeCommandFile:    d.Operation != "command_file_write",
					})
					if _, ok := v.(message.Delta); !ok || e != nil {
						t.Fatal(label, "unnegotiated scoped card")
					}
				}
				if !l.phone && label == "read-session" {
					stale := card
					l.connect()
					card, _ = l.read()
					if card.Details == nil || stale.CallID != card.CallID || stale.TurnID != card.TurnID || stale.ApprovalID == card.ApprovalID || stale.InstanceID == card.InstanceID ||
						!errors.Is(l.c.Decide(l.ctx, approval.Decision{Ref: stale.Ref, Choice: choice}), agents.ErrApprovalUnavailable) {
						t.Fatal("stale or missing replay")
					}
					t.Log("replay after reconnect kept the host call and retired the old phone reference")
				}
				seen = card
				if !l.phone && label == "read-deny" {
					l.refuseElsewhere(card)
				} else if !l.phone {
					wrong := "persistent"
					if d.Operation == "command" {
						wrong = "session"
					}
					if err := l.c.Decide(l.ctx, approval.Decision{Ref: card.Ref, Choice: wrong}); !errors.Is(err, agents.ErrApprovalUnavailable) {
						t.Fatal(label, "wrong scope", err)
					}
					decision := approval.Decision{Ref: card.Ref, Choice: choice}
					if err := l.c.Decide(l.ctx, decision); err != nil {
						t.Fatal(label, err)
					}
					if err := l.c.Decide(l.ctx, decision); !errors.Is(err, agents.ErrApprovalUnavailable) {
						t.Fatal(label, "duplicate", err)
					}
				}
			} else if seen.Ref != card.Ref {
				t.Fatal(label, "duplicate card")
			}
		} else if end.Final {
			id = end.TurnID
			break
		}
		if (!l.phone || seen.Details == nil) && time.Now().After(until) || l.ctx.Err() != nil {
			t.Fatal(label, "turn timeout")
		}
		time.Sleep(30 * time.Millisecond)
	}
	obs := observeApprovalTurn(t, l.ctx, l.watch, id)
	wantRequests := 0
	if choice != "" {
		wantRequests = 1
	}
	if (choice != "") != (seen.Details != nil) || obs.requests != wantRequests ||
		status != "" && obs.status != status || obs.turn != "completed" {
		t.Fatalf("%s status=%s turn=%s requests=%d seen=%t", label, obs.status, obs.turn, obs.requests, seen.Details != nil)
	}
	if op == "command" && (slices.Contains(obs.offered, "acceptForSession") || args["prefix_rule"] != nil && !slices.Contains(obs.offered, "acceptWithExecpolicyAmendment")) {
		t.Fatalf("unexpected native options %v", obs.offered)
	}
	t.Logf("case=%s cards=%d choice=%s command=%s turn=%s offered=%v", label, obs.requests, choice, obs.status, obs.turn, obs.offered)
}

func (l *scopeLab) verify(path, content string) {
	l.t.Helper()
	got, err := os.ReadFile(filepath.Join(l.dir, path))
	if err != nil || string(got) != content {
		l.t.Fatal("unexpected contents", path, err)
	}
}

func runScopeSuite(t *testing.T, phone bool) {
	l := newScopeLab(t, phone, false)
	l.start("A")
	command := func(label, cmd, status string) {
		t.Helper()
		l.run(label, "exec_command", object{"cmd": cmd, "login": false}, "", "", status)
	}
	request := func(label, access, choice string) {
		t.Helper()
		path := filepath.Join(l.dir, access)
		args := object{"reason": "Isolated fixture " + label, "permissions": object{"file_system": object{access: []string{path}}}}
		expected := ""
		if label == "read-turn" {
			expected = "completed"
		}
		l.run(label, "request_permissions", args, "directory_"+access, choice, expected)
	}
	echo := func(label, value, choice string) {
		t.Helper()
		args := object{"cmd": "echo TAPIT_SCOPE047 " + value, "login": false, "prefix_rule": []string{"echo", "TAPIT_SCOPE047"}, "sandbox_permissions": "require_escalated", "justification": "Isolated echo with a fixed test prefix"}
		l.run(label, "exec_command", args, "command", choice, "completed")
	}
	const read = "cat read/child/data.txt"
	const write = "printf APPROVED > write/child/data.txt"
	const deniedRead = "printf NO > read/child/data.txt"
	command("baseline-read", read, "failed")
	command("baseline-write", write, "failed")
	if !phone {
		const cmd = "printf OUTSIDE > sample.txt"
		command("outside-before", cmd, "failed")
		l.run("outside-write", "exec_command", object{"cmd": cmd, "login": false, "sandbox_permissions": "require_escalated", "justification": "Isolated marker in this temporary test project"}, "command", "once", "completed")
		l.verify("sample.txt", "OUTSIDE")
		command("outside-after", "printf NO > sample.txt", "failed")
		l.verify("sample.txt", "OUTSIDE")
	}
	// The App Server can merge existing directory grants into later
	// per-command profiles. Test a genuine single-target request first.
	fileArgs := object{"cmd": "printf ONCE > sample.txt", "login": false, "sandbox_permissions": "with_additional_permissions",
		"additional_permissions": object{"file_system": object{"write": []string{filepath.Join(l.dir, "sample.txt")}}}, "justification": "Write one fixture file"}
	l.run("file-once", "exec_command", fileArgs, "command_file_write", "once", "completed")
	command("file-expired", "printf AGAIN > sample.txt", "failed")
	l.verify("sample.txt", "ONCE")
	if !phone {
		request("read-deny", "read", "deny")
		command("after-deny", read, "failed")
		request("read-turn", "read", "once")
		command("turn-ended", read, "failed")
	}
	request("read-session", "read", "session")
	command("read-descendant", read, "completed")
	command("read-only", deniedRead, "failed")
	command("sibling-read", "cat sibling/child/data.txt", "failed")
	command("write-root-before", "cat write/child/data.txt", "failed")
	l.verify("read/child/data.txt", "ORIGINAL")
	request("write-session", "write", "session")
	// Verify the existing file becomes readable before we change anything.
	command("write-root-read", "cat write/child/data.txt", "completed")
	command("write-descendant", write, "completed")
	l.verify("write/child/data.txt", "APPROVED")
	command("sibling-write", "printf NO > sibling/child/data.txt", "failed")
	l.verify("sibling/child/data.txt", "ORIGINAL")
	echo("outside-once", "ONE", "once")
	echo("outside-reprompt", "TWO", "once")
	rulePath := filepath.Join(l.home, "rules", "default.rules")
	if _, e := os.Stat(rulePath); !os.IsNotExist(e) {
		t.Fatal("once created a persistent rule")
	}
	persist := os.Getenv("TAPIT_CODEX_TEST_EPHEMERAL_RULE") == "1"
	if persist {
		echo("save-test-rule", "THREE", "persistent")
		b, err := os.ReadFile(rulePath)
		if err != nil || strings.TrimSpace(string(b)) != `prefix_rule(pattern=["echo", "TAPIT_SCOPE047"], decision="allow")` {
			t.Fatal("unexpected rule in disposable profile", err)
		}
		commandWithPrefix := func(label, token string) {
			t.Helper()
			l.run(label, "exec_command", object{"cmd": fmt.Sprintf("echo TAPIT_SCOPE047 %s", token), "login": false, "sandbox_permissions": "require_escalated", "justification": "Test rule reuse within temporary profile", "prefix_rule": []string{"echo", "TAPIT_SCOPE047"}}, "", "", "completed")
		}
		commandWithPrefix("saved-rule-same-thread", "FOUR")
		l.start("B")
		commandWithPrefix("saved-rule-second-thread", "FIVE")
		if !phone {
			command("other-thread-read", read, "failed")
			command("other-thread-write", "printf NO > write/child/data.txt", "failed")
			l.verify("write/child/data.txt", "APPROVED")
			l.restart()
			l.start("C")
			commandWithPrefix("saved-rule-restart", "SIX")
			l.run("different-prefix", "exec_command", object{"cmd": "echo UNRELATED047", "login": false, "sandbox_permissions": "require_escalated", "justification": "Unrelated echo under the temporary profile"}, "command", "once", "completed")
		}
	} else {
		l.start("B")
	}
	command("new-thread-read", read, "failed")
	command("new-thread-write", "printf NO > write/child/data.txt", "failed")
	l.verify("write/child/data.txt", "APPROVED")
	t.Logf("scope suite passed phone=%t ephemeral-rule=%t", phone, persist)
}

func TestIsolatedCodexScopes(t *testing.T) { runScopeSuite(t, false) }

// New directory names come only from actual item/permissions requests.
// No preconfigured directory, broad sandbox policy or account is needed.
func TestIsolatedCodexDynamicDirectories(t *testing.T) {
	l := newScopeLab(t, os.Getenv("TAPIT_CODEX_DYNAMIC_PHONE") == "1", true)
	external, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	l.start("external")
	operation := func(label, cmd, status string) {
		t.Helper()
		l.run(label, "exec_command", object{"cmd": cmd, "login": false}, "", "", status)
	}
	ask := func(access, target, choice string) {
		t.Helper()
		l.run("external-"+access+"-"+choice, "request_permissions", object{"reason": "Isolated external directory",
			"permissions": object{"file_system": object{access: []string{target}}}}, "directory_"+access, choice, "")
	}
	if strings.ContainsAny(external, "'\r\n") {
		t.Fatal("nonliteral fixture path")
	}
	for _, dir := range []string{"read", "write", "other"} {
		sub := filepath.Join(external, dir, "nested")
		if err = os.MkdirAll(sub, 0700); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(sub, "x.txt"), []byte("init"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	file := func(dir string) string { return "'" + filepath.Join(external, dir, "nested", "x.txt") + "'" }
	read := "cat " + file("read")
	write := "printf TARGET > " + file("write")
	operation("unregistered-before", read, "failed")
	ask("read", filepath.Join(external, "read"), "deny")
	operation("denied", read, "failed")
	ask("read", filepath.Join(external, "read"), "session")
	operation("read-active", read, "completed")
	operation("read-only", "printf NO > "+file("read"), "failed")
	operation("outside-read", "cat "+file("other"), "failed")
	operation("write-before", write, "failed")
	ask("write", filepath.Join(external, "write"), "session")
	operation("write-implies-read", "cat "+file("write"), "completed")
	operation("write-active", write, "completed")
	operation("outside-write", "printf NO > "+file("other"), "failed")
	l.start("different")
	operation("new-read", read, "failed")
	operation("new-write", "printf NO > "+file("write"), "failed")
	for dir, want := range map[string]string{"read": "init", "write": "TARGET", "other": "init"} {
		b, e := os.ReadFile(filepath.Join(external, dir, "nested", "x.txt"))
		if e != nil || string(b) != want {
			t.Fatal("unexpected external file", dir)
		}
	}
}
func TestIsolatedCodexScopePhone(t *testing.T) {
	if os.Getenv("TAPIT_CODEX_SCOPE_PHONE") != "1" {
		t.Skip("set TAPIT_CODEX_SCOPE_PHONE=1 for manual decisions")
	}
	runScopeSuite(t, true)
}
