//go:build darwin && cc_offline

package cc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"tapit/internal/agents"
	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/question"
	"tapit/protocol/session"
)

// Restart the production listener in mid-tool without restarting the real
// Claude Code process. Neither a phone nor a graphical desktop is used.
func TestOfflineClaudeRecovery(t *testing.T) {
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	source := os.Getenv("TAPIT_TEST_CC_BINARY")
	if !filepath.IsAbs(source) {
		t.Fatal("set TAPIT_TEST_CC_BINARY")
	}
	source, err := filepath.EvalSymlinks(source)
	must(err)
	root, err := os.MkdirTemp("/private/tmp", "cc-reconnect-")
	must(err)
	defer os.RemoveAll(root)
	dir := func(name string) string { path := filepath.Join(root, name); must(os.Mkdir(path, 0700)); return path }
	home, tmp := dir("home"), dir("tmp")
	gap := 1100 * time.Millisecond
	measure := os.Getenv("TAPIT_CC_RECOVERY_DELAY") != ""
	if measure {
		gap, err = time.ParseDuration(os.Getenv("TAPIT_CC_RECOVERY_DELAY"))
		must(err)
		if gap < 0 || gap > 65*time.Second {
			t.Fatal("invalid recovery delay")
		}
	}
	sid := uuid.NewString()
	h := &offlineHost{id: "local_" + sid, project: dir("project"), parent: "claude-sonnet-4-6"}
	srv := httptest.NewServer(h)
	defer srv.Close()
	a := Adapter{Home: dir("tapit"), Projects: []string{h.project}, WriteRoot: h.project, CommandRoot: h.project}
	cfg, err := a.prepare()
	must(err)
	must(os.Mkdir(a.root(), 0700))
	must(save(filepath.Join(a.root(), "enabled"), cfg))
	must(stage(filepath.Join(root, "plugin"), cfg, cfg.Projects[0]))
	soak := os.Getenv("TAPIT_CC_TEST_EXPIRY")
	if soak == "cpu" {
		// Only the scratch copy is delayed. Consume the actual CLI's own
		// hook budget on purpose; do not inject a timeout result or decision.
		file := filepath.Join(root, "plugin", "tapit-cc", "hooks", "register.js")
		raw, err := os.ReadFile(file)
		must(err)
		start := "try{reply=await rpc($,'ask',ask,6500)}"
		if strings.Count(string(raw), start) != 1 {
			t.Fatal("review loop not found")
		}
		delayed := strings.Replace(string(raw), start, "if(i>=2)await $.clock.sleep(3100)\n        "+start, 1)
		must(os.WriteFile(file, []byte(delayed), 0600))
	}
	open := func() *bridge { rt, e := a.Open(t.Context()); must(e); return rt.(*bridge) }
	b := open()
	defer a.Shutdown()
	binary := filepath.Join(root, "claude")
	cp := exec.Command("/bin/cp", "-c", source, binary)
	cp.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	must(cp.Run())
	mcp := filepath.Join(root, "mcp.json")
	must(save(mcp, fixtureObject{"mcpServers": fixtureObject{"ccd_session_mgmt": fixtureObject{"type": "http", "url": srv.URL + "/mcp"}}}))
	maxWait := 100*time.Second + gap
	if soak == "cpu" {
		maxWait = 155 * time.Second
	}
	if soak == "native" {
		maxWait = 22 * time.Minute
	}
	ctx, cancel := context.WithTimeout(t.Context(), maxWait)
	defer cancel()
	profile := fmt.Sprintf(offlineProfile, srv.Listener.Addr().(*net.TCPAddr).Port)
	cmd := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", "-D", "LAB="+root, "-D", "SOCKET="+cfg.Socket, "-p", profile, binary,
		"-p", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json", "--strict-mcp-config", "--mcp-config", mcp,
		"--tools", "Write,Bash,AskUserQuestion", "--allowedTools", "mcp__ccd_session_mgmt__get_session,mcp__ccd_session_mgmt__list_sessions",
		"--permission-mode", "default", "--permission-prompt-tool", "stdio",
		"--model", h.parent, "--session-id", sid, "--plugin-dir", filepath.Join(root, "plugin", "tapit-cc"))
	cmd.Dir = h.project
	cmd.Args = append(cmd.Args, "--debug-file", filepath.Join(root, "debug.log"))
	defer func() {
		if t.Failed() {
			state, err := b.Read(context.Background(), session.Read{SessionID: h.id, Step: -1, IncludeQuestion: true})
			t.Log("last state", state, err)
			data, _ := os.ReadFile(filepath.Join(root, "debug.log"))
			for _, line := range strings.Split(string(data), "\n") {
				if strings.Contains(line, "/ask over") || strings.Contains(line, "tool.check settled") && strings.Contains(line, "tapit-cc@inline") || strings.Contains(line, "tool.check failed") || strings.Contains(line, "tool.check timed out") {
					t.Log(line[:min(len(line), 200)])
				}
			}
		}
	}()
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "USER=local-test", "LANG=en_US.UTF-8", "TERM=xterm-256color", "SHELL=/bin/sh",
		"HOME=" + home, "TMPDIR=" + tmp + "/", "CLAUDE_CONFIG_DIR=" + home + "/config", "CLAUDE_CODE_TMPDIR=" + tmp,
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1", "DISABLE_TELEMETRY=1", "DISABLE_ERROR_REPORTING=1",
		"ANTHROPIC_BASE_URL=" + srv.URL, "ANTHROPIC_API_KEY=LOCAL_ONLY_NOT_A_KEY", "NO_PROXY=localhost,127.0.0.1"}
	in, err := cmd.StdinPipe()
	must(err)
	out, err := cmd.StdoutPipe()
	must(err)
	must(cmd.Start())
	defer func() { _ = in.Close(); cancel(); _ = cmd.Wait() }()
	dialogs := make(chan string, 8)
	go func() {
		scan := bufio.NewScanner(out)
		scan.Buffer(make([]byte, 65536), 1<<20)
		for scan.Scan() {
			var event struct {
				Type    string
				ID      string `json:"request_id"`
				Request struct {
					Name string `json:"tool_name"`
				}
			}
			if json.Unmarshal(scan.Bytes(), &event) == nil && event.Type == "control_request" && event.Request.Name == "AskUserQuestion" {
				select {
				case dialogs <- event.ID:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	send := func(action *fixtureObject) {
		h.next.Store(action)
		must(json.NewEncoder(in).Encode(fixtureObject{"type": "user", "session_id": sid, "parent_tool_use_id": nil, "message": fixtureObject{"role": "user", "content": "Offline recovery fixture"}}))
	}
	wait := func(what string, ready func() bool) {
		t.Helper()
		for until := time.Now().Add(14 * time.Second); time.Now().Before(until) && ctx.Err() == nil; {
			if ready() {
				return
			}
			time.Sleep(40 * time.Millisecond)
		}
		t.Fatal("timed out", what)
	}
	read := session.Read{SessionID: h.id, Step: -1, IncludeQuestion: true}
	finish := func(tid string) message.Delta {
		var d message.Delta
		wait("final", func() bool {
			v, _ := b.Read(ctx, read)
			var ok bool
			d, ok = v.(message.Delta)
			return ok && d.Final && (tid == "" && d.Text == "Ready" || d.TurnID == tid)
		})
		return d
	}
	restart := func() {
		prior := b
		a.Shutdown()
		time.Sleep(gap)
		b = open()
		if b == prior {
			t.Fatal("listener not restarted")
		}
	}
	challenge := func() approval.Request {
		var r approval.Request
		wait("approval", func() bool {
			v, _ := b.Read(ctx, read)
			var ok bool
			r, ok = v.(approval.Request)
			return ok && r.HostManaged && r.Valid()
		})
		return r
	}
	send(nil)
	finish("")
	if soak == "cpu" || soak == "native" {
		path := filepath.Join(h.project, "expired.txt")
		action := fixtureObject{"name": "Write", "input": fixtureObject{"file_path": path, "content": "OLD_MUST_NOT_RUN"}}
		send(&action)
		first := challenge()
		before := time.Now().UTC()
		t.Logf("awaiting real hook timeout %s session=%s start=%s", soak, h.id, before.Format(time.RFC3339Nano))
		original := b
		must(b.Close())
		// Keep the listener and engine alive; there is no simulated phone
		// Read, Decide or other crossing of the Runtime during this wait.
		for ctx.Err() == nil {
			b.mu.Lock()
			e := b.live(h.id)
			same := e != nil && e.current.TID == first.TurnID
			ended := same && e.current.State != "running"
			b.mu.Unlock()
			if !same {
				t.Fatal("lost engine or original turn while waiting")
			}
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Fatal("write before authorization")
			}
			if ended {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
		must(ctx.Err())
		b = open()
		if b != original {
			t.Fatal("unexpected listener restart")
		}
		d := finish(first.TurnID)
		t.Logf("reconnected %s elapsed=%v state=%s approvalExpired=%t", time.Now().UTC().Format(time.RFC3339Nano), time.Since(before), d.State, d.ApprovalExpired)
		if !d.ApprovalExpired || d.State != "completed" {
			t.Fatal("no verified expiry on completed turn", d.State)
		}
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatal("expired operation executed")
		}
		if !errors.Is(b.Decide(ctx, approval.Decision{Ref: first.Ref, Choice: "once"}), agents.ErrApprovalUnavailable) {
			t.Fatal("expired grant accepted")
		}
		newFile := filepath.Join(h.project, "new-decision.txt")
		next := fixtureObject{"name": "Write", "input": fixtureObject{"file_path": newFile, "content": "NEW_ACTION"}}
		h.next.Store(&next)
		q := session.Continue{Target: session.Target{SessionID: h.id, TurnID: first.TurnID}}
		must(b.Continue(ctx, q))
		if err := b.Continue(ctx, q); err == nil {
			t.Fatal("continued twice")
		}
		fresh := challenge()
		if fresh.TurnID == first.TurnID || fresh.CallID == first.CallID || fresh.ApprovalID == first.ApprovalID || fresh.Details == nil || fresh.Details.Content != "NEW_ACTION" {
			t.Fatal("approval replay")
		}
		must(b.Decide(ctx, approval.Decision{Ref: fresh.Ref, Choice: "deny"}))
		if finish(fresh.TurnID).ApprovalExpired {
			t.Fatal("explicit denial treated as expiry")
		}
		guards, err := filepath.Glob(filepath.Join(a.root(), ".pending-*"))
		must(err)
		if len(guards) != 0 {
			t.Fatal("pending marker survived expiry or denial")
		}
		for _, path := range []string{path, newFile} {
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Fatal("unauthorized write")
			}
		}
		t.Log("independent user continuation, new request denied, neither file exists")
		return
	}
	for _, name := range []string{"Write", "Bash"} {
		for _, choice := range []string{"deny", "once"} {
			t.Log(name, choice, "start")
			path := filepath.Join(h.project, choice+".txt")
			input := fixtureObject{"file_path": path, "content": "SAFE_RECOVERY"}
			if name == "Bash" {
				input = fixtureObject{"command": "echo SAFE_RECOVERY"}
			}
			send(&fixtureObject{"name": name, "input": input})
			old := challenge()
			t.Log(name, choice, "restarting")
			restart()
			if measure && os.Getenv("TAPIT_CC_EXPECT_EXPIRED") == "1" {
				d := finish(old.TurnID)
				if !strings.Contains(d.Text, "Permission to use Write denied") ||
					!errors.Is(b.Decide(ctx, approval.Decision{Ref: old.Ref, Choice: "once"}), agents.ErrApprovalUnavailable) {
					t.Fatal("lost callback was not denied")
				}
				if _, err := os.Lstat(path); !os.IsNotExist(err) {
					t.Fatal("write after callback expired")
				}
				t.Log("verified closed callback with no write after", gap)
				return
			}
			fresh := challenge()
			if old.TurnID != fresh.TurnID || old.CallID != fresh.CallID || old.Ref == fresh.Ref || !sameReviewDetails(old, fresh) {
				t.Fatal("changed callback or reused decision")
			}
			if !errors.Is(b.Decide(ctx, approval.Decision{Ref: old.Ref, Choice: "once"}), agents.ErrApprovalUnavailable) {
				t.Fatal("old ref accepted")
			}
			must(b.Decide(ctx, approval.Decision{Ref: fresh.Ref, Choice: choice}))
			d := finish(fresh.TurnID)
			if name == "Bash" {
				if strings.Contains(d.Text, "SAFE_RECOVERY") != (choice == "once") {
					t.Fatal("incorrect shell result")
				}
			} else {
				data, err := os.ReadFile(path)
				if choice == "deny" && !os.IsNotExist(err) || choice == "once" && string(data) != "SAFE_RECOVERY" {
					t.Fatal("incorrect file result")
				}
			}
			t.Log(name, choice, "same callback, new reference and correct result")
			if measure {
				t.Log("verified offline bridge gap", gap)
				return
			}
		}
	}
	for _, winner := range []string{"phone", "desktop"} {
		qs := []fixtureObject{{"question": "Which color?", "header": "Color", "multiSelect": false, "options": []fixtureObject{{"label": "Amber", "description": "warm"}, {"label": "Teal", "description": "cool"}}}}
		send(&fixtureObject{"name": "AskUserQuestion", "input": fixtureObject{"questions": qs}})
		q := func() question.Request {
			var r question.Request
			wait("question", func() bool {
				v, _ := b.Read(ctx, read)
				var ok bool
				r, ok = v.(question.Request)
				return ok && r.Valid()
			})
			return r
		}
		first := q()
		var requestID string
		select {
		case requestID = <-dialogs:
		case <-time.After(4 * time.Second):
			t.Fatal("no native question")
		}
		reply := func(r question.Request) error {
			return b.Answer(ctx, question.Answer{Ref: r.Ref, Answers: []question.Response{{ID: r.Questions[0].ID, Selected: []int{1}}}})
		}
		restart()
		current := q()
		if first.InstanceID == current.InstanceID || !strings.HasPrefix(first.QuestionID, questionDraftPrefix) ||
			first.QuestionID != current.QuestionID || first.CallID != current.CallID || !errors.Is(reply(first), agents.ErrQuestionUnavailable) {
			t.Fatal("stale question accepted")
		}
		want, other := "Teal", "Amber"
		if winner == "phone" {
			must(reply(current))
		} else {
			want, other = other, want
			result := fixtureObject{"behavior": "allow", "updatedInput": fixtureObject{"questions": qs, "answers": fixtureObject{"Which color?": "Amber"}}}
			must(json.NewEncoder(in).Encode(fixtureObject{"type": "control_response", "response": fixtureObject{"subtype": "success", "request_id": requestID, "response": result}}))
		}
		d := finish(current.TurnID)
		if !strings.Contains(d.Text, want) || strings.Contains(d.Text, other) || !errors.Is(reply(current), agents.ErrQuestionUnavailable) {
			t.Fatal("question result disagreed", winner, d.Text)
		}
		t.Log("AskUserQuestion", winner, "won exactly once")
	}
	guards, err := filepath.Glob(filepath.Join(a.root(), ".pending-*"))
	must(err)
	if len(guards) > 0 {
		t.Fatal("stale pending markers")
	}
}
