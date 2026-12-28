//go:build darwin && codex_soak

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
	"tapit/protocol/session"
)

// Only the non-interactive provider is a fixture. The monitor subscribes at
// the host, like an open desktop; the entire Tapit connection is closed.
func TestCodexApprovalOfflineSoak(t *testing.T) {
	cli, out, kind := os.Getenv("TAPIT_SOAK_CLI"), os.Getenv("TAPIT_SOAK_OUT"), os.Getenv("TAPIT_SOAK_KIND")
	dur, err := time.ParseDuration(os.Getenv("TAPIT_SOAK_DURATION"))
	if err != nil || dur < time.Second || dur > 9*time.Hour || !filepath.IsAbs(cli) || !filepath.IsAbs(out) || (kind != "echo" && kind != "create") {
		t.Fatal("invalid soak arguments")
	}
	if err := os.Mkdir(out, 0700); err != nil {
		t.Fatal("use a fresh results directory", err)
	}
	report := object{"kind": kind, "duration_seconds": int64(dur / time.Second), "pid": os.Getpid(), "clock": "real", "host_observer": true, "client": "production Codex adapter"}
	record := func(stage string) {
		report["stage"] = stage
		report["at"] = time.Now().UTC().Format(time.RFC3339Nano)
		data, _ := json.Marshal(report)
		data = append(data, '\n')
		dest := filepath.Join(out, "progress.json")
		if err := os.WriteFile(dest+".tmp", data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(dest+".tmp", dest); err != nil {
			t.Fatal(err)
		}
		log, err := os.OpenFile(filepath.Join(out, "timeline.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		_, err = log.Write(data)
		if errors.Join(err, log.Close()) != nil {
			t.Fatal("cannot persist timeline")
		}
		if stage != "waiting" {
			t.Log(string(data))
		}
	}
	record("starting")
	t.Cleanup(func() {
		if t.Failed() {
			record("failed")
		} else {
			record("passed")
		}
		b, _ := os.ReadFile(filepath.Join(out, "progress.json"))
		if err := os.WriteFile(filepath.Join(out, "done.json"), b, 0600); err != nil {
			t.Error(err)
		}
	})
	root, err := os.MkdirTemp("/private/tmp", "tapit-cdx-wait-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	mkdir := func(s string) string {
		path := filepath.Join(root, s)
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	home, conf, dir, tmp := mkdir("home"), mkdir("codex"), mkdir("project"), mkdir("tmp")
	ctx, cancel := context.WithTimeout(t.Context(), dur+90*time.Second)
	t.Cleanup(cancel)
	// No user prompts are interpreted. Only a constant echo (always denied)
	// or adding one fixed text file in this private project can be requested.
	var add atomic.Bool
	basic := &approvalFixture{}
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !add.CompareAndSwap(true, false) {
			basic.ServeHTTP(w, r)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		event := func(kind string, payload object) {
			payload["type"] = kind
			b, _ := json.Marshal(payload)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, b)
		}
		item := object{"type": "custom_tool_call", "id": "ct_wait", "call_id": "call_wait", "name": "apply_patch", "input": "*** Begin Patch\n*** Add File: wait.txt\n+TAPIT_WAIT_OK\n*** End Patch\n"}
		event("response.created", object{"response": object{"id": "resp_wait", "status": "in_progress"}})
		event("response.output_item.added", object{"item": item, "output_index": 0})
		event("response.output_item.done", object{"item": item, "output_index": 0})
		event("response.completed", object{"response": object{"id": "resp_wait", "status": "completed", "output": []object{item}}})
	}))
	t.Cleanup(model.Close)
	if !strings.HasPrefix(model.URL, "http://127.0.0.1:") {
		t.Fatal("loopback required")
	}
	cfg := `model_provider = "offline"
model = "gpt-6.3-astra"
web_search = "disabled"
approval_policy = "on-request"
approvals_reviewer = "user"
default_permissions = ":read-only"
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
name = "Tapit local long-wait fixture"
base_url = "` + model.URL + `/v1"
wire_api = "responses"
requires_openai_auth = false
stream_max_retries = 0
request_max_retries = 0
`
	if err := os.WriteFile(filepath.Join(conf, "config.toml"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(root, "app.sock")
	sb := fmt.Sprintf(`(version 1)(allow default)(deny network*)(allow network* (local unix-socket))(allow network-outbound (remote tcp "localhost:%d"))(deny file-read* file-write* (subpath "/Users"))(deny mach-lookup (global-name-regex #"^com[.]apple[.](security|trustd|authd|accountsd|akd|secd)"))`, model.Listener.Addr().(*net.TCPAddr).Port)
	cmd := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", "-p", sb, cli, "app-server", "--strict-config", "--listen", "unix://"+sock)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "HOME=" + home, "ZDOTDIR=" + home, "CODEX_HOME=" + conf, "TMPDIR=" + tmp, "XDG_CONFIG_HOME=" + home}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	report["app_server_pid"] = cmd.Process.Pid
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait(); close(exited) }()
	t.Cleanup(func() { cancel(); <-exited })
	for deadline := time.Now().Add(8 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, e := socket(sock); e == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("socket not ready")
		}
	}
	peer, err := dial(ctx, settings{Socket: sock})
	if err != nil {
		t.Fatal(err)
	}
	if err := peer.call(ctx, "project/create", object{"name": "Isolated soak", "roots": []object{{"path": dir}}, "idempotencyKey": "offline-soak"}, nil); err != nil {
		t.Fatal(err)
	}
	peer.shutdown()
	a := Adapter{Home: mkdir("tapit"), Socket: sock, Projects: []string{dir}, NativeCreate: true, Commands: kind == "echo"}
	if kind == "create" {
		a.WriteRoot = dir
	}
	if err := a.Install(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Shutdown)
	open := func() *client {
		rt, err := a.Open(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return rt.(*client)
	}
	c := open()
	s, err := c.Start(ctx, session.Start{Agent: "codex", Project: c.cfg.Projects[0].ID, Text: "Seed isolated approval test"})
	if err != nil {
		t.Fatal(err)
	}
	read := func(wantCard bool) (approval.Request, message.Delta) {
		t.Helper()
		for d := time.Now().Add(14 * time.Second); time.Now().Before(d); time.Sleep(20 * time.Millisecond) {
			v, e := c.Read(ctx, session.Read{SessionID: s.ID, Step: -1})
			if e != nil {
				t.Fatal("read", e)
			}
			switch p := v.(type) {
			case approval.Request:
				card := p
				if !wantCard || !card.Valid() || !card.HostManaged || card.ExpiresAtMS != 0 || card.Details == nil || card.Details.AllowSession {
					t.Fatal("invalid or unexpected live approval")
				}
				if kind == "echo" && (card.Details.Operation != "command" || card.Details.Negative != "cancel" || !strings.Contains(card.Details.Content, "echo TAPIT_APPROVAL_FIXTURE")) {
					t.Fatal("unexpected command")
				}
				if kind == "create" && (card.Details.Operation != "create" || card.Details.Target != "wait.txt" || card.Details.Content != "TAPIT_WAIT_OK\n") {
					t.Fatal("unexpected file")
				}
				return card, message.Delta{}
			case message.Delta:
				if p.Final {
					if wantCard {
						t.Fatal("approval ended before decision", p.State)
					}
					return approval.Request{}, p
				}
			}
		}
		t.Fatal("no expected host result")
		return approval.Request{}, message.Delta{}
	}
	if _, delta := read(false); delta.State != "completed" {
		t.Fatal("seed failed")
	}
	monitor := watchApprovals(t, ctx, sock, nativeID(s.ID))
	if kind == "create" {
		add.Store(true)
	} else {
		basic.mu.Lock()
		basic.next = "echo"
		basic.mu.Unlock()
	}
	if err := c.Send(ctx, message.Send{SessionID: s.ID, Text: "Issue one local fixture request"}); err != nil {
		t.Fatal(err)
	}
	old, _ := read(true)
	report["host_managed"] = true
	report["initial_card_at"] = time.Now().UTC().Format(time.RFC3339Nano)
	a.Shutdown()
	select {
	case <-c.done:
	case <-time.After(3 * time.Second):
		t.Fatal("Tapit client still connected")
	}
	start := time.Now()
	deadline := start.Add(dur)
	report["disconnected_at"] = start.UTC().Format(time.RFC3339Nano)
	report["deadline"] = deadline.UTC().Format(time.RFC3339Nano)
	record("offline")
	file := filepath.Join(dir, "wait.txt")
	for time.Until(deadline) > 0 {
		select {
		case e := <-exited:
			t.Fatal("App Server exited", e)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(min(60*time.Second, time.Until(deadline))):
		}
		if !absent(file) {
			t.Fatal("file appeared before decision")
		}
		report["elapsed_ms"] = time.Since(start).Milliseconds()
		record("waiting")
	}
	report["offline_ms"] = time.Since(start).Milliseconds()
	if time.Since(start) < dur {
		t.Fatal("short wait")
	}
	record("reconnecting")
	c = open()
	now, _ := read(true)
	if old.ApprovalID == now.ApprovalID || old.InstanceID == now.InstanceID || old.CallID != now.CallID || old.TurnID != now.TurnID || old.SessionID != now.SessionID || !reflect.DeepEqual(old.Details, now.Details) {
		t.Fatal("wrong replay or reused reference")
	}
	report["fresh_ref_same_request"] = true
	if err := c.Decide(ctx, approval.Decision{Ref: old.Ref, Choice: "deny"}); !errors.Is(err, agents.ErrApprovalUnavailable) {
		t.Fatal("old reference accepted", err)
	}
	if live, _ := read(true); live.Ref != now.Ref {
		t.Fatal("old reference changed pending request")
	}
	report["stale_rejected"] = true
	choice := "deny"
	if kind == "create" {
		choice = "once"
	}
	report["decision"] = choice
	record("submitting")
	if err := c.Decide(ctx, approval.Decision{Ref: now.Ref, Choice: choice}); err != nil {
		t.Fatal("fresh decision", err)
	}
	if err := c.Decide(ctx, approval.Decision{Ref: now.Ref, Choice: "deny"}); !errors.Is(err, agents.ErrApprovalUnavailable) {
		t.Fatal("duplicate accepted")
	}
	report["duplicate_rejected"] = true
	_, end := read(false)
	if end.TurnID != now.TurnID {
		t.Fatal("different terminal turn")
	}
	events := observeApprovalTurn(t, ctx, monitor, now.TurnID)
	report["requests"], report["tool"], report["turn"] = events.requests, events.status, events.turn
	if events.requests != 1 {
		t.Fatal("wrong request count", events.requests)
	}
	if kind == "echo" {
		if end.State != "cancelled" || events.status != "declined" || events.turn != "interrupted" || !absent(file) {
			t.Fatal("cancellation not confirmed", end.State, events)
		}
	} else {
		b, e := os.ReadFile(file)
		if e != nil || string(b) != "TAPIT_WAIT_OK\n" || end.State != "completed" || events.turn != "completed" || events.status != "completed" {
			t.Fatal("file creation not confirmed", end.State, events, e)
		}
		report["file_matched"] = true
	}
	record("verified")
}
