//go:build darwin && cc_offline

package cc

import (
	"context"
	"crypto/sha256"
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
	"tapit/protocol/session"
)

// An optional, isolated long-duration run. No phone polling during the
// measurement; only the test observer inspects the bridge's in-memory state.
// The Desktop lookup service and the provider are both local fixtures.
func TestClaudeApprovalSoak(t *testing.T) {
	duration, err := time.ParseDuration(os.Getenv("TAPIT_CC_SOAK"))
	if err != nil || duration == 0 {
		t.Skip("set TAPIT_CC_SOAK and TAPIT_CC_SOAK_DIR for a manual duration test")
	}
	if duration < time.Second || duration > 8*time.Hour {
		t.Fatal("invalid duration")
	}
	out := os.Getenv("TAPIT_CC_SOAK_DIR")
	if !filepath.IsAbs(out) || !strings.HasPrefix(out, "/private/tmp/") || filepath.Clean(out) != out {
		t.Fatal("private scratch required")
	}
	if err = os.Mkdir(out, 0700); err != nil {
		t.Fatal(err)
	}
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	events, err := os.OpenFile(filepath.Join(out, "events.jsonl"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	must(err)
	defer events.Close()
	sid := uuid.NewString()
	var began time.Time
	log := func(status string, data fixtureObject) {
		now := time.Now()
		data["timestamp"] = now.UTC().Format(time.RFC3339Nano)
		data["session"] = "local_" + sid
		data["status"] = status
		data["target_seconds"] = int(duration.Seconds())
		if !began.IsZero() {
			data["elapsed_ms"] = now.Sub(began).Milliseconds()
		}
		must(json.NewEncoder(events).Encode(data))
		must(events.Sync())
	}
	dir := func(parent, name string) string {
		path := filepath.Join(parent, name)
		must(os.Mkdir(path, 0700))
		return path
	}
	root, err := os.MkdirTemp("/private/tmp", "ts33-lab-")
	must(err)
	defer os.RemoveAll(root)
	home, tmp := dir(root, "home"), dir(root, "tmp")
	h := &offlineHost{id: "local_" + sid, project: dir(root, "project"), parent: "claude-sonnet-4-6"}
	server := httptest.NewServer(h)
	defer server.Close()
	a := Adapter{Home: dir(root, "tapit"), Projects: []string{h.project}, WriteRoot: h.project}
	cfg, err := a.prepare()
	must(err)
	must(os.Mkdir(a.root(), 0700))
	must(save(filepath.Join(a.root(), "enabled"), cfg))
	must(stage(filepath.Join(root, "plugin"), cfg, cfg.Projects[0]))
	open := func() *bridge { rt, e := a.Open(t.Context()); must(e); return rt.(*bridge) }
	b := open()
	defer a.Shutdown()
	source := os.Getenv("TAPIT_TEST_CC_BINARY")
	if !filepath.IsAbs(source) {
		t.Fatal("set TAPIT_TEST_CC_BINARY")
	}
	source, err = filepath.EvalSymlinks(source)
	must(err)
	binary := filepath.Join(root, "claude")
	cp := exec.Command("/bin/cp", "-c", source, binary)
	cp.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	must(cp.Run())
	mcp := filepath.Join(root, "mcp.json")
	must(save(mcp, fixtureObject{"mcpServers": fixtureObject{"ccd_session_mgmt": fixtureObject{"type": "http", "url": server.URL + "/mcp"}}}))
	ctx, cancel := context.WithTimeout(t.Context(), duration+2*time.Minute)
	defer cancel()
	profile := fmt.Sprintf(offlineProfile, server.Listener.Addr().(*net.TCPAddr).Port)
	debug := filepath.Join(root, "debug.log")
	cmd := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", "-D", "LAB="+root, "-D", "SOCKET="+cfg.Socket, "-p", profile, binary,
		"-p", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json", "--strict-mcp-config", "--mcp-config", mcp,
		"--tools", "Write", "--allowedTools", "mcp__ccd_session_mgmt__get_session,mcp__ccd_session_mgmt__list_sessions", "--permission-mode", "default", "--permission-prompt-tool", "stdio",
		"--model", h.parent, "--session-id", sid, "--plugin-dir", filepath.Join(root, "plugin", "tapit-cc"), "--debug-file", debug)
	cmd.Dir = h.project
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "USER=local-test", "LANG=en_US.UTF-8", "TERM=xterm-256color", "SHELL=/bin/sh",
		"HOME=" + home, "TMPDIR=" + tmp + "/", "CLAUDE_CONFIG_DIR=" + home + "/config", "CLAUDE_CODE_TMPDIR=" + tmp,
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1", "DISABLE_TELEMETRY=1", "DISABLE_ERROR_REPORTING=1",
		"ANTHROPIC_BASE_URL=" + server.URL, "ANTHROPIC_API_KEY=LOCAL_ONLY_NOT_A_KEY", "NO_PROXY=localhost,127.0.0.1"}
	result, err := os.OpenFile(filepath.Join(out, "engine.jsonl"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	must(err)
	defer result.Close()
	cmd.Stdout = result
	cmd.Stderr = result
	in, err := cmd.StdinPipe()
	must(err)
	must(cmd.Start())
	defer func() {
		_ = in.Close()
		cancel()
		_ = cmd.Wait()
		// Only the isolated engine's hook diagnostics survive the sandbox.
		if data, err := os.ReadFile(debug); err == nil {
			var notes []string
			for _, line := range strings.Split(string(data), "\n") {
				l := strings.ToLower(line)
				if (strings.Contains(l, "tapit-cc") || strings.Contains(l, "tool.check") || strings.Contains(l, "hook")) &&
					(strings.Contains(l, "timeout") || strings.Contains(l, "timed out") || strings.Contains(l, "budget") || strings.Contains(l, "expired") || strings.Contains(l, "overrun") || strings.Contains(l, "failed")) {
					notes = append(notes, line[:min(len(line), 500)])
				}
			}
			_ = os.WriteFile(filepath.Join(out, "hook-diagnostics.log"), []byte(strings.Join(notes, "\n")), 0600)
		}
	}()
	mod, err := os.ReadFile(filepath.Join(root, "plugin", "tapit-cc", "hooks", "register.js"))
	must(err)
	log("started", fixtureObject{"pid": os.Getpid(), "engine_pid": cmd.Process.Pid, "staged_mod_sha256": fmt.Sprintf("%x", sha256.Sum256(mod)), "lab": filepath.Base(root)})
	send := func(action *fixtureObject) {
		h.next.Store(action)
		must(json.NewEncoder(in).Encode(fixtureObject{"type": "user", "session_id": sid, "parent_tool_use_id": nil,
			"message": fixtureObject{"role": "user", "content": "Offline fixture"}}))
	}
	wait := func(what string, ready func() bool) {
		t.Helper()
		for until := time.Now().Add(35 * time.Second); time.Now().Before(until) && ctx.Err() == nil; {
			if ready() {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		log("fixture_error", fixtureObject{"stage": what})
		t.Fatal(what)
	}
	read := session.Read{SessionID: h.id, Step: -1}
	send(nil)
	wait("ready", func() bool {
		v, _ := b.Read(ctx, read)
		d, ok := v.(message.Delta)
		return ok && d.Final && d.Text == "Ready"
	})
	path := filepath.Join(h.project, "soak.txt")
	const content = "OFFLINE_TEST_ONCE"
	absent := func() bool { _, e := os.Lstat(path); return os.IsNotExist(e) }
	if !absent() {
		t.Fatal("unexpected file")
	}
	send(&fixtureObject{"name": "Write", "input": fixtureObject{"file_path": path, "content": content}})
	var request approval.Request
	wait("Write callback", func() bool {
		v, _ := b.Read(ctx, read)
		var ok bool
		request, ok = v.(approval.Request)
		return ok && request.Valid() && request.HostManaged && request.ExpiresAtMS == 0
	})
	must(b.Close())
	began = time.Now()
	due := began.Add(duration)
	log("offline", fixtureObject{"due": due.UTC().Format(time.RFC3339Nano), "turn_id": request.TurnID, "call_id": request.CallID, "host_managed": request.HostManaged, "expires_at_ms": request.ExpiresAtMS, "file_absent": absent()})
	nextReport := began.Add(15 * time.Second)
	var renewals, maxAge int64
	var lastLease time.Time
	alive := true
	for {
		b.mu.Lock()
		e := b.engines[h.id]
		status := fixtureObject{}
		alive = false
		if e != nil {
			age := time.Since(e.seen).Milliseconds()
			maxAge = max(maxAge, age)
			status["heartbeat_age_ms"] = age
			status["turn_state"] = e.current.State
			status["engine_live"] = b.live(h.id) != nil
			if a := e.ask; a != nil {
				if !lastLease.Equal(a.lease) {
					lastLease = a.lease
					renewals++
				}
				status["lease_remaining_ms"] = time.Until(a.lease).Milliseconds()
				status["observed"] = a.observed
				status["choice"] = a.choice
				status["delivered"] = a.delivered
				status["same_ref"] = a.req.Ref == request.Ref
				alive = b.live(h.id) != nil && a.open() && a.req.Ref == request.Ref
			}
		}
		b.mu.Unlock()
		status["renewal_samples"] = renewals
		status["max_heartbeat_age_ms"] = maxAge
		status["file_absent"] = absent()
		if !status["file_absent"].(bool) {
			log("unexpected_write", status)
			t.Fatal("write without approval")
		}
		if !alive {
			log("callback_ended", status)
			break
		}
		if time.Now().After(due) {
			log("duration_reached", status)
			break
		}
		if time.Now().After(nextReport) {
			log("waiting", status)
			nextReport = time.Now().Add(30 * time.Second)
		}
		time.Sleep(min(200*time.Millisecond, max(0, time.Until(due))))
	}
	b = open()
	current, readErr := b.Read(ctx, read)
	same, ok := current.(approval.Request)
	still := readErr == nil && ok && same.Ref == request.Ref && same.HostManaged && same.Valid()
	log("reconnected", fixtureObject{"same_live_ref": still, "file_absent": absent(), "read_ok": readErr == nil})
	if !alive || !still {
		// A vanished host must reject this exact stale reference. Never submit
		// while an interrupted connection might have recovered the same request.
		if still {
			t.Fatal("callback reappeared")
		}
		err := b.Decide(ctx, approval.Decision{Ref: request.Ref, Choice: "once"})
		if err == nil {
			t.Fatal("stale approval accepted")
		}
		time.Sleep(2500 * time.Millisecond)
		raw, _ := os.ReadFile(filepath.Join(out, "engine.jsonl"))
		log("expired_safe", fixtureObject{"unavailable": errors.Is(err, agents.ErrApprovalUnavailable), "rejected": true, "file_absent": absent(),
			"native_timeout_message": strings.Contains(string(raw), "Tapit approval expired."), "mod_deny_message": strings.Contains(string(raw), "No one-time approval from Tapit."), "native_dialog": strings.Contains(string(raw), "can_use_tool")})
		if !absent() {
			t.Fatal("stale write")
		}
		return
	}
	must(b.Decide(ctx, approval.Decision{Ref: request.Ref, Choice: "once"}))
	wait("approved Write", func() bool { data, err := os.ReadFile(path); return err == nil && string(data) == content })
	if b.Decide(ctx, approval.Decision{Ref: request.Ref, Choice: "once"}) == nil {
		t.Fatal("replay")
	}
	log("approved_once", fixtureObject{"same_ref": true, "exact_content": true, "replay_rejected": true})
}
