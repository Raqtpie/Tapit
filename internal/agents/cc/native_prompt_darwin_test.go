//go:build darwin && cc_offline

package cc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"tapit/internal/agents"
	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

// The installed engine runs the unmodified staged Desktop Mod. Loopback
// substitutes for the model and read-only Desktop index. We also play the
// native permission host, so this is not a Desktop-window acceptance test.
func TestNativeClassicApproval(t *testing.T) { runNativeApproval(t, "", false) }

// TAPIT_TEST_CC_CLI is the matching tapit executable. Only the path to
// the command changes in the staged manifest, so the command's actual
// argument parsing, peer PID and receipt path all participate.
func TestNativeScopedApproval(t *testing.T) {
	exe := os.Getenv("TAPIT_TEST_CC_CLI")
	if exe == "" {
		t.Skip("set TAPIT_TEST_CC_CLI to the local Tapit build")
	}
	if !filepath.IsAbs(exe) {
		t.Fatal("expected an absolute Tapit binary path")
	}
	t.Run("Write", func(t *testing.T) { runNativeApproval(t, exe, false) })
	t.Run("Edit", func(t *testing.T) { runNativeApproval(t, exe, true) })
}
func TestNativeDynamicDirectories(t *testing.T) {
	exe := os.Getenv("TAPIT_TEST_CC_CLI")
	if exe == "" {
		t.Skip("set TAPIT_TEST_CC_CLI to a local test build")
	}
	if !filepath.IsAbs(exe) {
		t.Fatal("expected absolute test build path")
	}
	runNativeApprovalMode(t, exe, false, true, false)
	if os.Getenv("TAPIT_TEST_CC_DYNAMIC_PHONE") == "" {
		t.Run("DesktopDiscovery", func(t *testing.T) {
			runNativeApprovalMode(t, exe, false, true, true)
		})
	}
}

func runNativeApproval(t *testing.T, tapit string, editScope bool) {
	runNativeApprovalMode(t, tapit, editScope, false, false)
}
func runNativeApprovalMode(t *testing.T, tapit string, editScope, dynamic, discovery bool) {
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	cli := os.Getenv("TAPIT_TEST_CC_BINARY")
	if cli == "" {
		t.Skip("set TAPIT_TEST_CC_BINARY for the isolated native approval test")
	}
	if !filepath.IsAbs(cli) {
		t.Fatal("expected absolute native binary path")
	}
	cli, err := filepath.EvalSymlinks(cli)
	must(err)
	var hold time.Duration
	if value := os.Getenv("TAPIT_CC_CLASSIC_WAIT"); value != "" && tapit == "" {
		hold, err = time.ParseDuration(value)
		must(err)
		if hold < time.Second || hold > 9*time.Hour {
			t.Fatal("invalid real waiting duration")
		}
	}
	root, err := os.MkdirTemp("/private/tmp", "cc-pr-")
	must(err)
	defer os.RemoveAll(root)
	mk := func(name string) string { dir := filepath.Join(root, name); must(os.Mkdir(dir, 0700)); return dir }
	home, tmp := mk("home"), mk("tmp")
	project := mk("project")
	a := Adapter{Home: mk("tapit"), Projects: []string{project}, WriteRoot: project, EditRoot: project}
	tools := "Write,Edit,Read"
	if dynamic {
		a = Adapter{Home: a.Home, Projects: []string{project}, UserPlugin: true, DynamicDirectories: true}
		if discovery {
			a.Projects, a.DiscoverProjects = nil, true
		}
	} else if tapit != "" {
		a.UserPlugin, a.SessionApprovals, a.PersistentApprovals = true, true, true
		a.CommandRoot = project
		a.SessionReadRoot, a.SessionWriteRoot = mk("read"), mk("write")
		if editScope {
			a.SessionReadRoot = a.SessionWriteRoot
		}
		tools += ",Bash"
	}
	cfg, err := a.prepare()
	must(err)
	if discovery {
		// This synthetic installation has only a registration. The real
		// engine must discover its own project before the first approval.
		cfg.Registration.Installed, cfg.Registration.Registered = true, true
	}
	must(os.Mkdir(a.root(), 0700))
	must(save(filepath.Join(a.root(), "enabled"), cfg))
	owner, ok := cfg.owner()
	if !ok {
		t.Fatal("missing plugin owner")
	}
	must(stage(filepath.Join(root, "plugin"), cfg, owner))
	if tapit != "" {
		labCLI := filepath.Join(root, "tapit-cli")
		copyCLI := exec.Command("/bin/cp", "-c", tapit, labCLI)
		copyCLI.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
		must(copyCLI.Run())
		manifest := filepath.Join(root, "plugin", "tapit-cc", "hooks", "hooks.json")
		raw, err := os.ReadFile(manifest)
		must(err)
		testbin, err := os.Executable()
		must(err)
		old, _ := json.Marshal(testbin)
		replacement, _ := json.Marshal(labCLI)
		if !bytes.Contains(raw, old) {
			t.Fatal("command hook missing")
		}
		must(os.WriteFile(manifest, bytes.ReplaceAll(raw, old, replacement), 0600))
	}
	executable := filepath.Join(root, "claude")
	cp := exec.Command("/bin/cp", "-c", cli, executable)
	// Desktop ships a signed app bundle. Preserve the bundle when copying
	// it to the isolated lab. Copying just its Mach-O does not suffice.
	if bundle := filepath.Dir(filepath.Dir(filepath.Dir(cli))); filepath.Base(bundle) == "claude.app" && cli == filepath.Join(bundle, "Contents", "MacOS", "claude") {
		cp = exec.Command("/bin/cp", "-cR", bundle, filepath.Join(root, "claude.app"))
	}
	cp.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	must(cp.Run())
	runApprovalEngine(t, &a, cfg, tools, root, home, tmp, hold, tapit != "", editScope, false)
	if tapit != "" && !editScope && !dynamic {
		runApprovalEngine(t, &a, cfg, tools, root, home, tmp, hold, true, false, true)
	}
}

// The second engine has a new CLI session and a fresh bridge. Only the
// same synthetic project, Desktop registration and native settings remain.
func runApprovalEngine(t *testing.T, a *Adapter, cfg settings, tools, root, home, tmp string, hold time.Duration, scopes, editScope, restart bool) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	phoneDir := ""
	if cfg.DynamicDirectories {
		phoneDir = os.Getenv("TAPIT_TEST_CC_DYNAMIC_PHONE")
		if phoneDir != "" {
			hold = 16 * time.Minute
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), hold+90*time.Second)
	defer cancel()
	sid := uuid.NewString()
	h := &offlineHost{id: "local_" + sid, project: filepath.Join(root, "project"), parent: "claude-sonnet-4-6"}
	srv := httptest.NewServer(h)
	defer srv.Close()
	open := func() *bridge { rt, err := a.Open(ctx); must(err); return rt.(*bridge) }
	b := open()
	defer a.Shutdown()
	executable := filepath.Join(root, "claude")
	if _, err := os.Stat(filepath.Join(root, "claude.app")); err == nil {
		executable = filepath.Join(root, "claude.app", "Contents", "MacOS", "claude")
	}
	mcp := filepath.Join(root, "fixture.json")
	must(save(mcp, fixtureObject{"mcpServers": fixtureObject{"ccd_session_mgmt": fixtureObject{"type": "http", "url": srv.URL + "/mcp"}}}))
	profile := fmt.Sprintf(offlineProfile, srv.Listener.Addr().(*net.TCPAddr).Port)
	cmd := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", "-D", "LAB="+root, "-D", "SOCKET="+cfg.Socket, "-p", profile, executable,
		"-p", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json", "--strict-mcp-config", "--mcp-config", mcp,
		"--tools", tools, "--allowedTools", "mcp__ccd_session_mgmt__get_session,mcp__ccd_session_mgmt__list_sessions",
		"--permission-mode", "default", "--permission-prompt-tool", "stdio", "--settings", `{"permissions":{"ask":["Edit(./native-only.txt)"],"deny":["Edit(./blocked.txt)"]}}`,
		"--model", h.parent, "--session-id", sid, "--plugin-dir", filepath.Join(root, "plugin", "tapit-cc"))
	cmd.Dir = h.project
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "USER=local-test", "LANG=en_US.UTF-8", "TERM=xterm-256color", "SHELL=/bin/sh",
		"HOME=" + home, "TMPDIR=" + tmp + "/", "CLAUDE_CONFIG_DIR=" + home + "/config", "CLAUDE_CODE_TMPDIR=" + tmp,
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1", "DISABLE_TELEMETRY=1", "DISABLE_ERROR_REPORTING=1",
		"ANTHROPIC_BASE_URL=" + srv.URL, "ANTHROPIC_API_KEY=LOCAL_ONLY_NOT_A_KEY", "NO_PROXY=localhost,127.0.0.1"}
	in, err := cmd.StdinPipe()
	must(err)
	out, err := cmd.StdoutPipe()
	must(err)
	must(cmd.Start())
	defer func() {
		_ = in.Close()
		cancel()
		_ = cmd.Wait()
	}()
	outcomes := make(chan bool, 32)
	events := make(chan cliEnvelope, 20)
	go func() {
		defer close(events)
		scan := bufio.NewScanner(out)
		scan.Buffer(make([]byte, 65536), 2<<20)
		for scan.Scan() {
			var v cliEnvelope
			if json.Unmarshal(scan.Bytes(), &v) != nil {
				continue
			}
			if scopes && v.Type == "user" {
				var result struct {
					Message struct {
						Content []struct {
							Type    string
							IsError bool `json:"is_error"`
						}
					}
				}
				if json.Unmarshal(scan.Bytes(), &result) == nil {
					for _, r := range result.Message.Content {
						if r.Type == "tool_result" {
							outcomes <- !r.IsError
						}
					}
				}
			}
			switch v.Type {
			case "control_request", "control_cancel_request", "result":
				select {
				case events <- v:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	expect := func(kind string) cliEnvelope {
		t.Helper()
		select {
		case v := <-events:
			if v.Type != kind {
				t.Fatalf("got %q, expected %q", v.Type, kind)
			}
			return v
		case <-time.After(hold + 15*time.Second):
			t.Fatal("timeout waiting for", kind)
		}
		return cliEnvelope{}
	}
	send := func(action *fixtureObject) {
		t.Helper()
		h.next.Store(action)
		must(json.NewEncoder(in).Encode(fixtureObject{"type": "user", "session_id": sid, "message": fixtureObject{"role": "user", "content": "Run the local permission fixture"}}))
	}
	read := func() any { v, _ := b.Read(ctx, session.Read{SessionID: h.id, Step: -1}); return v }
	card := func(host cliEnvelope) approval.Request {
		t.Helper()
		if host.Request.Kind != "can_use_tool" || host.Request.Call == "" || host.RequestID == "" {
			t.Fatal("missing native request")
		}
		for until := time.Now().Add(6 * time.Second); time.Now().Before(until); time.Sleep(15 * time.Millisecond) {
			if q, ok := read().(approval.Request); ok {
				if !q.Valid() || !q.HostManaged || q.SessionID != h.id || q.CallID != host.Request.Call {
					t.Fatal("wrong or stale card")
				}
				return q
			}
		}
		t.Fatal("missing corresponding card")
		return approval.Request{}
	}
	denyAtHost := func(v cliEnvelope) {
		must(json.NewEncoder(in).Encode(fixtureObject{"type": "control_response", "response": fixtureObject{"subtype": "success", "request_id": v.RequestID, "response": fixtureObject{"behavior": "deny", "message": "Host declined the fixture"}}}))
	}
	stale := func(q approval.Request) {
		t.Helper()
		if e := b.Decide(ctx, approval.Decision{Ref: q.Ref, Choice: "once"}); !errors.Is(e, agents.ErrApprovalUnavailable) {
			t.Fatal("unexpected old approval result", e)
		}
	}
	decide := func(host cliEnvelope, q approval.Request, choice string) {
		t.Helper()
		must(b.Decide(ctx, approval.Decision{Ref: q.Ref, Choice: choice}))
		if expect("control_cancel_request").RequestID != host.RequestID {
			t.Fatal("wrong native prompt dismissed")
		}
		expect("result")
		stale(q)
	}
	file := func(name string) string { return filepath.Join(h.project, name) }
	absent := func(path string) {
		t.Helper()
		if _, e := os.Lstat(path); !os.IsNotExist(e) {
			t.Fatal("unexpected write")
		}
	}
	verify := func(path, text string) {
		t.Helper()
		got, err := os.ReadFile(path)
		must(err)
		if string(got) != text {
			t.Fatal("unexpected file contents")
		}
	}
	write := func(path string) *fixtureObject {
		return &fixtureObject{"name": "Write", "input": fixtureObject{"file_path": path, "content": "LOCAL_ONLY"}}
	}
	send(nil)
	expect("result")
	for until := time.Now().Add(6 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if d, ok := read().(message.Delta); ok && d.Final {
			break
		}
		if time.Now().After(until) {
			t.Fatal("Desktop index was not bound")
		}
	}

	if scopes {
		// Let the first bound heartbeat finish capability negotiation.
		time.Sleep(time.Second)
		checkOutcome := func(ok bool) {
			t.Helper()
			select {
			case actual := <-outcomes:
				if ok != actual {
					t.Fatalf("tool result success=%v, want %v", actual, ok)
				}
			default:
				t.Fatal("missing actual tool result")
			}
		}
		scoped := func(action *fixtureObject, op, choice string) {
			t.Helper()
			send(action)
			host := expect("control_request")
			q := card(host)
			if q.Details == nil || !agents.ApprovalScopeMatches("cc", *q.Details) || q.Details.Operation != op {
				t.Fatalf("wrong %s proposal %+v", op, q.Details)
			}
			decide(host, q, choice)
			checkOutcome(choice != "deny")
			t.Log("Original native callback confirmed", op, choice)
			time.Sleep(time.Second)
		}
		repeat := func(action *fixtureObject) {
			t.Helper()
			send(action)
			until := time.Now().Add(8 * time.Second)
			for time.Now().Before(until) {
				select {
				case ev := <-events:
					if ev.Type != "result" {
						t.Fatal("unexpected repeated prompt", ev.Type)
					}
					checkOutcome(true)
					return
				case <-time.After(40 * time.Millisecond):
					if _, ok := read().(approval.Request); ok {
						t.Fatal("unexpected second Tapit confirmation")
					}
				}
			}
			t.Fatal("missing result")
		}
		if cfg.DynamicDirectories {
			var phone func(string)
			if phoneDir != "" {
				phone = dynamicPhone(t, ctx, a, phoneDir)
			}
			readTool := func(p string) *fixtureObject {
				must(os.WriteFile(p, []byte("SAMPLE"), 0600))
				return &fixtureObject{"name": "Read", "input": fixtureObject{"file_path": p}}
			}
			chooseParent := func(action *fixtureObject, parent, access string) {
				t.Helper()
				if phone != nil {
					phone(access)
				}
				send(action)
				host := expect("control_request")
				q := card(host)
				if q.Details == nil || q.Details.SessionDirectory != parent || q.Details.DirectoryAccess != access {
					t.Fatalf("wrong %s directory proposal %+v", access, q.Details)
				}
				if phone == nil {
					if b.Decide(ctx, approval.Decision{Ref: q.Ref, Choice: "directory_session", DirectoryLevels: 999}) == nil {
						t.Fatal("invalid ancestor accepted")
					}
					must(b.Decide(ctx, approval.Decision{Ref: q.Ref, Choice: "directory_session", DirectoryLevels: 1}))
				} else {
					t.Log("PHONE_DECIDE", access)
				}
				if expect("control_cancel_request").RequestID != host.RequestID {
					t.Fatal("wrong callback")
				}
				expect("result")
				checkOutcome(true)
				stale(q)
				time.Sleep(time.Second)
				t.Log("approved parent, native callback closed:", access)
			}
			for _, access := range []string{"read", "write"} {
				base := filepath.Join(root, "external-"+access)
				dir, other := filepath.Join(base, "one"), filepath.Join(base, "two")
				must(os.MkdirAll(dir, 0700))
				must(os.MkdirAll(other, 0700))
				x, y := filepath.Join(dir, "source.go"), filepath.Join(other, "another.go")
				if access == "read" {
					chooseParent(readTool(x), dir, access)
					repeat(readTool(y))
				} else {
					chooseParent(write(x), dir, access)
					verify(x, "LOCAL_ONLY")
					repeat(write(y))
					verify(y, "LOCAL_ONLY")
				}
				t.Log("new sibling beneath selected parent ran without another prompt:", access)
			}
			unrelated := filepath.Join(root, "unrelated")
			must(os.Mkdir(unrelated, 0700))
			if phone == nil {
				scoped(readTool(filepath.Join(unrelated, "sample.txt")), "read", "deny")
			} else {
				phone("deny")
				send(readTool(filepath.Join(unrelated, "sample.txt")))
				host := expect("control_request")
				q := card(host)
				if q.Details == nil || q.Details.SessionDirectory != unrelated {
					t.Fatal("unrelated directory")
				}
				t.Log("PHONE_DECIDE deny")
				if expect("control_cancel_request").RequestID != host.RequestID {
					t.Fatal("wrong callback")
				}
				expect("result")
				checkOutcome(false)
				stale(q)
				t.Log("PHONE_FINISHED unrelated declined")
			}
			return
		}
		if editScope {
			target := filepath.Join(a.SessionWriteRoot, "initial.txt")
			must(os.WriteFile(target, []byte("Before\n"), 0600))
			scoped(&fixtureObject{"name": "Read", "input": fixtureObject{"file_path": target}}, "read", "once")
			scoped(&fixtureObject{"name": "Edit", "input": fixtureObject{"file_path": target, "old_string": "Before", "new_string": "Approved", "replace_all": false}}, "replace", "directory_session")
			verify(target, "Approved\n")
			child := filepath.Join(a.SessionWriteRoot, "sub")
			must(os.Mkdir(child, 0700))
			repeat(write(filepath.Join(child, "another.txt")))
			verify(filepath.Join(child, "another.txt"), "LOCAL_ONLY")
			return
		}
		bash := func(name string) *fixtureObject {
			return &fixtureObject{"name": "Bash", "input": fixtureObject{"command": "touch " + name}}
		}
		if restart {
			before, err := os.Stat(file("scope-c.txt"))
			must(err)
			repeat(bash("scope-c.txt"))
			after, err := os.Stat(file("scope-c.txt"))
			must(err)
			if !after.ModTime().After(before.ModTime()) {
				t.Fatal("original persistent command not executed")
			}
			scoped(bash("scope-a.txt"), "command", "deny")
			t.Log("After restarting the engine and daemon, only the exact local rule was reused")
			return
		}
		scoped(bash("scope-a.txt"), "command", "session")
		before, err := os.Stat(file("scope-a.txt"))
		must(err)
		repeat(bash("scope-a.txt"))
		after, err := os.Stat(file("scope-a.txt"))
		must(err)
		if !after.ModTime().After(before.ModTime()) {
			t.Fatal("same command did not run")
		}
		scoped(bash("scope-b.txt"), "command", "deny")
		absent(file("scope-b.txt"))
		readFile := func(name string) *fixtureObject {
			path := filepath.Join(a.SessionReadRoot, name)
			must(os.WriteFile(path, []byte("FIXTURE"), 0600))
			return &fixtureObject{"name": "Read", "input": fixtureObject{"file_path": path}}
		}
		scoped(readFile("one.txt"), "read", "directory_session")
		must(os.Mkdir(filepath.Join(a.SessionReadRoot, "child"), 0700))
		repeat(readFile("child/two.txt"))
		scoped(write(filepath.Join(a.SessionWriteRoot, "one.txt")), "create", "directory_session")
		verify(filepath.Join(a.SessionWriteRoot, "one.txt"), "LOCAL_ONLY")
		child := filepath.Join(a.SessionWriteRoot, "child")
		must(os.Mkdir(child, 0700))
		repeat(write(filepath.Join(child, "two.txt")))
		verify(filepath.Join(child, "two.txt"), "LOCAL_ONLY")
		scoped(bash("scope-c.txt"), "command", "persistent")
		verify(file("scope-c.txt"), "")
		data, err := os.ReadFile(filepath.Join(h.project, ".claude", "settings.local.json"))
		must(err)
		var prefs struct{ Permissions struct{ Allow []string } }
		must(json.Unmarshal(data, &prefs))
		if len(prefs.Permissions.Allow) != 1 || prefs.Permissions.Allow[0] != "Bash(touch scope-c.txt)" {
			t.Fatal("expected a single exact project rule")
		}
		before, err = os.Stat(file("scope-c.txt"))
		must(err)
		repeat(bash("scope-c.txt"))
		after, err = os.Stat(file("scope-c.txt"))
		must(err)
		if !after.ModTime().After(before.ModTime()) {
			t.Fatal("same persistent command did not run")
		}
		t.Log("Only the persistent command entered local project settings")
		return
	}

	// Identical arguments, distinct calls within the same turn. The host
	// answers first, then the other side answers the next request.
	target := file("one.txt")
	send(write(target))
	first := expect("control_request")
	old := card(first)
	h.next.Store(write(target))
	denyAtHost(first)
	second := expect("control_request")
	current := card(second)
	if current.TurnID != old.TurnID || current.CallID == old.CallID || first.RequestID == second.RequestID {
		t.Fatal("calls were not distinct in the same turn")
	}
	stale(old)
	absent(target)
	decide(second, current, "deny")
	absent(target)
	t.Log("host and bridge each declined a distinct request in the same turn")

	// Optionally wait on the original callback without any runtime operation.
	send(write(target))
	prompt := expect("control_request")
	pending := card(prompt)
	if hold > 0 {
		must(b.Close())
		start := time.Now()
		t.Logf("offline at %s for %v", start.UTC().Format(time.RFC3339Nano), hold)
		for time.Since(start) < hold {
			b.mu.Lock()
			e := b.live(h.id)
			live := e != nil && e.ask != nil && e.ask.req.Ref == pending.Ref && e.ask.open()
			b.mu.Unlock()
			if !live {
				t.Fatal("lost approval after", time.Since(start))
			}
			absent(target)
			time.Sleep(min(500*time.Millisecond, hold-time.Since(start)))
		}
		if open() != b || card(prompt).Ref != pending.Ref {
			t.Fatal("changed reference while offline")
		}
		t.Log("same original callback after", time.Since(start))
	}
	decide(prompt, pending, "once")
	verify(target, "LOCAL_ONLY")

	path := file("source.go")
	must(os.WriteFile(path, []byte("package original\n"), 0600))
	send(&fixtureObject{"name": "Read", "input": fixtureObject{"file_path": path}})
	expect("result")
	for _, choice := range []string{"deny", "once"} {
		send(&fixtureObject{"name": "Edit", "input": fixtureObject{"file_path": path, "old_string": "original", "new_string": "approved"}})
		p := expect("control_request")
		q := card(p)
		verify(path, "package original\n")
		decide(p, q, choice)
	}
	verify(path, "package approved\n")
	t.Log("single-file Write and Edit decisions confirmed on disk")

	send(write(file("native-only.txt")))
	rule := expect("control_request")
	if rule.Request.Rule == "" && rule.Request.Matched == nil {
		t.Fatal("explicit ask did not match")
	}
	for until := time.Now().Add(300 * time.Millisecond); time.Now().Before(until); time.Sleep(25 * time.Millisecond) {
		if _, ok := read().(approval.Request); ok {
			t.Fatal("explicit rule was delegated")
		}
	}
	denyAtHost(rule)
	expect("result")
	absent(file("native-only.txt"))
	send(write(file("blocked.txt")))
	expect("result")
	absent(file("blocked.txt"))
	send(write(file("interrupted.txt")))
	stop := expect("control_request")
	q := card(stop)
	must(b.Stop(ctx, session.Stop{Target: session.Target{SessionID: h.id, TurnID: q.TurnID}}))
	if expect("control_cancel_request").RequestID != stop.RequestID {
		t.Fatal("wrong cancellation")
	}
	expect("result")
	for end := time.Now().Add(time.Second); ; time.Sleep(10 * time.Millisecond) {
		v, ok := read().(message.Delta)
		if ok && v.Final && v.TurnID == q.TurnID && v.State == "cancelled" {
			break
		}
		if time.Now().After(end) {
			t.Fatal("cancelled state did not arrive")
		}
	}
	stale(q)
	absent(file("interrupted.txt"))
	t.Log("explicit ask and deny policies preserved, interrupt revoked the matching approval")
}
