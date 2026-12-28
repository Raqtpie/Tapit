package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"tapit/internal/agents"
	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

// The fixture only supplies model output. All requests, decisions, tool
// executions, proxy responses and final statuses come from the installed CLI.
type approvalFixture struct {
	mu            sync.Mutex
	scopeName     string
	scopeArgs     object
	followCommand string
	next          string
	seq           int
	target        string
	dir           string
}

const approvalPatch = "*** Begin Patch\n*** Update File: fixture.go\n@@\n-var x = 1\n+var x = 2\n*** Add File: second.go\n+package tapit\n*** End Patch\n"

func (f *approvalFixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" || r.URL.Path != "/v1/responses" {
		http.NotFound(w, r)
		return
	}
	_, _ = io.Copy(io.Discard, r.Body)
	f.mu.Lock()
	f.seq++
	seq, next := f.seq, f.next
	name, scopeArgs := f.scopeName, f.scopeArgs
	f.scopeName, f.scopeArgs = "", nil
	f.next = ""
	if next == "scope" && f.followCommand != "" {
		f.next, f.scopeName = "scope", "exec_command"
		f.scopeArgs = object{"cmd": f.followCommand, "login": false}
		f.followCommand = ""
	}
	f.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(kind string, body object) {
		body["type"] = kind
		b, _ := json.Marshal(body)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, b)
		w.(http.Flusher).Flush()
	}
	id := fmt.Sprintf("offline_%d", seq)
	send("response.created", object{"response": object{"id": id, "status": "in_progress"}})
	item := object{"type": "message", "id": "msg_" + id, "role": "assistant", "content": []object{{"type": "output_text", "text": "done"}}}
	switch next {
	case "scope":
		b, _ := json.Marshal(scopeArgs)
		item = object{"type": "function_call", "id": "fc_" + id, "call_id": "call_" + id, "name": name, "arguments": string(b)}
		send("response.output_item.added", object{"item": item, "output_index": 0})
	case "network", "network-phone", "echo", "file", "file-neighbor", "file-default":
		// An empty no-proxy list keeps even loopback on Codex's managed
		// HTTP proxy. The target is the literal local test listener.
		args := object{"cmd": `/usr/bin/curl --noproxy "" -fsS -m 20 ` + f.target + "/only-local", "login": false}
		if next == "network-phone" {
			args["cmd"] = `/usr/bin/curl --noproxy "" -fsS -m 240 ` + f.target + "/only-local"
		}
		if next == "echo" {
			args = object{"cmd": "echo TAPIT_APPROVAL_FIXTURE", "login": false, "sandbox_permissions": "require_escalated", "justification": "Fixture that is always declined"}
		}
		if next == "file" || next == "file-neighbor" {
			cmd := "printf TAPIT_LOCAL > allowed.txt"
			if next == "file-neighbor" {
				cmd = "printf TAPIT_SCOPED > allowed.txt && printf NO > neighbor.txt"
			}
			args = object{"cmd": cmd, "login": false, "sandbox_permissions": "with_additional_permissions",
				"additional_permissions": object{"file_system": object{"write": []string{filepath.Join(f.dir, "allowed.txt")}}},
				"justification":          "Write to one existing test file"}
		}
		if next == "file-default" {
			args = object{"cmd": "printf NO > allowed.txt", "login": false}
		}
		b, _ := json.Marshal(args)
		item = object{"type": "function_call", "id": "fc_" + id, "call_id": "call_" + id, "name": "exec_command", "arguments": string(b)}
		send("response.output_item.added", object{"item": item, "output_index": 0})
	case "patch":
		item = object{"type": "custom_tool_call", "id": "ct_" + id, "call_id": "call_" + id, "name": "apply_patch", "input": ""}
		send("response.output_item.added", object{"item": item, "output_index": 0})
		for _, line := range strings.SplitAfter(approvalPatch, "\n") {
			if line != "" {
				send("response.custom_tool_call_input.delta", object{"item_id": item["id"], "output_index": 0, "delta": line})
				time.Sleep(20 * time.Millisecond)
			}
		}
		item["input"] = approvalPatch
		send("response.custom_tool_call_input.done", object{"item_id": item["id"], "output_index": 0, "input": approvalPatch})
	}
	send("response.output_item.done", object{"item": item, "output_index": 0})
	send("response.completed", object{"response": object{"id": id, "status": "completed", "output": []object{item}}})
}

// This second connection only observes host notifications. It never creates,
// rewrites or answers a request. The production adapter uses the socket directly.
func watchApprovals(t *testing.T, ctx context.Context, path, id string) *websocket.Conn {
	t.Helper()
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}}
	conn, _, err := websocket.Dial(ctx, "ws://localhost/rpc", &websocket.DialOptions{HTTPClient: &http.Client{Transport: transport}})
	if err != nil {
		t.Fatal(err)
	}
	conn.SetReadLimit(4 << 20)
	t.Cleanup(func() { _ = conn.CloseNow() })
	send := func(method string, params object, request string) {
		body := object{"method": method, "params": params}
		if request != "" {
			body["id"] = request
		}
		raw, _ := json.Marshal(body)
		if e := conn.Write(ctx, websocket.MessageText, raw); e != nil {
			t.Fatal(e)
		}
		for request != "" {
			_, b, e := conn.Read(ctx)
			if e != nil {
				t.Fatal(e)
			}
			var reply packet
			if json.Unmarshal(b, &reply) == nil && string(reply.ID) == `"`+request+`"` {
				if len(reply.Error) > 0 {
					t.Fatalf("observer %s rejected", method)
				}
				break
			}
		}
	}
	send("initialize", object{"clientInfo": object{"name": "tapit_observer", "version": "0.0.0"}, "capabilities": object{"experimentalApi": true}}, "observer_init")
	send("initialized", object{}, "")
	send("thread/resume", object{"threadId": id, "excludeTurns": true}, "observer_resume")
	return conn
}

type approvalObserved struct {
	offered                           []string
	requests, updates, pendingUpdates int
	status, turn                      string
	blocked                           bool
}

func observeApprovalTurn(t *testing.T, ctx context.Context, conn *websocket.Conn, turnID string) approvalObserved {
	t.Helper()
	var info approvalObserved
	pending := false
	for {
		_, raw, e := conn.Read(ctx)
		if e != nil {
			t.Fatal("observer", e)
		}
		var m packet
		if json.Unmarshal(raw, &m) != nil {
			t.Fatal("bad host packet")
		}
		var ev struct {
			TurnID             string
			Turn               turn
			AvailableDecisions []json.RawMessage
			Item               struct{ Type, Status, AggregatedOutput string }
		}
		if json.Unmarshal(m.Params, &ev) != nil {
			continue
		}
		if m.Method == "serverRequest/resolved" {
			pending = false
		}
		if m.Method == "turn/completed" && ev.Turn.ID == turnID {
			info.turn = ev.Turn.Status
			return info
		}
		if ev.TurnID != turnID {
			continue
		}
		switch m.Method {
		case "item/fileChange/requestApproval", "item/commandExecution/requestApproval", "item/permissions/requestApproval":
			info.requests++
			pending = true
			for _, d := range ev.AvailableDecisions {
				var label string
				if json.Unmarshal(d, &label) == nil {
					info.offered = append(info.offered, label)
				} else {
					var names map[string]json.RawMessage
					_ = json.Unmarshal(d, &names)
					for key := range names {
						info.offered = append(info.offered, key)
					}
				}
			}
		case "item/fileChange/patchUpdated":
			info.updates++
			if pending {
				info.pendingUpdates++
			}
		case "item/completed":
			if ev.Item.Type == "commandExecution" || ev.Item.Type == "fileChange" {
				info.status = ev.Item.Status
				info.blocked = strings.Contains(ev.Item.AggregatedOutput, "not on the allowlist")
			}
		}
	}
}

func TestIsolatedCodexApprovals(t *testing.T) {
	cli := os.Getenv("TAPIT_CODEX_APPROVAL_CLI")
	if cli == "" {
		t.Skip("opt in with TAPIT_CODEX_APPROVAL_CLI pointing to an official local CLI")
	}
	if !filepath.IsAbs(cli) {
		t.Fatal("expected an absolute CLI path")
	}
	managed := os.Getenv("TAPIT_CODEX_MANAGED_APPROVALS") == "1"
	if managed {
		t.Run("managed", func(t *testing.T) { runApprovalFixture(t, cli, "managed") })
		return
	}
	for _, policy := range []string{"profile-only", "local-allow"} {
		t.Run(policy, func(t *testing.T) { runApprovalFixture(t, cli, policy) })
	}
}

func TestIsolatedCodexCommandFile(t *testing.T) {
	cli := os.Getenv("TAPIT_CODEX_APPROVAL_CLI")
	if cli == "" {
		t.Skip("set TAPIT_CODEX_APPROVAL_CLI to opt in to the isolated single-file test")
	}
	if !filepath.IsAbs(cli) {
		t.Fatal("expected an absolute CLI path")
	}
	runApprovalFixture(t, cli, "file")
}

func runApprovalFixture(t *testing.T, cli, policy string) {
	phone := strings.HasSuffix(policy, "-phone")
	managed := policy == "managed" || policy == "network-phone"
	file := policy == "file" || policy == "file-phone"
	root, e := os.MkdirTemp("/private/tmp", "tapit-appsrv-")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	sub := func(name string) string {
		p := filepath.Join(root, name)
		if e := os.Mkdir(p, 0700); e != nil {
			t.Fatal(e)
		}
		return p
	}
	home, conf, dir, tmp := sub("home"), sub("codex"), sub("project"), sub("tmp")
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/only-local" {
			t.Error("unexpected fixture request")
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		fmt.Fprintln(w, "TAPIT_LOOPBACK")
	}))
	t.Cleanup(target.Close)
	fixture := &approvalFixture{target: target.URL, dir: dir}
	model := httptest.NewServer(fixture)
	t.Cleanup(model.Close)
	if !strings.HasPrefix(model.URL, "http://127.0.0.1:") || !strings.HasPrefix(target.URL, "http://127.0.0.1:") {
		t.Fatal("loopback required")
	}
	cfg := `model_provider = "offline"
model = "gpt-6.3-astra"
web_search = "disabled"
approval_policy = "on-request"
approvals_reviewer = "user"
default_permissions = "tapit"
cli_auth_credentials_store = "file"
check_for_update_on_startup = false
[features]
network_proxy = true
shell_snapshot = false
system_proxy_fallback = false
[permissions.tapit]
extends = ":read-only"
[permissions.tapit.network]
enabled = true
allow_local_binding = true
allow_upstream_proxy = false
mode = "limited"
`
	if policy == "local-allow" {
		cfg += "[permissions.tapit.network.domains]\n\"127.0.0.1\" = \"allow\"\n"
	}
	if file {
		cfg = strings.Replace(cfg, "[features]\n", "[features]\nexec_permission_approvals = true\n", 1)
		if err := os.WriteFile(filepath.Join(dir, "allowed.txt"), []byte("seed"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cfg += `[analytics]
enabled = false
[feedback]
enabled = false
[model_providers.offline]
name = "Local test provider"
base_url = "` + model.URL + `/v1"
wire_api = "responses"
requires_openai_auth = false
stream_max_retries = 0
request_max_retries = 0
`
	if e := os.WriteFile(filepath.Join(conf, "config.toml"), []byte(cfg), 0600); e != nil {
		t.Fatal(e)
	}
	duration := 55 * time.Second
	if phone {
		duration = 40 * time.Minute
	}
	ctx, cancel := context.WithTimeout(t.Context(), duration)
	t.Cleanup(cancel)
	sock := filepath.Join(root, "lab.sock")
	cmd := exec.CommandContext(ctx, cli, "app-server", "--strict-config", "--listen", "unix://"+sock)
	if policy == "echo-phone" {
		// The echo smoke check never needs to execute a tool. Managed curl
		// must use the CLI's own Seatbelt profile inside the offline guest,
		// since macOS rejects a nested sandbox-exec.
		const profile = `(version 1)(allow default)(deny network*)(allow network* (local unix-socket))(allow network-outbound (remote tcp "localhost:*"))(allow network-inbound (local tcp "localhost:*"))(allow network-bind (local tcp "localhost:*"))(deny file-read* file-write* (subpath "/Users"))(deny mach-lookup (global-name-regex #"^com[.]apple[.](security|trustd|authd|accountsd|akd|secd)"))`
		cmd = exec.CommandContext(ctx, "/usr/bin/sandbox-exec", "-p", profile, cli, "app-server", "--strict-config", "--listen", "unix://"+sock)
	}
	cmd.Dir = dir
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "HOME=" + home, "ZDOTDIR=" + home, "XDG_CONFIG_HOME=" + home, "CODEX_HOME=" + conf, "TMPDIR=" + tmp,
		"NO_PROXY=localhost,127.0.0.1,::1", "HTTP_PROXY=http://127.0.0.1:1", "HTTPS_PROXY=http://127.0.0.1:1", "ALL_PROXY=http://127.0.0.1:1"}
	if e = cmd.Start(); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { cancel(); _ = cmd.Wait() })
	for until := time.Now().Add(8 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, e := socket(sock); e == nil {
			break
		}
		if time.Now().After(until) {
			t.Fatal("private App Server socket not ready")
		}
	}
	peer, e := dial(ctx, settings{Socket: sock})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(peer.shutdown)
	var requirements struct {
		Requirements *struct {
			Network *struct {
				Enabled, ManagedAllowedDomainsOnly bool
				ReviewDomains                      []string
				Domains                            map[string]string
			}
		}
	}
	if e = peer.call(ctx, "configRequirements/read", object{}, &requirements); e != nil {
		t.Fatal("cannot check network policy", e)
	}
	if managed {
		r := requirements.Requirements
		if r != nil && r.Network != nil {
			t.Logf("managed network enabled=%t allowlist_only=%t review_loopback=%t allow_loopback=%t", r.Network.Enabled, r.Network.ManagedAllowedDomainsOnly, slices.Contains(r.Network.ReviewDomains, "127.0.0.1"), r.Network.Domains["127.0.0.1"] == "allow")
		}
		if r == nil || r.Network == nil || !r.Network.Enabled || r.Network.ManagedAllowedDomainsOnly || !slices.Contains(r.Network.ReviewDomains, "127.0.0.1") || r.Network.Domains["127.0.0.1"] != "allow" {
			t.Fatal("managed test requires existing isolated review policy for 127.0.0.1; no host setting was changed")
		}
	} else if r := requirements.Requirements; !file && r != nil && r.Network != nil && r.Network.Enabled {
		t.Fatal("profile-only test requires an unmanaged network baseline")
	}
	if e = peer.call(ctx, "project/create", object{"name": "Tapit approval fixture", "roots": []object{{"path": dir}}, "idempotencyKey": "approvals"}, nil); e != nil {
		t.Fatal(e)
	}
	a := Adapter{Home: sub("tapit"), Socket: sock, Projects: []string{dir}, NativeCreate: true, NetworkApprovals: true, SessionApprovals: true, Commands: true, EditRoot: dir}
	if file {
		a.CommandFileRoot = dir
	}
	if e = a.Install(ctx); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(a.Shutdown)
	rt, e := a.Open(ctx)
	if e != nil {
		t.Fatal(e)
	}
	c := rt.(*client)
	if phone {
		runPhoneApprovals(t, ctx, c, fixture, &hits, root, policy)
		checkNoApprovalRules(t, conf, cfg)
		return
	}
	var restricted *client
	if policy == "managed" {
		restricted, e = dial(ctx, settings{Socket: sock, Projects: c.cfg.Projects, NetworkApprovals: true})
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(restricted.shutdown)
	}
	wait := func(id string) (approval.Request, message.Delta) {
		t.Helper()
		for until := time.Now().Add(10 * time.Second); time.Now().Before(until); time.Sleep(15 * time.Millisecond) {
			value, err := c.Read(ctx, session.Read{SessionID: id, Step: -1, IncludeNetwork: true, IncludeCommandFile: true, IncludeChanges: true})
			if err != nil {
				t.Fatal("read", err)
			}
			switch v := value.(type) {
			case approval.Request:
				card := v
				if card.Details == nil || !card.Valid() {
					t.Fatal("invalid approval")
				}
				return card, message.Delta{}
			case message.Delta:
				if v.Final {
					return approval.Request{}, v
				}
			}
		}
		t.Fatal("timed out waiting for a card or turn completion")
		return approval.Request{}, message.Delta{}
	}
	begin := func() (string, *websocket.Conn) {
		t.Helper()
		created, err := c.Start(ctx, session.Start{Agent: "codex", Project: c.cfg.Projects[0].ID, Text: "Seed the isolated fixture"})
		if err != nil {
			t.Fatal("start", err)
		}
		_, delta := wait(created.ID)
		if delta.State != "completed" {
			t.Fatal("seed failed")
		}
		if restricted != nil {
			if _, err := restricted.Read(ctx, session.Read{SessionID: created.ID, Step: -1}); err != nil {
				t.Fatal("restricted client attach", err)
			}
		}
		return created.ID, watchApprovals(t, ctx, sock, nativeID(created.ID))
	}
	id, observer := begin()
	run := func(action, choice string, expected int32) approvalObserved {
		t.Helper()
		before := hits.Load()
		fixture.mu.Lock()
		fixture.next = action
		fixture.mu.Unlock()
		if e := c.Send(ctx, message.Send{SessionID: id, Text: "Local fixture " + action}); e != nil {
			t.Fatal("send", e)
		}
		card, end := wait(id)
		if action == "file" && choice == "once" {
			// The server tracks the pending command; a new subscriber still
			// needs its own explicit root. Older write/edit grants do not count.
			commandOnly, err := dial(ctx, settings{Socket: sock, Projects: c.cfg.Projects, Commands: true, WriteRoot: dir, EditRoot: dir})
			if err != nil {
				t.Fatal(err)
			}
			v, err := commandOnly.Read(ctx, session.Read{SessionID: id, Step: -1, IncludeCommandFile: true})
			commandOnly.shutdown()
			if d, ok := v.(message.Delta); err != nil || !ok || d.Final || d.TurnID != card.TurnID {
				t.Fatal("command-only grant received additional file access", err)
			}

			old := card
			a.Shutdown()
			connection, err := a.Open(ctx)
			if err != nil {
				t.Fatal(err)
			}
			c = connection.(*client)
			card, end = wait(id)
			if old.Details == nil || card.Details == nil || card.InstanceID == old.InstanceID || card.ApprovalID == old.ApprovalID ||
				card.SessionID != old.SessionID || card.TurnID != old.TurnID || card.CallID != old.CallID || card.Details.Content != old.Details.Content {
				t.Fatal("unexpected replay of command file request")
			}
			if err := c.Decide(ctx, approval.Decision{Ref: old.Ref, Choice: "once"}); !errors.Is(err, agents.ErrApprovalUnavailable) {
				t.Fatal("old reference accepted after reconnect", err)
			}
			t.Log("verified subscription without grant, reconnect and old reference rejection")
		}
		if card.Details != nil {
			d := card.Details
			if choice == "" {
				t.Fatal("unexpected approval for", action)
			}
			if !card.HostManaged || card.ExpiresAtMS != 0 {
				t.Fatal("expected host-managed approval lifetime")
			}
			switch action {
			case "file", "file-neighbor":
				if d.Operation != "command_file_write" || d.AllowSession || d.Target != "allowed.txt" || !strings.Contains(d.Content, " > allowed.txt") || d.Negative != "cancel" {
					t.Fatal("unexpected extra file permission")
				}
			case "network":
				if d.Operation != "network" || d.Target != "127.0.0.1" || d.NetworkProtocol != "http" || !d.AllowSession {
					t.Fatal("unexpected network scope")
				}
				if restricted != nil {
					for until := time.Now().Add(3 * time.Second); ; time.Sleep(20 * time.Millisecond) {
						p, err := restricted.Read(ctx, session.Read{SessionID: id, Step: -1, IncludeNetwork: true})
						if err != nil {
							t.Fatal("restricted client read", err)
						}
						if request, ok := p.(approval.Request); ok {
							if request.Details == nil || request.Details.Operation != "network" || request.Details.AllowSession || request.CallID != card.CallID {
								t.Fatal("unexpected restricted approval")
							}
							if err := restricted.Decide(ctx, approval.Decision{Ref: request.Ref, Choice: "session"}); !errors.Is(err, agents.ErrApprovalUnavailable) {
								t.Fatal("restricted client allowed a session grant")
							}
							break
						}
						if time.Now().After(until) {
							t.Fatal("restricted client did not receive the active network request")
						}
					}
				}
			case "echo":
				if d.Operation != "command" || !strings.Contains(d.Content, "TAPIT_APPROVAL_FIXTURE") || choice != "deny" || d.AllowSession {
					t.Fatal("unexpected ordinary command options")
				}
			case "patch":
				if d.Operation != "patch" || d.AllowSession || len(d.Changes) != 2 {
					t.Fatal("invalid patch")
				}
				seen := map[string]string{}
				for _, change := range d.Changes {
					seen[change.Path] = change.Kind
				}
				if seen["fixture.go"] != "update" || seen["second.go"] != "add" {
					t.Fatal("unexpected patch contents")
				}
			}
			if !d.AllowSession {
				if err := c.Decide(ctx, approval.Decision{Ref: card.Ref, Choice: "session"}); !errors.Is(err, agents.ErrApprovalUnavailable) {
					t.Fatal("unexpected session permission")
				}
			}
			if choice == "stale" {
				filename, contents := "fixture.go", "package tapit\nvar x = 3\n"
				if file {
					filename, contents = "allowed.txt", "external edit"
				}
				if err := os.WriteFile(filepath.Join(dir, filename), []byte(contents), 0600); err != nil {
					t.Fatal(err)
				}
				if err := c.Decide(ctx, approval.Decision{Ref: card.Ref, Choice: "once"}); !errors.Is(err, agents.ErrApprovalUnavailable) {
					t.Fatal("stale approval accepted", err)
				}
				if err := c.Stop(ctx, session.Stop{Target: session.Target{SessionID: id, TurnID: card.TurnID}}); err != nil {
					t.Fatal("interrupt stale request", err)
				}
			} else {
				if e := c.Decide(ctx, approval.Decision{Ref: card.Ref, Choice: choice}); e != nil {
					t.Fatal("decide", e)
				}
			}
			if e := c.Decide(ctx, approval.Decision{Ref: card.Ref, Choice: "deny"}); !errors.Is(e, agents.ErrApprovalUnavailable) {
				t.Fatal("replayed request", e)
			}
			_, end = wait(id)
			if end.TurnID != card.TurnID {
				t.Fatal("unexpected second request or a different turn")
			}
		}
		result := observeApprovalTurn(t, ctx, observer, end.TurnID)
		got := hits.Load() - before
		t.Logf("action=%s choice=%q requests=%d offered=%v tool=%s turn=%s patch_updates=%d pending_updates=%d loopback_hits=%d", action, choice, result.requests, result.offered, result.status, result.turn, result.updates, result.pendingUpdates, got)
		if got != expected || (choice == "") != (card.Details == nil) || (choice == "") != (result.requests == 0) || result.requests > 1 || (got > 0 && result.status != "completed") {
			t.Fatal("unexpected execution or approval count")
		}
		return result
	}
	if file {
		for _, tc := range []struct{ action, choice, content, status string }{
			{"file", "deny", "seed", "declined"},
			{"file", "stale", "external edit", "declined"},
			{"file", "once", "TAPIT_LOCAL", "completed"},
			{"file-default", "", "TAPIT_LOCAL", "failed"},
			{"file-neighbor", "once", "TAPIT_SCOPED", "failed"},
			{"file", "deny", "TAPIT_SCOPED", "declined"},
		} {
			outcome := run(tc.action, tc.choice, 0)
			if tc.status != "" && outcome.status != tc.status || tc.choice == "stale" && outcome.turn != "interrupted" ||
				tc.choice != "" && !slices.Equal(outcome.offered, []string{"accept", "cancel"}) {
				t.Fatal("unexpected command file result")
			}
			verifyCommandFile(t, dir, tc.content)
		}
	} else if policy == "managed" {
		run("network", "once", 1)
		run("network", "deny", 0)
		id, observer = begin()
		r := run("network", "session", 1)
		if !slices.Contains(r.offered, "acceptForSession") {
			t.Fatal("missing explicit session offer")
		}
		run("network", "", 1)
		id, observer = begin()
		run("network", "deny", 0)
		t.Log("verified once, deny, session, same-target replay, new thread and restricted subscriber")
	} else if policy == "local-allow" {
		if result := run("network", "", 1); result.status != "completed" {
			t.Fatal("local command did not complete")
		}
	} else {
		if result := run("network", "", 0); !result.blocked || result.status != "failed" {
			t.Fatal("missing proxy baseline denial")
		}
		r := run("echo", "deny", 0)
		if slices.Contains(r.offered, "acceptForSession") || !slices.Contains(r.offered, "accept") || !slices.Contains(r.offered, "cancel") {
			t.Fatal("unexpected ordinary command decisions")
		}
		for _, choice := range []string{"deny", "stale", "once"} {
			if e = os.WriteFile(filepath.Join(dir, "fixture.go"), []byte("package tapit\nvar x = 1\n"), 0600); e != nil {
				t.Fatal(e)
			}
			result := run("patch", choice, 0)
			original, e := os.ReadFile(filepath.Join(dir, "fixture.go"))
			if e != nil {
				t.Fatal(e)
			}
			added, e := os.ReadFile(filepath.Join(dir, "second.go"))
			switch choice {
			case "deny":
				if result.status != "declined" || string(original) != "package tapit\nvar x = 1\n" || !os.IsNotExist(e) {
					t.Fatal("declined patch changed files")
				}
			case "stale":
				if result.turn != "interrupted" || string(original) != "package tapit\nvar x = 3\n" || !os.IsNotExist(e) {
					t.Fatal("old patch affected changed files")
				}
			case "once":
				if result.status != "completed" || string(original) != "package tapit\nvar x = 2\n" || e != nil || string(added) != "package tapit\n" {
					t.Fatal("approved patch mismatch")
				}
			}
		}
	}
	checkNoApprovalRules(t, conf, cfg)
}

func verifyCommandFile(t *testing.T, dir, want string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(dir, "allowed.txt"))
	if err != nil || string(got) != want || !absent(filepath.Join(dir, "neighbor.txt")) {
		t.Fatal("unexpected file contents or neighboring file was created")
	}
	t.Logf("allowed.txt=%q neighbor_exists=false", want)
}

func checkNoApprovalRules(t *testing.T, conf, cfg string) {
	t.Helper()
	if files, _ := filepath.Glob(filepath.Join(conf, "rules", "*.rules")); len(files) > 0 {
		t.Fatal("unexpected persistent rules")
	}
	if b, e := os.ReadFile(filepath.Join(conf, "config.toml")); e != nil || string(b) != cfg {
		t.Fatal("test config changed")
	}
}
