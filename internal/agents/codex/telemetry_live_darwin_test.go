package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tapit/protocol"
	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

// The real local App Server talks only to a scripted loopback model. Its
// temporary home, Git project, and socket are private. A macOS sandbox also
// denies access to user homes, login services and external networks.
func isolatedTurnServer(t *testing.T, option, permissions string, handler http.Handler) (context.Context, *client) {
	t.Helper()
	return isolatedTurnServerWithin(t, option, permissions, handler, 25*time.Second)
}

func isolatedTurnServerWithin(t *testing.T, option, permissions string, handler http.Handler, lifetime time.Duration) (context.Context, *client) {
	t.Helper()
	cli := os.Getenv(option)
	if cli == "" {
		t.Skipf("set %s to the absolute path of the official local Codex CLI", option)
	}
	if !filepath.IsAbs(cli) {
		t.Fatal("absolute CLI required")
	}
	root, err := os.MkdirTemp("/private/tmp", "tapit-telemetry-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	sub := func(name string) string {
		p := filepath.Join(root, name)
		if e := os.Mkdir(p, 0700); e != nil {
			t.Fatal(e)
		}
		return p
	}
	home, conf, dir, tmp := sub("home"), sub("conf"), sub("project"), sub("tmp")
	if err = os.WriteFile(filepath.Join(dir, "fixture.go"), []byte("package tapit\nvar x = 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git := func(arg ...string) {
		t.Helper()
		g := exec.Command("git", arg...)
		g.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_ALLOW_PROTOCOL=", "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.invalid", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.invalid"}
		g.Dir = dir
		if e := g.Run(); e != nil {
			t.Fatal(e)
		}
	}
	git("init", "-q", "--initial-branch=main")
	git("add", "fixture.go")
	git("commit", "-qm", "initial")
	git("switch", "-qc", "isolated")
	if err = os.WriteFile(filepath.Join(dir, "before.md"), []byte("earlier commit\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "before.md")
	git("commit", "-qm", "prior change")
	ctx, cancel := context.WithTimeout(t.Context(), lifetime)
	model := httptest.NewServer(handler)
	t.Cleanup(model.Close)
	t.Cleanup(cancel)
	if !strings.HasPrefix(model.URL, "http://127.0.0.1:") {
		t.Fatal("loopback only")
	}
	cfg := `model_provider = "offline"
model = "gpt-6.3-astra"
web_search = "disabled"
approval_policy = "on-request"
approvals_reviewer = "user"
default_permissions = "` + permissions + `"
cli_auth_credentials_store = "file"
check_for_update_on_startup = false
[features]
shell_snapshot = false
system_proxy_fallback = false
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
	if err = os.WriteFile(filepath.Join(conf, "config.toml"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(root, "lab.sock")
	profile := fmt.Sprintf(`(version 1)(allow default)(deny network*)(allow network* (local unix-socket))(allow network-outbound (remote tcp "localhost:%d"))(deny file-read* file-write* (subpath "/Users"))(deny mach-lookup (global-name-regex #"^com[.]apple[.](security|trustd|authd|accountsd|akd|secd)"))`, model.Listener.Addr().(*net.TCPAddr).Port)
	cmd := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", "-p", profile, cli, "app-server", "--strict-config", "--listen", "unix://"+sock)
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "HOME=" + home, "CODEX_HOME=" + conf, "XDG_CONFIG_HOME=" + home, "ZDOTDIR=" + home, "TMPDIR=" + tmp, "NO_PROXY=localhost,127.0.0.1,::1", "HTTP_PROXY=http://127.0.0.1:1", "HTTPS_PROXY=http://127.0.0.1:1", "ALL_PROXY=http://127.0.0.1:1"}
	cmd.Dir = dir
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); _ = cmd.Wait() })
	for until := time.Now().Add(8 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err = socket(sock); err == nil {
			break
		}
		if time.Now().After(until) {
			t.Fatal("no local socket")
		}
	}
	peer, err := dial(ctx, settings{Socket: sock})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.shutdown()
	if peer.serverHome != conf {
		t.Fatal("unexpected CODEX_HOME")
	}
	var created struct{ Project nativeProject }
	if err = peer.call(ctx, "project/create", object{"name": "Tapit telemetry", "roots": []object{{"path": dir}}, "idempotencyKey": "telemetry"}, &created); err != nil {
		t.Fatal(err)
	}
	p := project{Dir: dir, Native: created.Project.ID, ID: "test-project"}
	c, err := dial(ctx, settings{Socket: sock, Projects: []project{p}, EditRoot: dir, Create: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.shutdown)
	return ctx, c
}

func TestIsolatedCodexTelemetry(t *testing.T) {
	var seq atomic.Int32
	releaseText := make(chan struct{})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/responses" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		n := seq.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(kind string, body object) {
			body["type"] = kind
			b, _ := json.Marshal(body)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, b)
			w.(http.Flusher).Flush()
		}
		id := fmt.Sprintf("item_%d", n)
		send("response.created", object{"response": object{"id": id, "status": "in_progress"}})
		var out []object
		if n == 1 {
			note := object{"type": "reasoning", "id": "rs_1", "summary": []object{{"type": "summary_text", "text": "Reviewing changes."}}}
			send("response.output_item.added", object{"item": object{"type": "reasoning", "id": "rs_1", "summary": []object{}}, "output_index": 0})
			send("response.reasoning_summary_part.added", object{"item_id": "rs_1", "summary_index": 0, "part": object{"type": "summary_text", "text": ""}})
			send("response.reasoning_summary_text.delta", object{"item_id": "rs_1", "summary_index": 0, "delta": "Reviewing changes."})
			send("response.output_item.done", object{"item": note, "output_index": 0})
			out = append(out, note)
		}
		it := object{"type": "message", "role": "assistant", "id": id, "content": []object{{"type": "output_text", "text": "Done"}}}
		switch n {
		case 1:
			it = object{"type": "function_call", "name": "exec_command", "id": id, "call_id": "read", "arguments": `{"cmd":"cat fixture.go","login":false}`}
		case 2:
			it = object{"id": id, "type": "custom_tool_call", "name": "apply_patch", "call_id": "patch", "input": approvalPatch}
		}
		if n == 3 {
			send("response.output_item.added", object{"item": object{"type": "message", "role": "assistant", "id": id, "content": []object{}}, "output_index": 0})
			send("response.output_text.delta", object{"item_id": id, "output_index": 0, "content_index": 0, "delta": "Do"})
			select {
			case <-releaseText:
			case <-r.Context().Done():
				return
			}
			send("response.output_text.delta", object{"item_id": id, "output_index": 0, "content_index": 0, "delta": "ne"})
		} else {
			send("response.output_item.added", object{"item": it, "output_index": len(out)})
		}
		send("response.output_item.done", object{"item": it, "output_index": len(out)})
		out = append(out, it)
		send("response.completed", object{"response": object{"id": id, "status": "completed", "output": out, "usage": object{"input_tokens": 100 + n, "output_tokens": 20, "total_tokens": 120 + n, "input_tokens_details": object{"cached_tokens": 15}, "output_tokens_details": object{"reasoning_tokens": 10}}}})
	})
	ctx, c := isolatedTurnServer(t, "TAPIT_CODEX_TELEMETRY_CLI", ":workspace", handler)
	info, err := c.Start(ctx, session.Start{Agent: "codex", Project: c.cfg.Projects[0].ID, Text: "Synthetic telemetry fixture"})
	if err != nil {
		t.Fatal(err)
	}
	id := nativeID(info.ID)
	c.mu.Lock()
	turnID := c.states[id].turnID
	c.mu.Unlock()
	q := protocol.StepsRead{SessionID: prefix + id, TurnID: turnID}
	change := protocol.ChangesRead{SessionID: q.SessionID, Scope: "turn", TurnID: turnID}
	var released, approved bool
	// macOS can refuse a nested sandbox. Allow only the two known fixture
	// edits, and verify the pending request has not published a diff.
stream:
	for {
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		value, err := c.Read(ctx, session.Read{SessionID: q.SessionID, Step: -1, IncludeChanges: true})
		if err != nil {
			t.Fatal("stream", err)
		}
		switch v := value.(type) {
		case approval.Request:
			if approved || v.Details == nil || v.Details.Operation != "patch" || len(v.Details.Changes) != 2 ||
				v.Details.Changes[0].Path != "fixture.go" || v.Details.Changes[1].Path != "second.go" ||
				v.Details.Changes[0].Diff != "@@ -1,2 +1,2 @@\n package tapit\n-var x = 1\n+var x = 2\n" ||
				v.Details.Changes[1].Diff != "package tapit\n" {
				t.Fatal("unexpected fixture approval")
			}
			steps, err := c.Steps(ctx, q)
			if err != nil || len(steps.Steps) != 3 || steps.Steps[2].Status != "running" {
				t.Fatal("live tool step missing", err)
			}
			if files, e := c.Changes(ctx, change); e != nil || len(files.Files) != 0 {
				t.Fatal("pending edit surfaced", e)
			}
			if err = c.Decide(ctx, approval.Decision{Ref: v.Ref, Choice: "once"}); err != nil {
				t.Fatal(err)
			}
			approved = true
		case message.Delta:
			if !released && v.Text == "Do" && !v.Final {
				close(releaseText)
				released = true
			}
			if v.Final {
				if v.State != "completed" || v.Text != "Done" || !released {
					t.Fatal("incorrect final stream")
				}
				break stream
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	check := func(c *client) {
		t.Helper()
		page, err := c.Steps(ctx, q)
		if err != nil || !page.Valid() || len(page.Steps) != 3 {
			t.Fatal("missing steps", err)
		}
		steps := page.Steps
		if steps[0].Type != "summary" || steps[0].Summary != "Reviewing changes." ||
			steps[1].Tool != "command" && steps[1].Tool != "read" || steps[1].DurationMS == nil || steps[1].Status == "running" ||
			steps[2].Tool != "edit" || steps[2].Status != "completed" {
			t.Fatal("wrong mapped steps")
		}
		files, err := c.Changes(ctx, change)
		if err != nil || !files.Valid() || len(files.Files) != 2 ||
			files.Files[0].Path != "fixture.go" || files.Files[0].Add == nil || *files.Files[0].Add != 1 || files.Files[0].Del == nil || *files.Files[0].Del != 1 ||
			files.Files[1].Path != "second.go" || files.Files[1].Add == nil || *files.Files[1].Add != 1 {
			t.Fatal("wrong native turn changes", err)
		}
	}
	check(c)
	usage, err := c.Context(ctx, protocol.ContextRead{SessionID: q.SessionID})
	if err != nil || usage.UsedTokens == nil || *usage.UsedTokens != 123 || usage.LimitTokens == nil || *usage.LimitTokens <= 0 {
		t.Fatal("wrong last context", err)
	}
	branch, err := c.Changes(ctx, protocol.ChangesRead{SessionID: q.SessionID, Scope: "branch"})
	if err != nil || branch.Scope != "branch" || branch.Branch != "isolated" || len(branch.Files) != 3 || branch.Files[0].Path != "before.md" {
		t.Fatal("wrong Git branch changes", err)
	}
	c.shutdown()
	resumed, e := dial(ctx, c.cfg)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(resumed.shutdown)
	check(resumed)
	t.Logf("observed intermediate text, summary and 2 tools, %d/%d tokens, 2 turn files, %d branch files; full readback matched", *usage.UsedTokens, *usage.LimitTokens, len(branch.Files))
}
