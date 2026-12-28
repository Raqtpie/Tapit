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
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tapit/internal/agents"
	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/question"
	"tapit/protocol/session"
)

// Use the official local engine; only the loopback model output is scripted.
// The server generates both the typed async item and the blocking approval.
func TestIsolatedCodexDecisionRecovery(t *testing.T) {
	cli := os.Getenv("TAPIT_CODEX_DECISION_CLI")
	if cli == "" {
		t.Skip("set TAPIT_CODEX_DECISION_CLI for the isolated App Server decision test")
	}
	if !filepath.IsAbs(cli) {
		t.Fatal("expected absolute CLI path")
	}
	for _, answered := range []int{0, 1, 2} {
		t.Run(fmt.Sprintf("peerAnswers%d", answered), func(t *testing.T) {
			runDecisionRecovery(t, cli, answered)
		})
	}
}

func runDecisionRecovery(t *testing.T, cli string, answered int) {
	base, err := os.MkdirTemp("/private/tmp", "tapit-ask-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	dir := func(name string) string {
		path := filepath.Join(base, name)
		if e := os.Mkdir(path, 0700); e != nil {
			t.Fatal(e)
		}
		return path
	}
	home, conf, projectDir, tmp := dir("home"), dir("codex"), dir("project"), dir("tmp")
	ctx, cancel := context.WithTimeout(t.Context(), 24*time.Second)
	var seq atomic.Int32
	showPatch, afterPatch, complete := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var observed atomic.Bool
	const followUp = "TAPIT_FOLLOW_UP_AFTER_ANSWER"
	var steered atomic.Bool
	// A follow-up model request must contain exactly the requested answers.
	expected := []asyncReply{
		{ID: `["request_user_input_async","choice",0]`, Question: "Format?", Answer: "JSON"},
		{ID: `["request_user_input_async","choice",1]`, Question: "Color?", Answer: "Ocean"},
	}
	if answered > 0 {
		expected[0].Answer = "Text"
	}
	if answered > 1 {
		expected[1].Answer = "Green"
	}
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/responses" {
			http.NotFound(w, r)
			return
		}
		step := seq.Add(1)
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		var req struct {
			Input []struct {
				Role    string
				Content []struct{ Text string }
			}
		}
		_ = json.Unmarshal(raw, &req)
		var got []asyncReply
		followUps := 0
		for _, in := range req.Input {
			if in.Role != "user" {
				continue
			}
			for _, line := range in.Content {
				text := strings.TrimSpace(line.Text)
				if text == followUp {
					followUps++
				}
				if strings.HasPrefix(text, beginReplies) && strings.HasSuffix(text, endReplies) {
					var rows []asyncReply
					if json.Unmarshal([]byte(text[len(beginReplies):len(text)-len(endReplies)]), &rows) == nil {
						got = append(got, rows...)
					}
				}
			}
		}
		if reflect.DeepEqual(got, expected) {
			observed.Store(true)
			if followUps == 1 {
				steered.Store(true)
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(kind string, fields object) {
			fields["type"] = kind
			b, _ := json.Marshal(fields)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, b)
		}
		id := fmt.Sprintf("item_%d", step)
		it := object{"type": "message", "role": "assistant", "id": id, "content": []object{{"type": "output_text", "text": "Done"}}}
		switch step {
		case 1:
			it = object{"id": id, "type": "function_call", "name": "request_user_input_async", "call_id": "choice", "arguments": `{"questions":[{"title":"Format?","options":["Text","JSON"]},{"title":"Color?","options":["Green","Red"]}]}`}
		case 2:
			select {
			case <-showPatch:
			case <-ctx.Done():
				return
			}
			it = object{"id": id, "type": "custom_tool_call", "name": "apply_patch", "call_id": "patch", "input": "*** Begin Patch\n*** Add File: ask.txt\n+TAPIT_OFFLINE\n*** End Patch\n"}
		case 3:
			close(afterPatch)
			select {
			case <-complete:
			case <-ctx.Done():
				return
			}
		}
		send("response.created", object{"response": object{"id": id, "status": "in_progress"}})
		send("response.output_item.added", object{"item": it, "output_index": 0})
		send("response.output_item.done", object{"item": it, "output_index": 0})
		send("response.completed", object{"response": object{"id": id, "status": "completed", "output": []object{it}}})
	}))
	t.Cleanup(model.Close)
	t.Cleanup(cancel)
	if !strings.HasPrefix(model.URL, "http://127.0.0.1:") {
		t.Fatal("loopback only")
	}
	config := `model_provider = "offline"
model = "gpt-6.3-astra"
web_search = "disabled"
approval_policy = "on-request"
approvals_reviewer = "user"
default_permissions = ":read-only"
cli_auth_credentials_store = "file"
check_for_update_on_startup = false
[features]
default_mode_request_user_input = true
send_message_to_user_async = true
defer_async_user_messaging = false
shell_snapshot = false
system_proxy_fallback = false
[analytics]
enabled = false
[feedback]
enabled = false
[model_providers.offline]
name = "Tapit local decision fixture"
base_url = "` + model.URL + `/v1"
wire_api = "responses"
requires_openai_auth = false
stream_max_retries = 0
request_max_retries = 0
`
	if err := os.WriteFile(filepath.Join(conf, "config.toml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(base, "app.sock")
	policy := fmt.Sprintf(`(version 1)(allow default)(deny network*)(allow network* (local unix-socket))(allow network-outbound (remote tcp "localhost:%d"))(deny file-read* file-write* (subpath "/Users"))(deny mach-lookup (global-name-regex #"^com[.]apple[.](security|trustd|authd|accountsd|akd|secd)"))`, model.Listener.Addr().(*net.TCPAddr).Port)
	cmd := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", "-p", policy, cli, "app-server", "--strict-config", "--listen", "unix://"+sock)
	cmd.Dir = projectDir
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "HOME=" + home, "CODEX_HOME=" + conf, "TMPDIR=" + tmp, "XDG_CONFIG_HOME=" + home}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); _ = cmd.Wait() })
	wait := func(name string, ok func() bool) {
		t.Helper()
		for until := time.Now().Add(4 * time.Second); time.Now().Before(until); time.Sleep(15 * time.Millisecond) {
			if ok() {
				return
			}
		}
		t.Fatal("timeout waiting for", name)
	}
	wait("private socket", func() bool { _, err := socket(sock); return err == nil })
	peer, e := dial(ctx, settings{Socket: sock})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(peer.shutdown)
	call := func(method string, params object) {
		t.Helper()
		if err := peer.call(ctx, method, params, nil); err != nil {
			t.Fatal(method, err)
		}
	}
	call("project/create", object{"name": "Test", "roots": []object{{"path": projectDir}}, "idempotencyKey": "decision"})
	a := Adapter{Home: dir("tapit"), Socket: sock, Projects: []string{projectDir}, NativeCreate: true, WriteRoot: projectDir}
	if e := a.Install(ctx); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(a.Shutdown)
	open := func() *client {
		r, e := a.Open(ctx)
		if e != nil {
			t.Fatal(e)
		}
		return r.(*client)
	}
	c := open()
	s, e := c.Start(ctx, session.Start{Agent: "codex", Project: c.cfg.Projects[0].ID, Text: "Synthetic decision recovery"})
	if e != nil {
		t.Fatal(e)
	}
	id := nativeID(s.ID)
	call("thread/resume", object{"threadId": id, "excludeTurns": true})
	read := func() any {
		t.Helper()
		p, e := c.Read(ctx, session.Read{SessionID: s.ID, Step: -1, IncludeQuestion: true})
		if e != nil {
			t.Fatal(e)
		}
		return p
	}
	var old, live question.Request
	wait("async questions", func() bool { var ok bool; old, ok = read().(question.Request); return ok && len(old.Questions) == 2 })
	close(showPatch)
	var gate, now approval.Request
	wait("file approval", func() bool { var ok bool; gate, ok = read().(approval.Request); return ok })
	a.Shutdown()
	if answered != 0 {
		data, _ := json.Marshal(expected[:answered])
		call("turn/steer", object{"threadId": id, "expectedTurnId": old.TurnID, "input": []object{{"type": "text", "text": beginReplies + "\n" + string(data) + "\n" + endReplies + "\n", "text_elements": []any{}}}})
	}
	c = open()
	wait("replayed approval", func() bool { var ok bool; now, ok = read().(approval.Request); return ok })
	if now.CallID != gate.CallID || now.TurnID != old.TurnID || now.InstanceID == gate.InstanceID {
		t.Fatal("unexpected approval replay")
	}
	if e := c.Decide(ctx, approval.Decision{Ref: gate.Ref, Choice: "deny"}); !errors.Is(e, agents.ErrApprovalUnavailable) {
		t.Fatal("old approval eligible", e)
	}
	if e := c.Decide(ctx, approval.Decision{Ref: now.Ref, Choice: "deny"}); e != nil {
		t.Fatal(e)
	}
	select {
	case <-afterPatch:
	case <-time.After(4 * time.Second):
		t.Fatal("no follow-up after rejecting patch")
	}
	if !absent(filepath.Join(projectDir, "ask.txt")) {
		t.Fatal("declined patch applied")
	}
	answers := []question.Response{{ID: "0", Selected: []int{1}}, {ID: "1", Selected: []int{}, Custom: "Ocean"}}
	if e := c.Answer(ctx, question.Answer{Ref: old.Ref, Answers: answers}); !errors.Is(e, agents.ErrQuestionUnavailable) {
		t.Fatal("old question eligible", e)
	}
	if answered < 2 {
		wait("remaining unanswered questions", func() bool {
			var ok bool
			live, ok = read().(question.Request)
			return ok && len(live.Questions) == 2-answered
		})
		if live.InstanceID == old.InstanceID || live.QuestionID == old.QuestionID || old.TurnID != live.TurnID || old.CallID != live.CallID || !reflect.DeepEqual(old.Questions[answered:], live.Questions) {
			t.Fatal("question identity or order changed")
		}
		v := question.Answer{Ref: live.Ref, Answers: answers[answered:]}
		if e := c.Answer(ctx, v); e != nil {
			t.Fatal("submit", e)
		}
		if e := c.Answer(ctx, v); !errors.Is(e, agents.ErrQuestionUnavailable) {
			t.Fatal("duplicate answer eligible", e)
		}
	} else if _, ok := read().(question.Request); ok {
		t.Fatal("fully answered item revived")
	}
	if err := c.Steer(ctx, message.Steer{SessionID: s.ID, TurnID: old.TurnID, Text: followUp}); err != nil {
		t.Fatal("steer after answered question", err)
	}
	close(complete)
	wait("completed turn", func() bool {
		v, ok := read().(message.Delta)
		return ok && v.Final && v.State == "completed" && v.TurnID == old.TurnID
	})
	if !observed.Load() {
		t.Fatal("combined answers missing from native follow-up model input")
	}
	if !steered.Load() {
		t.Fatal("expected one follow-up alongside the answers in the same turn")
	}
	t.Logf("one turn, peer answered %d / 2, restored %d, exact submitted answers confirmed", answered, 2-answered)
}
