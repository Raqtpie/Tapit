//go:build darwin && cc_offline

package cc

import (
	"bufio"
	"context"
	"encoding/json"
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

	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/permission"
	"tapit/protocol/session"
)

// Compare a native engine alone with the same engine plus the staged Mod.
// Every process gets its own private HOME, project, local model and OS
// sandbox. The host selects the mode at startup. Explicit test rules apply
// only to these synthetic targets. Any interactive prompt is declined.
func TestOfflineCCCommandMode(t *testing.T) {
	for _, mode := range []string{"default", "acceptEdits", "plan", "bypassPermissions", "dontAsk", "auto"} {
		t.Run(mode, func(t *testing.T) {
			for _, source := range []string{"native", "desktop", "tapit"} {
				t.Run(source, func(t *testing.T) {
					t.Parallel()
					runCommandMode(t, mode, source)
				})
			}
		})
	}
}

type commandModeEvent struct {
	cliEnvelope
	PermissionMode string `json:"permissionMode"`
	Version        string `json:"claude_code_version"`
	Message        struct {
		Content []struct {
			Type    string
			IsError bool `json:"is_error"`
			Content json.RawMessage
		}
	}
}

type commandOutcome struct {
	hostAsks, cards int
	success         bool
}

type localModeCase struct {
	label, tool string
	input       fixtureObject
	output      string
	want        commandOutcome
}

func (c localModeCase) matches(prompt cliPrompt) bool {
	if prompt.Kind != "can_use_tool" || prompt.Tool != c.tool || prompt.Call == "" || c.tool == "" {
		return false
	}
	var got fixtureObject
	if json.Unmarshal(prompt.Input, &got) != nil {
		return false
	}
	for key, want := range c.input {
		if got[key] != want {
			return false
		}
	}
	return true
}

func runCommandMode(t *testing.T, mode, source string) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	cli := os.Getenv("TAPIT_TEST_CC_BINARY")
	if !filepath.IsAbs(cli) {
		t.Skip("set TAPIT_TEST_CC_BINARY to an absolute native Claude Code binary")
	}
	cli, err := filepath.EvalSymlinks(cli)
	must(err)
	root, err := os.MkdirTemp("/private/tmp", "tapit-command-")
	must(err)
	defer os.RemoveAll(root)
	dir := func(name string) string { path := filepath.Join(root, name); must(os.Mkdir(path, 0700)); return path }
	home, tmp := dir("home"), dir("tmp")
	sid := uuid.NewString()
	h := &offlineHost{id: "local_" + sid, project: dir("project"), parent: "claude-sonnet-4-6"}
	srv := httptest.NewServer(h)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 55*time.Second)
	defer cancel()

	executable := filepath.Join(root, "claude")
	cp := exec.Command("/bin/cp", "-c", cli, executable)
	cp.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	must(cp.Run())
	mcp := filepath.Join(root, "fixture.json")
	must(save(mcp, fixtureObject{"mcpServers": fixtureObject{"ccd_session_mgmt": fixtureObject{"type": "http", "url": srv.URL + "/mcp"}}}))
	socket := filepath.Join(root, "unused.sock")
	var b *bridge
	if source != "native" {
		a := &Adapter{Home: dir("tapit"), Projects: []string{h.project}, CommandRoot: h.project, WriteRoot: h.project, EditRoot: h.project}
		cfg, err := a.prepare()
		must(err)
		must(os.Mkdir(a.root(), 0700))
		must(save(filepath.Join(a.root(), "enabled"), cfg))
		must(stage(filepath.Join(root, "plugin"), cfg, cfg.Projects[0]))
		rt, err := a.Open(ctx)
		must(err)
		defer a.Shutdown()
		b = rt.(*bridge)
		socket = cfg.Socket
	}
	profile := fmt.Sprintf(offlineProfile, srv.Listener.Addr().(*net.TCPAddr).Port)
	cmd := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", "-D", "LAB="+root, "-D", "SOCKET="+socket, "-p", profile, executable,
		"-p", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json", "--strict-mcp-config", "--mcp-config", mcp,
		"--tools", "Bash,Read,Write,Edit", "--allowedTools", "mcp__ccd_session_mgmt__get_session,mcp__ccd_session_mgmt__list_sessions",
		"--permission-mode", mode, "--permission-prompt-tool", "stdio",
		"--settings", `{"permissions":{
			"allow":["Bash(echo TAPIT_LOCAL_ALLOW)","Edit(./allowed.txt)","Read(./sample.go)","Edit(./sample.go)"],
			"ask":["Bash(echo TAPIT_LOCAL_ASK)","Edit(./ask.txt)"],
			"deny":["Bash(echo TAPIT_LOCAL_DENY)","Edit(./denied.txt)"]
		}}`,
		"--model", h.parent, "--session-id", sid)
	if b != nil {
		cmd.Args = append(cmd.Args, "--plugin-dir", filepath.Join(root, "plugin", "tapit-cc"))
	}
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
	defer func() { _ = in.Close(); cancel(); _ = cmd.Wait() }()
	events := make(chan commandModeEvent, 32)
	go func() {
		defer close(events)
		scan := bufio.NewScanner(out)
		scan.Buffer(make([]byte, 65536), 2<<20)
		for scan.Scan() {
			var ev commandModeEvent
			if json.Unmarshal(scan.Bytes(), &ev) != nil {
				continue
			}
			select {
			case events <- ev:
			case <-ctx.Done():
				return
			}
		}
	}()
	send := func(v fixtureObject) { t.Helper(); must(json.NewEncoder(in).Encode(v)) }
	read := func() any {
		if b == nil {
			return nil
		}
		v, _ := b.Read(ctx, session.Read{SessionID: h.id, Step: -1})
		return v
	}
	// A stdio result can precede the Mod's end event. Wait for both
	// before proceeding and check the live engine mode after every turn.
	var lastTurn string
	waitEnd := func() {
		t.Helper()
		if b == nil {
			return
		}
		for until := time.Now().Add(6 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			d, _ := read().(message.Delta)
			p, err := b.Permissions(ctx, permission.Read{SessionID: h.id})
			if d.Final && d.TurnID != "" && d.TurnID != "idle" && d.TurnID != lastTurn && err == nil && p.Mode == mode {
				lastTurn = d.TurnID
				return
			}
			if time.Now().After(until) {
				t.Fatal("unverified engine binding or mode", p.Mode)
			}
		}
	}
	var nativeVersion string
	run := func(tc localModeCase) commandOutcome {
		t.Helper()
		if tc.tool != "" {
			h.next.Store(&fixtureObject{"name": tc.tool, "input": tc.input})
		}
		const prompt = "Run the offline permission fixture"
		if tc.tool != "" && source == "tapit" {
			must(b.Send(ctx, message.Send{SessionID: h.id, Text: prompt}))
		} else {
			send(fixtureObject{"type": "user", "session_id": sid, "message": fixtureObject{"role": "user", "content": prompt}})
		}
		var got commandOutcome
		results := 0
		timeout := time.NewTimer(12 * time.Second)
		defer timeout.Stop()
		tick := time.NewTicker(15 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-timeout.C:
				t.Fatal("timed out waiting for engine")
			case <-tick.C:
				if q, ok := read().(approval.Request); ok {
					if !q.Valid() || q.SessionID != h.id || q.Details == nil || tc.tool == "" {
						t.Fatal("unexpected Tapit approval")
					}
					got.cards++
					must(b.Decide(ctx, approval.Decision{Ref: q.Ref, Choice: "deny"}))
				}
			case ev, ok := <-events:
				if !ok {
					t.Fatal("engine exited")
				}
				switch ev.Type {
				case "system":
					if ev.PermissionMode != "" && ev.PermissionMode != mode {
						t.Fatal("unexpected native mode", ev.PermissionMode)
					}
					if tc.tool == "" && ev.PermissionMode != "" {
						nativeVersion = ev.Version
						t.Log("native", ev.Version, ev.PermissionMode)
					}
				case "control_request":
					if ev.RequestID == "" || !tc.matches(ev.Request) {
						t.Fatal("unexpected native prompt for", tc.label)
					}
					got.hostAsks++
					send(fixtureObject{"type": "control_response", "response": fixtureObject{"subtype": "success", "request_id": ev.RequestID, "response": fixtureObject{"behavior": "deny", "message": "Declined by offline fixture"}}})
				case "user":
					for _, part := range ev.Message.Content {
						if part.Type != "tool_result" {
							continue
						}
						results++
						got.success = !part.IsError
						if part.IsError {
							detail := strings.ToLower(string(part.Content))
							if got.hostAsks > 0 {
								if !strings.Contains(detail, "declined by offline fixture") {
									t.Fatal("missing host refusal")
								}
							} else if !strings.Contains(detail, "permission") || !strings.Contains(detail, "denied") {
								t.Fatal("unexpected tool failure in place of permission denial")
							}
						} else if tc.tool == "Bash" || tc.tool == "Read" {
							var text string
							if json.Unmarshal(part.Content, &text) != nil || tc.tool == "Bash" && strings.TrimSpace(text) != tc.output || tc.tool == "Read" && !strings.Contains(text, tc.output) {
								t.Fatal("unexpected synthetic output", tc.label)
							}
						}
					}
				case "result":
					if nativeVersion == "" {
						t.Fatal("missing engine version or permission mode")
					}
					if tc.tool != "" && results != 1 || tc.tool == "" && results != 0 {
						t.Fatal("wrong number of tool results", results)
					}
					waitEnd()
					return got
				}
			}
		}
	}
	run(localModeCase{})
	allowed := commandOutcome{success: true}
	asked, denied := commandOutcome{hostAsks: 1}, commandOutcome{}
	// The unmodified engine in dontAsk denies even explicit ask rules
	// without opening a callback. Tapit must preserve that refusal too.
	if mode == "dontAsk" {
		asked = denied
	}
	path := func(name string) string { return filepath.Join(h.project, name) }
	const original = "package sample\nconst Status = 1\n"
	const edited = "package sample\nconst Status = 2\n"
	must(os.WriteFile(path("sample.go"), []byte(original), 0600))
	cases := []localModeCase{
		{"Single", "Bash", fixtureObject{"command": "echo TAPIT_LOCAL_ONE"}, "TAPIT_LOCAL_ONE", allowed},
		{"Combined", "Bash", fixtureObject{"command": "echo TAPIT_LOCAL_TWO && echo TAPIT_LOCAL_THREE"}, "TAPIT_LOCAL_TWO\nTAPIT_LOCAL_THREE", allowed},
		{"Allow", "Bash", fixtureObject{"command": "echo TAPIT_LOCAL_ALLOW"}, "TAPIT_LOCAL_ALLOW", allowed},
		{"Ask", "Bash", fixtureObject{"command": "echo TAPIT_LOCAL_ASK"}, "TAPIT_LOCAL_ASK", asked},
		{"Deny", "Bash", fixtureObject{"command": "echo TAPIT_LOCAL_DENY"}, "TAPIT_LOCAL_DENY", denied},
		{"Read", "Read", fixtureObject{"file_path": path("sample.go")}, "const Status = 1", allowed},
	}
	// Plan has its own restrictions on edits. Leave that mode read-only.
	if mode != "plan" {
		cases = append(cases,
			localModeCase{"FileAllow", "Write", fixtureObject{"file_path": path("allowed.txt"), "content": "LOCAL_SAMPLE"}, "LOCAL_SAMPLE", allowed},
			localModeCase{"EditAllow", "Edit", fixtureObject{"file_path": path("sample.go"), "old_string": "const Status = 1", "new_string": "const Status = 2"}, edited, allowed},
			localModeCase{"FileAsk", "Write", fixtureObject{"file_path": path("ask.txt"), "content": "LOCAL_SAMPLE"}, "", asked},
			localModeCase{"FileDeny", "Write", fixtureObject{"file_path": path("denied.txt"), "content": "LOCAL_SAMPLE"}, "", denied})
	}
	for _, tc := range cases {
		got := run(tc)
		t.Logf("%s native prompts=%d Tapit cards=%d success=%v", tc.label, got.hostAsks, got.cards, got.success)
		if got != tc.want {
			t.Errorf("%s outcome %+v, want %+v", tc.label, got, tc.want)
		}
		if tc.tool == "Write" || tc.tool == "Edit" {
			data, err := os.ReadFile(tc.input["file_path"].(string))
			if tc.want.success {
				if err != nil || string(data) != tc.output {
					t.Error("wrong on-disk result for", tc.label)
				}
			} else if !os.IsNotExist(err) {
				t.Fatal("declined operation created a file", tc.label)
			}
		}
	}
}
