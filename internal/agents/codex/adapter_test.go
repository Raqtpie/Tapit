package codex

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

const tid = "01a2a8cf-82c3-7ce1-949e-d5e88f83f24f"
const foreign = "11a2a8cf-82c3-7ce1-949e-d5e88f83f24f"

func example(t *testing.T) (*client, *state) {
	t.Helper()
	dir := t.TempDir()
	p := project{ID: "p", Native: "native", Dir: dir, Name: "Allowed"}
	c := &client{instance: "only-this-connection", cfg: settings{Commands: true, WriteRoot: dir, Projects: []project{p}}, states: map[string]*state{}}
	s := c.bind(p, tid)
	s.checked = time.Now()
	return c, s
}
func sendEvent(c *client, method string, fields object, rpcID string) {
	data, _ := json.Marshal(fields)
	if work := c.event(packet{Params: data, Method: method, ID: json.RawMessage(rpcID)}); work != nil {
		work()
	}
}
func TestProjectIsolation(t *testing.T) {
	_, s := example(t)
	p := s.project
	if !p.matches(thread{ID: tid, Cwd: p.Dir}) || !p.matches(thread{ID: tid, Cwd: p.Dir, ProjectID: p.Native}) {
		t.Fatal("missing legitimate Desktop thread")
	}
	for _, q := range []thread{{ID: tid, Cwd: p.Dir + "-sibling"}, {ID: tid, Cwd: p.Dir, ProjectID: "other"}, {ID: tid, Cwd: p.Dir, Ephemeral: true}, {ID: tid, Cwd: p.Dir, ParentThreadID: foreign}, {ID: "bad", Cwd: p.Dir}} {
		if p.matches(q) {
			t.Fatalf("outside scope: %+v", q)
		}
	}
	for _, id := range []string{tid, "local_" + tid, prefix + "bad", prefix + tid + "/other"} {
		if nativeID(id) != "" {
			t.Fatal("accepted invalid namespace")
		}
	}
	if _, err := socket(filepath.Join(p.Dir, "missing")); err == nil {
		t.Fatal("no socket")
	}
}

func TestStreamingIgnoresUnrelatedTurnsAndHiddenData(t *testing.T) {
	c, s := example(t)
	s.syncTurn(turn{ID: "a", Status: "inProgress"})
	event := func(id, turnID, method, text string) {
		sendEvent(c, method, object{"threadId": id, "turnId": turnID, "itemId": "answer", "delta": text}, "")
	}
	event(foreign, "a", "item/agentMessage/delta", "sibling")
	event(tid, "old", "item/agentMessage/delta", "stale")
	event(tid, "a", "item/reasoning/textDelta", "not visible")
	event(tid, "a", "item/agentMessage/delta", strings.Repeat("你", 8201))
	q := session.Read{SessionID: prefix + tid, Step: -1}
	msg, err := c.Read(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	d := msg.(message.Delta)
	if !d.Reset || d.Final || d.Offset != 8192 || !utf8.ValidString(d.Text) || strings.Trim(d.Text, "你") != "" {
		t.Fatal("invalid stream")
	}
	sendEvent(c, "turn/completed", object{"threadId": tid, "turn": turn{ID: "old", Status: "completed"}}, "")
	if s.status != "running" {
		t.Fatal("late completion")
	}
	s.syncTurn(turn{ID: "a", Status: "interrupted"})
	q.TurnID = "a"
	q.Offset = d.Offset
	msg, err = c.Read(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	end := msg.(message.Delta)
	if !end.Final || end.State != "cancelled" || end.Text != strings.Repeat("你", 9) {
		t.Fatalf("%+v", end)
	}
}

func TestApprovalReplayRequiresLiveRequestAndMatchingPatch(t *testing.T) {
	c, s := example(t)
	s.syncTurn(turn{ID: "a", Status: "inProgress"})
	var patch item
	if err := json.Unmarshal([]byte(`{"id":"one","type":"fileChange","changes":[{"path":"ok.txt","kind":{"type":"add"},"diff":"expected"}]}`), &patch); err != nil {
		t.Fatal(err)
	}
	snapshot := page[turn]{Data: []turn{{ID: "a", Status: "inProgress", Items: []item{patch}}}}
	if work := c.finishReplay(s, snapshot); work != nil {
		work()
	}
	if len(s.pending) != 0 {
		t.Fatal("snapshot acted as approval")
	}
	s.items = map[string]item{}
	ask := func(id string) {
		sendEvent(c, "item/fileChange/requestApproval", object{"threadId": tid, "turnId": "a", "itemId": "one"}, id)
	}
	s.replaying = true
	ask("42")
	if len(s.pending) != 0 {
		t.Fatal("missing patch")
	}
	sendEvent(c, "serverRequest/resolved", object{"threadId": tid, "requestId": 42}, "")
	if work := c.finishReplay(s, snapshot); work != nil {
		work()
	}
	if len(s.pending) != 0 {
		t.Fatal("resolved request revived")
	}
	s.replaying = true
	ask("43")
	if work := c.finishReplay(s, snapshot); work != nil {
		work()
	}
	ask("43")
	if len(s.pending) != 1 || s.pending[0].msg.Details == nil || s.pending[0].msg.Details.Content != "expected" {
		t.Fatal("did not bind exact patch")
	}
	old := s.pending[0].msg.Ref
	c.instance = "reconnected"
	if c.Decide(t.Context(), approval.Decision{Ref: old, Choice: "once"}) == nil {
		t.Fatal("replayed old decision")
	}
	s.syncTurn(turn{ID: "b", Status: "inProgress"})
	if len(s.pending) != 0 {
		t.Fatal("old turn retained")
	}
	patch.Changes[0].Path = "../out.txt"
	s.items["one"] = patch
	sendEvent(c, "item/fileChange/requestApproval", object{"threadId": tid, "turnId": "b", "itemId": "one"}, "44")
	if len(s.pending) != 0 {
		t.Fatal("unscoped file")
	}
}

func TestRestrictedCommandChoices(t *testing.T) {
	c, s := example(t)
	s.syncTurn(turn{ID: "a", Status: "inProgress"})
	fields := object{"threadId": tid, "turnId": "a", "itemId": "cmd", "cwd": s.project.Dir, "command": "pwd", "kind": "command", "availableDecisions": []any{"accept", object{"acceptWithExecpolicyAmendment": true}, "cancel"}}
	ask := func() { sendEvent(c, "item/commandExecution/requestApproval", fields, "7") }
	c.cfg.Commands = false
	ask()
	c.cfg.Commands = true
	fields["additionalPermissions"] = object{"network": true}
	ask()
	delete(fields, "additionalPermissions")
	fields["cwd"] = "/another"
	ask()
	fields["cwd"] = s.project.Dir
	fields["environmentId"] = "remote"
	ask()
	fields["environmentId"] = "local"
	if len(s.pending) != 0 {
		t.Fatal("accepted unsafe command")
	}
	ask()
	if len(s.pending) != 1 || s.pending[0].negative != "cancel" {
		t.Fatal("native cancel option missing")
	}
}

// A real private WebSocket tests multiplexing and response binding without
// using the installed Codex application or a provider.
func TestRuntimeLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix fixture")
	}
	home, err := os.MkdirTemp("/tmp", "tapit-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	dir, err := filepath.EvalSymlinks(home)
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(home, "shared.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if err = os.Chmod(sock, 0600); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var messages []string
	var idleCase string
	var inventory int
	row := thread{ID: tid, Cwd: dir, ProjectID: "native", Name: "do not send"}
	history := object{"id": "old", "status": "interrupted", "items": []any{object{"type": "userMessage", "content": []any{object{"type": "text", "text": "visible"}}}, object{"type": "reasoning", "text": "hidden"}, object{"type": "agentMessage", "text": "answer"}}}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rpc" {
			t.Error("wrong endpoint")
			return
		}
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{})
		if err != nil {
			return
		}
		defer ws.CloseNow()
		for {
			_, raw, err := ws.Read(r.Context())
			if err != nil {
				return
			}
			var req packet
			if json.Unmarshal(raw, &req) != nil {
				return
			}
			if req.Method == "initialized" {
				continue
			}
			mu.Lock()
			messages = append(messages, req.Method)
			mode := idleCase
			if req.Method == "thread/loaded/list" {
				inventory++
			}
			poll := inventory
			mu.Unlock()
			var result any = object{}
			switch req.Method {
			case "initialize":
			case "thread/loaded/list":
				ids := []string{tid}
				cursor := ""
				switch mode {
				case "multi", "secondBusy", "secondTerminal", "secondForeign", "reordered":
					ids = append(ids, foreign)
					if mode == "reordered" && poll%2 == 0 {
						slices.Reverse(ids)
					}
				case "changed":
					if poll%2 == 0 {
						ids = []string{foreign}
					}
				case "duplicate":
					ids = append(ids, tid)
				case "paged", "cycle":
					if strings.Contains(string(req.Params), `"cursor":"page2"`) {
						ids = []string{foreign}
					} else {
						cursor = "page2"
					}
					if mode == "cycle" {
						cursor = "page2"
					}
				case "unknown":
					ids = nil
				case "empty":
					ids = []string{}
				}
				result = object{"data": ids, "nextCursor": cursor}
			case "thread/read":
				if !strings.Contains(string(req.Params), `"includeTurns":false`) {
					t.Error("idle check requested conversation content")
				}
				id, phase, cwd := tid, "idle", dir
				if strings.Contains(string(req.Params), foreign) {
					id = foreign
					if mode == "secondBusy" {
						phase = "active"
					}
					if mode == "secondForeign" {
						cwd = dir + "/foreign"
					}
				}
				if mode == "busy" {
					phase = "active"
				}
				status := object{"type": phase}
				if mode == "approval" {
					status["activeFlags"] = []string{"waitingOnApproval"}
				}
				result = object{"thread": object{"id": id, "cwd": cwd, "projectId": "native", "ephemeral": mode == "temporary", "status": status}}
			case "thread/queue/list":
				queue := []object{}
				if mode == "queued" {
					queue = append(queue, object{})
				}
				result = object{"data": queue}
			case "thread/backgroundTerminals/list":
				items := []terminal{}
				if mode == "terminal" || mode == "secondTerminal" && strings.Contains(string(req.Params), foreign) {
					items = append(items, terminal{ProcessID: "1", Cwd: dir})
				}
				if mode == "bad-terminal" {
					items = nil
				}
				result = object{"data": items}
			case "project/list":
				result = object{"data": []any{object{"id": "native", "name": "test", "roots": []any{object{"path": dir}}}}}
			case "model/list":
				result = object{"data": []any{object{"id": "m", "model": "m", "supportedReasoningEfforts": []any{object{"reasoningEffort": "low"}}}}}
			case "thread/list":
				if !strings.Contains(string(req.Params), `"currentAccountOnly":true`) {
					t.Error("no workspace filter")
				}
				result = object{"data": []thread{row, {ID: foreign, Cwd: dir + "/elsewhere"}}}
			case "thread/resume":
				result = object{"thread": row}
			case "thread/turns/list":
				result = object{"data": []any{history}}
			case "turn/start":
				if !strings.Contains(string(req.Params), `"input":[]`) {
					t.Error("continuation should not repeat user input")
				}
				result = object{"turn": turn{ID: "new", Status: "inProgress"}}
			default:
				t.Errorf("unexpected operation %q", req.Method)
			}
			bytes, _ := json.Marshal(object{"id": req.ID, "result": result})
			if err = ws.Write(r.Context(), websocket.MessageText, bytes); err != nil {
				return
			}
		}
	})
	srv := &http.Server{Handler: handler}
	go srv.Serve(ln)
	defer srv.Close()
	a := Adapter{Home: home, Socket: sock, Projects: []string{dir}, Redact: true, NativeCreate: true}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err = a.Install(ctx); err != nil {
		t.Fatal(err)
	}
	defer a.Shutdown()
	if err = a.Install(ctx); err != nil {
		t.Fatal("same external service was not reusable", err)
	}
	cfg, err := a.config()
	if err != nil {
		t.Fatal(err)
	}
	probe, err := dial(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer probe.shutdown()
	probe.management = true
	for _, test := range []struct {
		mode                string
		restore, disconnect bool
	}{
		{"idle", true, true}, {"empty", false, true}, {"temporary", false, true}, {"multi", true, true},
		{"paged", true, true}, {"reordered", true, true}, {"duplicate", false, false}, {"cycle", false, false},
		{"changed", false, false}, {"secondBusy", false, false}, {"secondForeign", false, true}, {"secondTerminal", false, false},
		{"busy", false, false}, {"approval", false, false}, {"queued", true, false}, {"terminal", false, false}, {"bad-terminal", false, false}, {"unknown", false, false},
	} {
		mu.Lock()
		idleCase = test.mode
		inventory = 0
		mu.Unlock()
		id, err := probe.idle(ctx, cfg.Projects)
		want := []string{tid}
		if test.mode == "multi" || test.mode == "paged" || test.mode == "reordered" {
			want = append(want, foreign)
		}
		if (err == nil && len(id) > 0) != test.restore || test.restore && !slices.Equal(id, want) {
			t.Errorf("restore check %s: %q %v", test.mode, id, err)
		}
		if _, err = probe.idle(ctx, nil); (err == nil) != test.disconnect {
			t.Errorf("disconnect check %s: %v", test.mode, err)
		}
	}
	runtime, err := a.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	list, err := runtime.List(ctx, session.List{Agent: "codex"})
	if err != nil || len(list.Sessions) != 1 || list.Sessions[0].Title == row.Name {
		t.Fatal("filtering", err)
	}
	if _, err = runtime.History(ctx, session.History{SessionID: prefix + foreign}); err == nil {
		t.Fatal("foreign session")
	}
	q := session.History{SessionID: prefix + tid, Reader: "one", Limit: 1}
	p, err := runtime.History(ctx, q)
	if err != nil || !p.More || p.Entries[0].Text != "answer" {
		t.Fatal(p, err)
	}
	if _, err = runtime.History(ctx, session.History{SessionID: q.SessionID, Reader: "two", Limit: 2}); err != nil {
		t.Fatal(err)
	}
	q.Before = p.Entries[0].Step
	p, err = runtime.History(ctx, q)
	if err != nil || p.More || len(p.Entries) != 1 || p.Entries[0].Text != "visible" {
		t.Fatal(p, err)
	}
	if runtime.Send(ctx, message.Send{SessionID: q.SessionID, Model: "m", Effort: "bogus", Text: "hi"}) == nil {
		t.Fatal("unsupported effort")
	}
	target := session.Target{SessionID: q.SessionID, TurnID: "old"}
	if err = runtime.Continue(ctx, session.Continue{Target: target}); err != nil {
		t.Fatal(err)
	}
	if runtime.Continue(ctx, session.Continue{Target: target}) == nil || runtime.Stop(ctx, session.Stop{Target: target}) == nil {
		t.Fatal("stale target")
	}
	if err = a.Uninstall(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = a.Open(ctx); err == nil {
		t.Fatal("reopened disconnected adapter")
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Count(strings.Join(messages, ","), "turn/start") != 1 {
		t.Fatal("duplicate continuation")
	}
}

func TestReadFiltersApprovalKindsPerReader(t *testing.T) {
	c, s := example(t)
	dir, e := filepath.EvalSymlinks(s.project.Dir)
	if e != nil {
		t.Fatal(e)
	}
	s.project.Dir, c.cfg.Projects[0].Dir = dir, dir
	c.cfg.EditRoot, c.cfg.CommandFileRoot, c.cfg.NetworkApprovals = dir, dir, true
	s.syncTurn(turn{ID: "turn", Status: "inProgress"})
	path := filepath.Join(dir, "scope.txt")
	if err := os.WriteFile(path, []byte("seed"), 0600); err != nil {
		t.Fatal(err)
	}
	sendEvent(c, "item/commandExecution/requestApproval", object{"threadId": tid, "turnId": "turn", "itemId": "network", "networkApprovalContext": object{"host": "example.invalid", "protocol": "https"}, "availableDecisions": []string{"accept", "cancel"}}, "1")
	sendEvent(c, "item/commandExecution/requestApproval", object{"threadId": tid, "turnId": "turn", "itemId": "extra-file", "cwd": dir, "kind": "command", "environmentId": "local", "command": "printf hello > scope.txt", "additionalPermissions": fileProfile(path), "availableDecisions": []string{"accept", "cancel"}}, "2")
	sendEvent(c, "item/fileChange/patchUpdated", object{"threadId": tid, "turnId": "turn", "itemId": "patch", "changes": []any{object{"path": "example.go", "kind": object{"type": "add"}, "diff": "package example\n"}}}, "")
	sendEvent(c, "item/fileChange/requestApproval", object{"threadId": tid, "turnId": "turn", "itemId": "patch"}, "3")
	sendEvent(c, "item/commandExecution/requestApproval", object{"threadId": tid, "turnId": "turn", "itemId": "plain", "command": "echo example", "cwd": dir}, "4")
	if len(s.pending) != 4 {
		t.Fatalf("fixture offers: %d", len(s.pending))
	}
	for _, tc := range []struct {
		id   string
		read session.Read
	}{
		{"plain", session.Read{}},
		{"extra-file", session.Read{IncludeCommandFile: true}},
		{"patch", session.Read{IncludeChanges: true}},
		{"network", session.Read{IncludeNetwork: true}},
		{"plain", session.Read{IncludeApprovalScopes: true}},
		{"network", session.Read{IncludeNetwork: true, IncludeCommandFile: true, IncludeChanges: true}},
		{"patch", session.Read{IncludeChanges: true}},
	} {
		tc.read.SessionID = prefix + tid
		value, err := c.Read(t.Context(), tc.read)
		card, ok := value.(approval.Request)
		if !ok || err != nil || card.CallID != tc.id || !card.Valid() {
			t.Fatalf("wanted %s, got %T %+v (%v)", tc.id, value, value, err)
		}
		if tc.id == "patch" {
			if card.Details.Changes[0].Diff != "package example\n" {
				t.Fatal("another reader changed the pending preview")
			}
			card.Details.Changes[0].Diff = "do not retain"
		}
	}
	sendEvent(c, "serverRequest/resolved", object{"threadId": tid, "requestId": 4}, "")
	delta, err := c.Read(t.Context(), session.Read{SessionID: prefix + tid})
	if d, ok := delta.(message.Delta); !ok || err != nil || d.Final {
		t.Fatalf("reader received an unnegotiated card: %T (%v)", delta, err)
	}
}

func TestNativePromptHintOnlyFromMatchingServerNotification(t *testing.T) {
	c, s := example(t)
	s.syncTurn(turn{ID: "round", Status: "inProgress"})
	notify := func(id, turnID, typ string, text any) {
		sendEvent(c, "thread/prediction/updated", object{"threadId": id, "sourceTurnId": turnID,
			"result": object{"type": typ, "text": text}}, "")
	}
	read := func(enabled bool, want string) {
		t.Helper()
		p, err := c.Read(t.Context(), session.Read{SessionID: prefix + tid, Step: -1, IncludePromptSuggestion: enabled})
		if d, ok := p.(message.Delta); err != nil || !ok || !d.Valid() || d.PromptSuggestion != want || d.Text != "" {
			t.Fatalf("unexpected hint: %#v, %v", p, err)
		}
	}
	read(true, "")
	const candidate = "请补一个回归测试"
	notify(tid, "round", "completed", candidate)
	read(true, "")
	s.syncTurn(turn{ID: "round", Status: "completed"})
	read(false, "")
	read(true, candidate)
	notify(foreign, "round", "completed", "wrong thread")
	notify(tid, "another", "completed", "wrong turn")
	read(true, candidate)
	for _, v := range []any{nil, "", "/compact", "\n", "去做吧\n不要问", strings.Repeat("界", 172)} {
		notify(tid, "round", "completed", v)
		read(true, "")
	}
	notify(tid, "round", "completed", candidate)
	notify(tid, "round", "failed", "error")
	read(true, "")
	notify(tid, "round", "completed", candidate)
	s.promptUntil = time.Now().Add(-time.Second)
	read(true, "")
	notify(tid, "round", "completed", candidate)
	s.syncTurn(turn{ID: "next", Status: "completed"})
	notify(tid, "round", "completed", "late")
	read(true, "")
	if len(c.states) != 1 || len(c.requests) != 0 {
		t.Fatal("unexpected subscription or request")
	}
}
