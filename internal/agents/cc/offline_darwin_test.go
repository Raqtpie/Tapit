//go:build darwin && cc_offline

package cc

import (
	"compress/gzip"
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
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"tapit/internal/agents"
	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/model"
	"tapit/protocol/permission"
	"tapit/protocol/session"
)

// A real, isolated Claude Code engine loads the staged production Mod. Only
// the Desktop MCP tools and the model transport are local fixtures.
// No launch item, user plugin registration, account, or external model.
const offlineProfile = `(version 1)
(allow default)
(deny network*)
(allow network-outbound (remote tcp "localhost:%d") (remote unix-socket (literal (param "SOCKET"))))
(deny mach-lookup (global-name-regex #"^com[.]apple[.](security|trustd|authd|accountsd|akd|sharedfilelist|launchservices|tccd|secd)"))
(deny file-read* file-write*)
(allow file-read* (subpath (param "LAB")) (subpath "/System") (subpath "/usr") (subpath "/bin")
 (subpath "/sbin") (subpath "/dev") (literal "/") (literal "/private") (literal "/private/tmp")
 (literal "/tmp") (literal "/var") (literal "/etc") (literal "/private/etc") (literal "/private/etc/localtime")
 (literal "/private/etc/hosts") (subpath "/private/var/db/timezone") (subpath "/Library/Apple"))
(allow file-write* (subpath (param "LAB")) (literal "/dev/null") (literal "/dev/tty"))
(deny process-exec (literal "/usr/bin/security") (literal "/usr/bin/osascript") (literal "/usr/bin/open"))`

type fixtureObject = map[string]any

type offlineHost struct {
	steer             *offlineSteerProbe
	prompt            *offlinePromptProbe
	cliRequests       atomic.Int32
	cliFirst          atomic.Bool
	project, id, long string
	parent, child     string
	next              atomic.Pointer[fixtureObject]
	start             atomic.Pointer[fixtureObject]
	model             atomic.Pointer[modelRequest]
	plan              atomic.Bool
	mode              atomic.Pointer[fixtureObject]
	setModel          atomic.Pointer[fixtureObject]
	setEffort         atomic.Pointer[fixtureObject]
	startCount        atomic.Int32
	childCount        atomic.Int32
	childRequest      atomic.Pointer[modelRequest]
	childText         atomic.Bool
}
type modelRequest struct {
	Model  string
	Output struct{ Effort string } `json:"output_config"`
}
type offlineMessage struct {
	Role    string
	Content json.RawMessage
}

func (h *offlineHost) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	var in io.Reader = r.Body
	if r.Header.Get("Content-Encoding") == "gzip" {
		gz, err := gzip.NewReader(in)
		if err != nil {
			w.WriteHeader(400)
			return
		}
		defer gz.Close()
		in = gz
	}
	var req struct {
		Method string
		ID     json.RawMessage
		Params struct {
			Name, ProtocolVersion string
			Arguments             fixtureObject
		}
		modelRequest
		Tools    []json.RawMessage
		Messages []offlineMessage
	}
	if json.NewDecoder(io.LimitReader(in, 4<<20)).Decode(&req) != nil {
		w.WriteHeader(400)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/mcp" || r.URL.Path == "/starts" {
		var result any = fixtureObject{}
		switch req.Method {
		case "initialize":
			result = fixtureObject{"protocolVersion": req.Params.ProtocolVersion, "capabilities": fixtureObject{"tools": fixtureObject{}}, "serverInfo": fixtureObject{"name": "fixture", "version": "1"}}
		case "tools/list":
			var tools []fixtureObject
			names := []string{"get_session", "list_sessions", "set_session_permission_mode", "set_session_model", "set_session_effort"}
			if r.URL.Path == "/starts" {
				names = []string{"start_session"}
			} else if h.steer != nil {
				names = append(names, "offline_gate")
			}
			for _, name := range names {
				description := "Local fixture"
				if name == "set_session_permission_mode" {
					description = "Switch to a permission mode: plan, default, acceptEdits, auto, bypassPermissions."
				}
				tool := fixtureObject{"name": name, "description": description, "inputSchema": fixtureObject{"type": "object", "properties": fixtureObject{}}}
				if name == "get_session" || name == "list_sessions" || name == "offline_gate" {
					tool["annotations"] = fixtureObject{"readOnlyHint": true}
				}
				tools = append(tools, tool)
			}
			result = fixtureObject{"tools": tools}
		case "tools/call":
			var data any = fixtureObject{"sessionId": h.id, "cwd": h.project, "title": "Offline", "permissionMode": "default", "model": h.parent, "effort": "high"}
			if h.plan.Load() {
				data.(fixtureObject)["permissionMode"] = "plan"
			}
			if req.Params.Name == "set_session_effort" {
				h.setEffort.Store(&req.Params.Arguments)
			}
			if effort := h.setEffort.Load(); effort != nil {
				data.(fixtureObject)["effort"] = (*effort)["effort"]
			}
			if req.Params.Name == "set_session_model" {
				h.setModel.Store(&req.Params.Arguments)
				time.Sleep(2200 * time.Millisecond)
				data = fixtureObject{"pending": true}
			}
			if req.Params.Name == "set_session_permission_mode" {
				h.mode.Store(&req.Params.Arguments)
				// The test does not approve the request or change the mode.
				time.Sleep(2200 * time.Millisecond)
				data = fixtureObject{"pending": true}
			}
			if req.Params.Name == "start_session" {
				h.startCount.Add(1)
				h.start.Store(&req.Params.Arguments)
				data = fixtureObject{"sessionId": otherID}
			} else if req.Params.Arguments["session_id"] == otherID && h.start.Load() != nil {
				r := *h.start.Load()
				data = fixtureObject{"sessionId": otherID, "cwd": r["cwd"], "parentSessionId": h.id, "title": r["title"], "model": h.child, "effort": r["effort"], "isRunning": true}
			}
			if req.Params.Name == "list_sessions" {
				data = []any{data}
			}
			if h.steer != nil && req.Params.Name == "offline_gate" {
				h.steer.hold(r.Context())
				data = fixtureObject{"gate": "TOOL_GATE_FINISHED"}
			}
			text, _ := json.Marshal(data)
			result = fixtureObject{"content": []any{fixtureObject{"type": "text", "text": string(text)}}}
		default:
			if len(req.ID) == 0 {
				w.WriteHeader(202)
				return
			}
		}
		_ = json.NewEncoder(w).Encode(fixtureObject{"jsonrpc": "2.0", "id": req.ID, "result": result})
		return
	}
	if strings.HasSuffix(r.URL.Path, "count_tokens") {
		_, _ = io.WriteString(w, `{"input_tokens":120}`)
		return
	}
	if !strings.HasSuffix(r.URL.Path, "/messages") {
		w.WriteHeader(404)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	emit := func(kind string, obj fixtureObject) {
		obj["type"] = kind
		body, _ := json.Marshal(obj)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, body)
		w.(http.Flusher).Flush()
	}
	usage := fixtureObject{"input_tokens": 64, "output_tokens": 4}
	if h.prompt != nil {
		usage["cache_read_input_tokens"] = 14000
	}
	emit("message_start", fixtureObject{"message": fixtureObject{
		"type": "message", "id": "msg_" + uuid.NewString(), "role": "assistant", "model": req.Model,
		"content": []any{}, "usage": usage,
	}})
	stop := "end_turn"
	var action *fixtureObject
	if strings.HasPrefix(r.URL.Path, "/child/") {
		if len(req.Tools) > 0 {
			h.childCount.Add(1)
			h.childRequest.CompareAndSwap(nil, &req.modelRequest)
			if n := len(req.Messages); n > 0 && h.start.Load() != nil {
				text, _ := (*h.start.Load())["prompt"].(string)
				for _, m := range req.Messages {
					if text != "" && strings.Contains(string(m.Content), text) {
						h.childText.Store(true)
					}
				}
			}
		}
	} else if len(req.Tools) > 0 || h.id == "" {
		// The standalone CLI may omit the tools field on a text-only turn.
		if h.id == "" {
			h.cliRequests.Add(1)
			if len(req.Messages) > 0 && string(req.Messages[0].Content) == `"Standalone request one"` {
				h.cliFirst.Store(true)
			}
		}
		h.model.Store(&req.modelRequest)
		action = h.next.Swap(nil)
		if h.steer != nil {
			h.steer.observe(r.Context(), req.Messages)
		}
	}
	if action != nil && (*action)["name"] != nil {
		stop = "tool_use"
		emit("content_block_start", fixtureObject{"index": 0, "content_block": fixtureObject{
			"type": "tool_use", "id": "toolu_" + uuid.NewString(), "name": (*action)["name"], "input": fixtureObject{},
		}})
		data, _ := json.Marshal((*action)["input"])
		emit("content_block_delta", fixtureObject{"index": 0, "delta": fixtureObject{"type": "input_json_delta", "partial_json": string(data)}})
	} else {
		text := "Ready"
		if h.prompt != nil {
			text = h.prompt.answer(req.Messages)
		} else if action != nil {
			text = h.long
		} else if n := len(req.Messages); n > 0 && h.steer == nil {
			var blocks []struct {
				Type    string
				Content string
			}
			if json.Unmarshal(req.Messages[n-1].Content, &blocks) == nil {
				for _, b := range blocks {
					if b.Type == "tool_result" {
						text = b.Content
					}
				}
			}
		}
		emit("content_block_start", fixtureObject{"index": 0, "content_block": fixtureObject{"type": "text", "text": ""}})
		chars := []rune(text)
		for len(chars) > 0 {
			n := min(len(chars), 3600)
			emit("content_block_delta", fixtureObject{"index": 0, "delta": fixtureObject{"type": "text_delta", "text": string(chars[:n])}})
			chars = chars[n:]
			if len(chars) > 0 {
				time.Sleep(40 * time.Millisecond)
			}
		}
	}
	emit("content_block_stop", fixtureObject{"index": 0})
	emit("message_delta", fixtureObject{"delta": fixtureObject{"stop_reason": stop}, "usage": fixtureObject{"output_tokens": 18}})
	emit("message_stop", fixtureObject{})
}

func TestOfflineClaude(t *testing.T) {
	for _, tc := range []desktopTrial{
		{name: "OpusToSonnet", parent: "claude-opus-5-5", model: "sonnet", effort: "low", actual: "claude-sonnet-5-5"},
		{name: "CustomAvailableOnly", parent: "hy4", model: "hy4", actual: "hy4"},
		{name: "EmptyProjectSonnet", parent: "claude-opus-5-5", model: "sonnet", effort: "low", actual: "claude-sonnet-5-5", cross: true},
		{name: "EmptyProjectProvider", parent: "magpie-cursor/grok4.7", model: "magpie-cursor/grok4.7", actual: "magpie-cursor/grok4.7", cross: true},
		{name: "EmptyProjectGateway", parent: "deepseek-v4.1-flash-ioa", model: "deepseek-v4.1-flash-ioa", actual: "deepseek-v4.1-flash-ioa", cross: true},
		{name: "DesktopAsk", parent: "hy4", model: "hy4", actual: "hy4", cross: true, ask: true},
	} {
		t.Run(tc.name, func(t *testing.T) { runOfflineClaude(t, tc) })
	}
}

type desktopTrial struct {
	name, parent, model, effort, actual string
	cross, ask                          bool
	steer                               *offlineSteerProbe
	composer                            bool
	prompt                              *offlinePromptProbe
}

func runOfflineClaude(t *testing.T, trial desktopTrial) {
	offlineParent, requested, level, offlineChild := trial.parent, trial.model, trial.effort, trial.actual
	source := os.Getenv("TAPIT_TEST_CC_BINARY")
	if !filepath.IsAbs(source) {
		t.Fatal("set TAPIT_TEST_CC_BINARY to the absolute path of a trusted native Claude Code executable")
	}
	source, err := filepath.EvalSymlinks(source)
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.MkdirTemp("/private/tmp", "tapit-cc-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	dir := func(name string) string {
		path := filepath.Join(root, name)
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	sid := uuid.NewString()
	h := &offlineHost{id: "local_" + sid, project: dir("project"), parent: offlineParent, child: offlineChild, long: "H" + strings.Repeat("🌊中", 35000) + "Z"}
	h.steer = trial.steer
	h.prompt = trial.prompt
	server := httptest.NewServer(h)
	defer server.Close()
	a := Adapter{Home: dir("tapit"), Projects: []string{h.project}, CommandRoot: h.project, WriteRoot: h.project, EditRoot: h.project, NativeCreate: true, PermissionSwitch: true, DesktopModes: true}
	if trial.cross {
		a.Projects = append(a.Projects, dir("empty-target"))
	}
	if trial.ask {
		a.PermissionSwitch = false
	}
	cfg, err := a.prepare()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(a.root(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := save(filepath.Join(a.root(), "enabled"), cfg); err != nil {
		t.Fatal(err)
	}
	if err := stage(filepath.Join(root, "plugin"), cfg, cfg.Projects[0]); err != nil {
		t.Fatal(err)
	}
	target := cfg.Projects[len(cfg.Projects)-1]
	open := func() *bridge {
		rt, err := a.Open(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return rt.(*bridge)
	}
	b := open()
	defer a.Shutdown()
	home, tmp := dir("home"), dir("tmp")
	if trial.composer {
		root := filepath.Join(h.project, ".claude", "skills", "sample-tapit")
		if err := os.MkdirAll(root, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "SKILL.md"), []byte("---\ndescription: Synthetic offline fixture\ndisable-model-invocation: true\n---\nReply to $ARGUMENTS.\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	binary := filepath.Join(root, "claude")
	cp := exec.Command("/bin/cp", "-c", source, binary)
	// Desktop ships a signed .app. Copying just its executable can stall
	// before the first request. Keep the bundle intact in the same sandbox.
	const desktopBinary = "/Contents/MacOS/claude"
	if bundle, ok := strings.CutSuffix(source, desktopBinary); ok && filepath.Base(bundle) == "claude.app" {
		targetApp := filepath.Join(root, "claude.app")
		cp = exec.Command("/bin/cp", "-cR", bundle, targetApp)
		binary = targetApp + desktopBinary
	}
	cp.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	if err := cp.Run(); err != nil {
		t.Fatal(err)
	}
	mcp := filepath.Join(root, "mcp.json")
	custom := []string{"deepseek-v4.1-flash-ioa", "magpie-cursor/grok4.7", "hy4"}
	engineSettings := filepath.Join(root, "synthetic-picker.json")
	settings := fixtureObject{"availableModels": custom, "permissions": fixtureObject{"allow": []string{"Bash(echo probe)"}}}
	// Grant the synthetic read-only MCP index explicitly. A real Mod cannot
	// answer an ask by calling the MCP transport directly.
	allowed := "Read,mcp__ccd_session_mgmt__get_session,mcp__ccd_session_mgmt__list_sessions"
	if h.steer != nil {
		allowed += ",mcp__ccd_session_mgmt__offline_gate"
	}
	changes := []string{"mcp__ccd_session_mgmt__set_session_permission_mode", "mcp__ccd_session__start_session", "mcp__ccd_session_mgmt__set_session_model", "mcp__ccd_session_mgmt__set_session_effort"}
	if trial.ask {
		settings["permissions"] = fixtureObject{"ask": changes}
	} else {
		allowed += "," + strings.Join(changes, ",")
	}
	customOnly := customModelID(offlineParent)
	if !customOnly {
		settings["modelPicker"] = fixtureObject{"options": []fixtureObject{
			{"model": custom[0], "label": "Synthetic label only", "description": "Do not forward"},
			{"model": custom[1]},
		}}
		settings["availableModels"] = append(slices.Clone(custom), offlineParent, "sonnet", "haiku")
	}
	if err := save(engineSettings, settings); err != nil {
		t.Fatal(err)
	}
	if err := save(mcp, fixtureObject{"mcpServers": fixtureObject{"ccd_session_mgmt": fixtureObject{"type": "http", "url": server.URL + "/mcp"}, "ccd_session": fixtureObject{"type": "http", "url": server.URL + "/starts"}}}); err != nil {
		t.Fatal(err)
	}
	longWait := os.Getenv("TAPIT_TEST_CC_LONG_WAIT") == "1"
	timeout := 65 * time.Second
	if longWait {
		timeout += 135 * time.Second
	}
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	profile := fmt.Sprintf(offlineProfile, server.Listener.Addr().(*net.TCPAddr).Port)
	cmd := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", "-D", "LAB="+root, "-D", "SOCKET="+cfg.Socket, "-p", profile, binary,
		"-p", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json", "--strict-mcp-config", "--mcp-config", mcp,
		"--tools", "Bash,Write,Edit,Read,EnterPlanMode,ExitPlanMode,AskUserQuestion", "--permission-mode", "default", "--permission-prompt-tool", "stdio",
		"--allowedTools", allowed,
		"--settings", engineSettings, "--model", offlineParent, "--effort", "high", "--session-id", sid, "--plugin-dir", filepath.Join(root, "plugin", "tapit-cc"))
	cmd.Dir = h.project
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "USER=local-test", "LANG=en_US.UTF-8", "TERM=xterm-256color", "SHELL=/bin/sh",
		"HOME=" + home, "TMPDIR=" + tmp + "/", "CLAUDE_CONFIG_DIR=" + home + "/config", "CLAUDE_CODE_TMPDIR=" + tmp,
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1", "DISABLE_TELEMETRY=1", "DISABLE_ERROR_REPORTING=1",
		"ANTHROPIC_BASE_URL=" + server.URL, "ANTHROPIC_API_KEY=LOCAL_ONLY_NOT_A_KEY", "NO_PROXY=localhost,127.0.0.1"}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if h.prompt != nil {
		cmd.Args = append(cmd.Args, "--prompt-suggestions", fmt.Sprint(h.prompt.enabled))
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		go h.prompt.observe(out, sid)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close(); cancel(); _ = cmd.Wait() }()
	send := func(action *fixtureObject) {
		h.next.Store(action)
		if err := json.NewEncoder(in).Encode(fixtureObject{"type": "user", "session_id": sid, "parent_tool_use_id": nil,
			"message": fixtureObject{"role": "user", "content": "Offline fixture"}}); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(what string, ready func() bool) {
		t.Helper()
		until := time.Now().Add(12 * time.Second)
		for time.Now().Before(until) && ctx.Err() == nil {
			if ready() {
				return
			}
			time.Sleep(40 * time.Millisecond)
		}
		t.Fatal("timed out waiting for", what)
	}
	send(nil)
	read := session.Read{SessionID: h.id, Step: -1}
	wait("initial turn", func() bool {
		v, _ := b.Read(ctx, read)
		d, ok := v.(message.Delta)
		return ok && d.Final && d.Text == "Ready"
	})
	if h.prompt != nil {
		h.prompt.run(t, ctx, b, a.Home, read, send, wait)
		return
	}
	if h.steer != nil {
		h.steer.run(t, ctx, b, h, read, send, wait)
		return
	}
	if trial.composer {
		offlineComposer(t, ctx, b, read, target.ID, wait)
		return
	}
	wait("dynamic model offers", func() bool {
		list, _ := b.List(ctx, session.List{Agent: "cc", IncludeStartModels: true})
		if len(list.Projects) != len(cfg.Projects) || len(list.Sessions) != 1 || list.Sessions[0].Project != cfg.Projects[0].ID {
			return false
		}
		project := list.Projects[len(list.Projects)-1]
		if trial.ask {
			return !project.CanCreate && len(project.StartModels) == 0 && len(list.Models) > 0
		}
		if !project.CanCreate || project.ID != target.ID {
			return false
		}
		if customOnly {
			return len(list.Models) == 3 && len(project.StartModels) == 1 &&
				offered(project.StartModels, requested, "") && !offered(project.StartModels, requested, "low")
		}
		return offered(list.Models, "haiku", "low") && offered(project.StartModels, offlineParent, "medium") &&
			offered(project.StartModels, "sonnet", "low") && !offered(project.StartModels, "sonnet", "max") &&
			!offered(project.StartModels, offlineParent, "max") && slices.Contains(b.Capabilities(), "message.start-options")
	})
	wantCheck := "ready"
	if trial.ask {
		wantCheck = "rule_ask"
	}
	wait("read-only local creation diagnostics", func() bool {
		report := CreationStatus(ctx, a.Home)
		return report != nil && report.Status == "checked" && len(report.Projects) == len(cfg.Projects) && report.Projects[len(report.Projects)-1] == wantCheck
	})
	if h.startCount.Load() != 0 {
		t.Fatal("diagnostic invoked a creation tool")
	}
	t.Log("local creation check:", wantCheck, "no tool dispatch")
	start := session.Start{Agent: "cc", Project: target.ID, Text: "New offline conversation", Model: requested, Effort: level}
	if trial.ask {
		current, err := b.ModelSettings(ctx, model.Read{SessionID: h.id})
		if err != nil || current.Model != offlineParent || current.Writable {
			t.Fatal("generic ask enabled model changes", err)
		}
		mode, err := b.Permissions(ctx, permission.Read{SessionID: h.id})
		if err != nil || mode.Mode != "default" || len(mode.Choices) != 0 {
			t.Fatal("generic ask enabled permission changes", err)
		}
		for _, id := range []string{requested, ""} {
			start.Model = id
			if _, err := b.Start(ctx, start); err == nil || h.startCount.Load() != 0 || h.setModel.Load() != nil || h.setEffort.Load() != nil || h.mode.Load() != nil {
				t.Fatal("native ask was answered by plugin", id)
			}
		}
		t.Log("engine ask left desktop settings read-only, no creation or setter call")
		return
	}
	info, err := b.Start(ctx, start)
	if err != nil || info.ID != otherID || info.Project != target.ID || h.start.Load() == nil || info.Model != offlineChild || h.startCount.Load() != 1 {
		t.Fatal("MCP start", err)
	}
	fields := *h.start.Load()
	wantInput := fixtureObject{
		"cwd": target.Path, "use_worktree": false, "wake_when_done": false,
		"title": session.FirstTitle(start.Text), "prompt": start.Text, "model": start.Model,
		"target": "local", "context": "fresh", "initiation": "user_asked",
		"background": "The user explicitly requested this independent Claude Code chat in the selected local project via Tapit.",
	}
	if start.Effort != "" {
		wantInput["effort"] = start.Effort
	}
	if !reflect.DeepEqual(fields, wantInput) {
		t.Fatal("incorrect first options", fields, wantInput)
	}
	requestedLevel, _ := fields["effort"].(string)
	// Only Desktop's launch and metadata are simulated. Feed the captured
	// arguments unchanged into another isolated native engine, then compare
	// its first actual request with the child metadata reported to Tapit.
	childHome := dir("child-home")
	child := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", "-D", "LAB="+root, "-D", "SOCKET="+cfg.Socket, "-p", profile, binary,
		"-p", "--strict-mcp-config", "--tools", "Read", "--model", fields["model"].(string),
		"--session-id", strings.TrimPrefix(info.ID, "local_"))
	if requestedLevel != "" {
		child.Args = append(child.Args, "--effort", requestedLevel)
	}
	child.Dir = fields["cwd"].(string)
	child.Env = append(slices.Clone(cmd.Env), "HOME="+childHome, "CLAUDE_CONFIG_DIR="+childHome+"/config", "ANTHROPIC_BASE_URL="+server.URL+"/child")
	child.Stdin = strings.NewReader(fields["prompt"].(string))
	if err := child.Run(); err != nil {
		t.Fatal("child engine", err)
	}
	req := h.childRequest.Load()
	if req == nil || req.Model != info.Model || level != "" && req.Output.Effort != start.Effort || !h.childText.Load() || h.childCount.Load() != 1 ||
		h.setModel.Load() != nil || h.setEffort.Load() != nil || h.model.Load() == nil || h.model.Load().Model != offlineParent {
		t.Fatal("wrong model, effort, text or number of initial requests", req, h.childCount.Load(), h.childText.Load(), h.setModel.Load() != nil, h.setEffort.Load() != nil, h.model.Load(), info.Model)
	}
	t.Logf("isolated parent %s, start_session fixture %s, one child request %s %s", offlineParent, start.Model, req.Model, req.Output.Effort)
	if trial.cross {
		page, err := b.List(ctx, session.List{Agent: "cc", Project: target.ID})
		if err != nil || len(page.Sessions) != 1 || page.Sessions[0].ID != otherID || page.Sessions[0].Project != target.ID || !page.Sessions[0].Created || len(page.Models) != 0 {
			t.Fatal("created child or model catalog under wrong project", err)
		}
		return
	}
	if customOnly {
		current, err := b.ModelSettings(ctx, model.Read{SessionID: h.id})
		if err != nil || current.Model != offlineParent || !current.Writable {
			t.Fatal("cannot confirm live custom parent", err)
		}
	}
	for _, id := range custom {
		picker, err := b.ModelSettings(ctx, model.Read{SessionID: h.id})
		if err != nil || !offered(picker.Models, id, "") || offered(picker.Models, id, "high") {
			t.Fatal("missing custom model or invented effort", id, err)
		}
		if err := b.Send(ctx, message.Send{SessionID: h.id, Text: "Offline custom request", Model: id}); err != nil {
			t.Fatal("custom send", id, err)
		}
		wait("custom model on first request", func() bool {
			req := h.model.Load()
			v, _ := b.Read(ctx, read)
			d, ok := v.(message.Delta)
			return req != nil && req.Model == id && ok && d.Final
		})
		page, err := b.History(ctx, session.History{SessionID: h.id, Limit: 2})
		if err != nil || len(page.Entries) == 0 || page.Entries[len(page.Entries)-1].Model != id {
			t.Fatal("missing custom model in history", id, err)
		}
		t.Logf("isolated request and history agree on %s", id)
	}
	if customOnly {
		// The Desktop stand-in receives exactly one model change, but does
		// not change the real engine. A successful delivery is not a switch.
		current, err := b.ModelSettings(ctx, model.Read{SessionID: h.id})
		if err != nil || !current.Writable {
			t.Fatal("no current custom model", err)
		}
		_, err = b.SetModelSettings(ctx, model.Set{SessionID: h.id, Revision: current.Revision, Model: custom[1]})
		if !errors.Is(err, agents.ErrDesktopConfirmation) || h.setModel.Load() == nil {
			t.Fatal("unverified custom switch", err)
		}
		if input := *h.setModel.Load(); len(input) != 2 || input["session_id"] != "self" || input["model"] != custom[1] || h.setEffort.Load() != nil {
			t.Fatal("custom setting request")
		}
		return
	}
	if err := b.Send(ctx, message.Send{SessionID: h.id, Text: "With options", Model: "haiku", Effort: "low"}); err != nil {
		t.Fatal("send model", err)
	}
	wait("request with selected model and effort", func() bool {
		req := h.model.Load()
		v, _ := b.Read(ctx, read)
		d, ok := v.(message.Delta)
		return req != nil && strings.HasPrefix(req.Model, "claude-haiku-") && req.Output.Effort == "low" && ok && d.Final
	})
	// A native allow must not prompt on the phone. The user-level
	// TestNativeScopedApproval exercises real Bash PermissionRequests,
	// including rejection, session reuse and the exact persistent rule.
	prev, _ := b.Read(ctx, read)
	h.next.Store(&fixtureObject{"name": "Bash", "input": fixtureObject{"command": "echo probe"}})
	if err := b.Send(ctx, message.Send{SessionID: h.id, Text: "Verify a host-approved command"}); err != nil {
		t.Fatal(err)
	}
	wait("host-approved command", func() bool {
		v, _ := b.Read(ctx, read)
		if _, ok := v.(approval.Request); ok {
			t.Fatal("host-approved command caused a second prompt")
		}
		d, ok := v.(message.Delta)
		return ok && d.Final && d.TurnID != prev.(message.Delta).TurnID && strings.TrimSpace(d.Text) == "probe"
	})
	checkOfflineStep(t, b, read, "command", "echo probe", "probe")
	for _, name := range []string{"Write", "Edit"} {
		sourcePath := filepath.Join(h.project, "demo.go")
		if name == "Edit" {
			if err := os.WriteFile(sourcePath, []byte("package demo\nconst X = 1\n"), 0600); err != nil {
				t.Fatal(err)
			}
			prev, _ := b.Read(ctx, read)
			send(&fixtureObject{"name": "Read", "input": fixtureObject{"file_path": sourcePath}})
			wait("Read before Edit", func() bool {
				v, _ := b.Read(ctx, read)
				d, ok := v.(message.Delta)
				return ok && d.Final && d.TurnID != prev.(message.Delta).TurnID
			})
			checkOfflineStep(t, b, read, "read", "demo.go:1-2", "package demo\nconst X = 1")
		}
		for _, choice := range []string{"deny", "once"} {
			file := filepath.Join(h.project, "fixture.txt")
			var input fixtureObject
			if name == "Write" {
				input = fixtureObject{"file_path": file, "content": "TAPIT_OFFLINE"}
			}
			if name == "Edit" {
				input = fixtureObject{"file_path": sourcePath, "old_string": "const X = 1", "new_string": "const X = 2", "replace_all": false}
			}
			send(&fixtureObject{"name": name, "input": input})
			var req approval.Request
			wait(name, func() bool {
				v, _ := b.Read(ctx, read)
				var ok bool
				req, ok = v.(approval.Request)
				return ok && req.Valid()
			})
			if !req.HostManaged || req.ExpiresAtMS != 0 {
				t.Fatal("callback missing")
			}
			if name == "Edit" {
				if req.Details == nil || req.Details.Operation != "replace" || !strings.Contains(req.Details.Content, "-const X = 1\n+const X = 2") {
					t.Fatal("missing Edit diff")
				}
			}
			if longWait && name == "Write" && choice == "once" {
				if err := b.Close(); err != nil {
					t.Fatal(err)
				}
				time.Sleep(125 * time.Second)
				b = open()
				got, _ := b.Read(ctx, read)
				if r, ok := got.(approval.Request); !ok || r.Ref != req.Ref || !r.ActiveAt(time.Now().UnixMilli()) {
					t.Fatal("callback did not survive reconnect")
				}
				if _, err := os.Lstat(file); !os.IsNotExist(err) {
					t.Fatal("write before approval")
				}
			}
			if err := b.Decide(ctx, approval.Decision{Ref: req.Ref, Choice: choice}); err != nil {
				t.Fatal(err)
			}
			wait("tool result", func() bool {
				v, _ := b.Read(ctx, read)
				d, ok := v.(message.Delta)
				if !ok || d.TurnID != req.TurnID || !d.Final {
					return false
				}
				return true
			})
			if name == "Write" {
				data, err := os.ReadFile(file)
				if choice == "deny" && !os.IsNotExist(err) || choice == "once" && string(data) != "TAPIT_OFFLINE" {
					t.Fatal("wrong Write result")
				}
			}
			if name == "Edit" {
				want := "package demo\nconst X = 1\n"
				if choice == "once" {
					want = "package demo\nconst X = 2\n"
				}
				data, err := os.ReadFile(sourcePath)
				if err != nil || string(data) != want {
					t.Fatal("wrong edit result", string(data), err)
				}
			}
		}
	}
	// Interrupt the original host callback before deciding. Even if the
	// phone still displays a previous card it can no longer grant this write.
	cancelledPath := filepath.Join(h.project, "cancelled.txt")
	send(&fixtureObject{"name": "Write", "input": fixtureObject{"file_path": cancelledPath, "content": "must not appear"}})
	var abandoned approval.Request
	wait("pending cancellation", func() bool {
		v, _ := b.Read(ctx, read)
		var ok bool
		abandoned, ok = v.(approval.Request)
		return ok && abandoned.HostManaged
	})
	if err := b.Stop(ctx, session.Stop{Target: session.Target{SessionID: h.id, TurnID: abandoned.TurnID}}); err != nil {
		t.Fatal("stop pending write", err)
	}
	wait("cancelled host callback", func() bool {
		v, _ := b.Read(ctx, read)
		d, ok := v.(message.Delta)
		return ok && d.Final && d.TurnID == abandoned.TurnID
	})
	if err := b.Decide(ctx, approval.Decision{Ref: abandoned.Ref, Choice: "once"}); !errors.Is(err, agents.ErrApprovalUnavailable) {
		t.Fatal("stale approval", err)
	}
	if _, err := os.Lstat(cancelledPath); !os.IsNotExist(err) {
		t.Fatal("interrupted write still ran")
	}
	send(&fixtureObject{})
	cursor := phoneCursor{Read: read}
	wait("partial stream", func() bool {
		v, _ := b.Read(ctx, read)
		d, ok := v.(message.Delta)
		if !ok || d.Final || d.Offset < 8192 {
			return false
		}
		cursor.read(t, b)
		return true
	})
	a.Shutdown()
	time.Sleep(1200 * time.Millisecond) // Deliberately lose the end event.
	b = open()
	wait("replayed snapshot", func() bool {
		v, _ := b.Read(ctx, cursor.Read)
		d, ok := v.(message.Delta)
		return ok && d.Text != ""
	})
	cursor.finish(t, b, h.long)
	var selected model.Snapshot
	wait("model settings", func() bool {
		selected, _ = b.ModelSettings(ctx, model.Read{SessionID: h.id})
		return selected.Valid() && selected.Model == offlineParent && selected.Effort == "high" && selected.Writable && slices.Contains(b.Capabilities(), "model.single-field")
	})
	change := model.Set{SessionID: h.id, Revision: selected.Revision, Model: "haiku", Effort: "low"}
	if _, err := b.SetModelSettings(ctx, change); err == nil || h.setModel.Load() != nil || h.setEffort.Load() != nil {
		t.Fatal("merged model edits")
	}
	change.Model = selected.Model
	next, err := b.SetModelSettings(ctx, change)
	if err != nil || next.Effort != "low" || next.Model != selected.Model || next.Revision == selected.Revision || h.setEffort.Load() == nil {
		t.Fatal("effort not verified", err)
	}
	if input := *h.setEffort.Load(); len(input) != 2 || input["session_id"] != "self" || input["effort"] != "low" {
		t.Fatal("unexpected effort parameters")
	}
	change.Model, change.Effort, change.Revision = "haiku", "", next.Revision
	if _, err := b.SetModelSettings(ctx, change); !errors.Is(err, agents.ErrDesktopConfirmation) || h.setModel.Load() == nil {
		t.Fatal("pending model", err)
	}
	if input := *h.setModel.Load(); len(input) != 2 || input["session_id"] != "self" || input["model"] != "haiku" {
		t.Fatal("unexpected model parameters")
	}
	var mode permission.Snapshot
	wait("desktop options", func() bool {
		mode, _ = b.Permissions(ctx, permission.Read{SessionID: h.id})
		return mode.Mode == "default" && slices.Contains(mode.Choices, "acceptEdits")
	})
	_, err = b.SetPermissions(ctx, permission.Set{SessionID: h.id, Revision: mode.Revision, Mode: "acceptEdits"})
	if !errors.Is(err, agents.ErrDesktopConfirmation) || h.mode.Load() == nil {
		t.Fatal("native approval status", err)
	}
	if input := *h.mode.Load(); len(input) != 2 || input["session_id"] != "self" || input["mode"] != "acceptEdits" {
		t.Fatal("unexpected native approval parameters")
	}
	if state, err := b.Permissions(ctx, permission.Read{SessionID: h.id}); err != nil || state.Mode != "default" || len(state.Choices) != 0 {
		t.Fatal("changed while waiting", err)
	}
	wait("plan entry", func() bool {
		mode, _ = b.Permissions(ctx, permission.Read{SessionID: h.id})
		return mode.Mode == "default" && slices.Contains(mode.Choices, "plan")
	})
	plan, err := b.SetPermissions(ctx, permission.Set{SessionID: h.id, Revision: mode.Revision, Mode: "plan"})
	if err != nil || plan.Mode != "plan" || len(plan.Choices) != 0 {
		t.Fatal("native plan readback failed", err)
	}
	h.plan.Store(true)
	time.Sleep(3400 * time.Millisecond)
	if current, err := b.Permissions(ctx, permission.Read{SessionID: h.id}); err != nil || current.Mode != "plan" || len(current.Choices) > 0 {
		t.Fatal("plan-mode native ask was bypassed")
	}
}
