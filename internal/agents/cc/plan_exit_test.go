//go:build darwin

package cc

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"tapit/protocol/permission"
	"tapit/protocol/session"
)

type planFixture struct {
	t     *testing.T
	b     *bridge
	v     event
	note  planHookNote
	phone permission.Read
}

func newPlanFixture(t *testing.T) *planFixture {
	t.Helper()
	_, b, v := isolatedScope(t, func(a *Adapter) { a.UserPlugin, a.DesktopModes = true, true })
	v.SID = uuid.NewString()
	b.engines[v.ID].sid = v.SID
	v.Mode = modeSample("plan", 0)
	v.Mode.Desktop = []string{"default", "auto"}
	v.Mode.CanExit = true
	f := &planFixture{t: t, b: b, v: v, phone: permission.Read{IncludePlanExit: true, SessionID: v.ID, Reader: "owner"},
		note: planHookNote{SID: v.SID, Prompt: uuid.NewString(), Path: b.cfg.Projects[0].Path, Parent: os.Getpid(),
			Call: "toolu_plugin_" + strings.ReplaceAll(uuid.NewString(), "-", ""), Phase: "pre"}}
	f.poll()
	return f
}

func (f *planFixture) post(path string, body any) *httptest.ResponseRecorder {
	f.t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		f.t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(f.t.Context(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", "http://localhost"+path, bytes.NewReader(data))
	if err != nil {
		f.t.Fatal(err)
	}
	tr := http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", f.b.cfg.Socket)
	}}
	res, err := tr.RoundTrip(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer res.Body.Close()
	w := httptest.NewRecorder()
	w.WriteHeader(res.StatusCode)
	if _, err = io.Copy(w, res.Body); err != nil {
		f.t.Fatal(err)
	}
	return w
}

func (f *planFixture) poll() {
	f.t.Helper()
	if w := f.post("/poll", f.v); w.Code != 200 || strings.Contains(w.Body.String(), "exitPlan") {
		f.t.Fatal("unexpected dispatch", w.Code, w.Body.String())
	}
}

func (f *planFixture) read(phase string) permission.Snapshot {
	f.t.Helper()
	r, err := f.b.Permissions(f.t.Context(), f.phone)
	if err != nil || !r.Valid() || r.Mode != "plan" || r.PlanExit != phase || len(r.Choices) != 0 {
		f.t.Fatal("expected", phase, "got", r, err)
	}
	return r
}

func (f *planFixture) action(phase, rev string) permission.Set {
	return permission.Set{SessionID: f.phone.SessionID, Reader: f.phone.Reader, IncludePlanExit: true,
		Mode: "plan", PlanExit: phase, Revision: rev}
}

func (f *planFixture) submit(phase, rev string) permission.Snapshot {
	f.t.Helper()
	r, err := f.b.SetPermissions(f.t.Context(), f.action(phase, rev))
	if err != nil || !r.Valid() || r.PlanExit != "waiting" || r.Revision == rev || len(r.Choices) != 0 {
		f.t.Fatal(phase, r, err)
	}
	return r
}

func (f *planFixture) reject(set permission.Set) {
	f.t.Helper()
	if _, err := f.b.SetPermissions(f.t.Context(), set); err == nil {
		f.t.Fatal("unexpectedly accepted", set.PlanExit)
	}
}

func (f *planFixture) request() string {
	f.t.Helper()
	offer := f.read("request")
	waiting := f.submit("request", offer.Revision)
	f.reject(f.action("request", offer.Revision))
	if f.read("waiting").Revision != waiting.Revision {
		f.t.Fatal("unstable waiting revision")
	}
	w := f.post("/poll", f.v)
	var c struct {
		Key, ID, SID, Op string
		Version          *uint64
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &c) != nil || c.Op != "exitPlan" ||
		c.ID != f.v.ID || c.SID != f.v.SID || c.Version == nil || *c.Version != 0 || !planHookUUID(c.Key) {
		f.t.Fatal("invalid command", w.Body.String())
	}
	f.v.Key, f.v.Mode.ExitKey, f.v.Mode.NoPlan = c.Key, c.Key, true
	f.v.Mode.CanExit = false
	f.poll()
	if w = f.post("/plan/arm", f.v); w.Code != 200 || w.Body.String() != "{\"armed\":true}\n" {
		f.t.Fatal("arm", w.Code, w.Body.String())
	}
	return waiting.Revision
}

func TestPlanExitNativeChild(t *testing.T) {
	sock := os.Getenv("TAPIT_TEST_CC_EXIT_SOCKET")
	if sock == "" {
		return
	}
	if err := RunPlanHook(t.Context(), sock, os.Stdin, os.Stdout); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func (f *planFixture) native(ctx context.Context, pre bool) string {
	data := map[string]any{"session_id": f.note.SID, "prompt_id": f.note.Prompt, "cwd": f.note.Path,
		"tool_name": "ExitPlanMode", "tool_input": map[string]string{}, "permission_mode": "plan", "hook_event_name": "PermissionRequest"}
	if pre {
		data["hook_event_name"], data["tool_use_id"] = "PreToolUse", f.note.Call
	}
	if f.note.Prompt == "" {
		delete(data, "prompt_id")
	}
	raw, _ := json.Marshal(data)
	exe, err := os.Executable()
	if err != nil {
		return "helper unavailable"
	}
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestPlanExitNativeChild$")
	cmd.Env = []string{"GORACE=atexit_sleep_ms=0", "TAPIT_TEST_CC_EXIT_SOCKET=" + f.b.cfg.Socket}
	cmd.Stdin = bytes.NewReader(raw)
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil && len(out) == 0 {
			return planHookPass
		}
		return "failed " + err.Error()
	}
	return string(out)
}

func (f *planFixture) startHook(ctx context.Context) <-chan string {
	f.t.Helper()
	if f.native(ctx, true) != planHookPass {
		f.t.Fatal("PreToolUse decided a permission")
	}
	result := make(chan string, 1)
	go func() { result <- f.native(ctx, false) }()
	// The race-instrumented child may take over a second just to spawn
	// during a parallel build. This only waits for a bound test hook.
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		f.b.mu.Lock()
		x := f.b.engines[f.v.ID].exit
		started := x != nil && x.hook != nil
		f.b.mu.Unlock()
		if started {
			return result
		}
		select {
		case got := <-result:
			f.t.Fatal("hook failed to bind", got)
		case <-time.After(time.Millisecond):
		}
	}
	f.t.Fatal("hook did not start")
	return nil
}

func (f *planFixture) expect(result <-chan string, want string) {
	f.t.Helper()
	select {
	case got := <-result:
		if got != want {
			f.t.Fatalf("got %q, want %q", got, want)
		}
	case <-time.After(2 * time.Second):
		f.t.Fatal("unreleased native request")
	}
}

func TestPlanExitPairedDecision(t *testing.T) {
	for _, action := range []string{"confirm", "cancel"} {
		t.Run(action, func(t *testing.T) {
			f := newPlanFixture(t)
			if !slices.Contains(f.b.Capabilities(), "permission.plan-exit") {
				t.Fatal("missing capability")
			}
			legacy := permission.Read{SessionID: f.v.ID}
			for _, q := range []permission.Read{legacy, {SessionID: f.v.ID, IncludePlanExit: true}, {SessionID: f.v.ID, Reader: f.phone.Reader}} {
				if r, err := f.b.Permissions(t.Context(), q); err != nil || r.PlanExit != "" || len(r.Choices) > 0 {
					t.Fatal("unnegotiated exit", r, err)
				}
			}
			rev := f.read("request").Revision
			q := f.phone
			q.Reader = "other"
			if r, err := f.b.Permissions(t.Context(), q); err != nil || r.Revision == rev || r.PlanExit != "request" {
				t.Fatal("device revisions not distinct", r, err)
			}
			wrong := f.action("request", rev)
			wrong.Reader = q.Reader
			f.reject(wrong)
			wrong = f.action("request", rev)
			wrong.Mode, wrong.PlanExit = "auto", ""
			f.reject(wrong)
			waiting := f.request()
			f.reject(f.action("cancel", waiting))
			f.reject(f.action("confirm", waiting))
			if f.post("/plan/arm", f.v).Code != 409 {
				t.Fatal("duplicate arm")
			}
			f.poll()
			f.poll()
			if f.read("waiting").Revision != waiting {
				t.Fatal("advanced before native hook")
			}
			out := f.startHook(t.Context())
			f.poll()
			if f.read("waiting").Revision != waiting {
				t.Fatal("single heartbeat was sufficient")
			}
			f.poll()
			r := f.read("confirm")
			if r.Revision == waiting || r.Revision == rev || f.read("confirm").Revision != r.Revision {
				t.Fatal("confirmation revision absent or unstable")
			}
			if alt, err := f.b.Permissions(t.Context(), q); err != nil || alt.PlanExit == "confirm" || alt.Revision == r.Revision {
				t.Fatal("different reader saw confirmation")
			}
			wrong = f.action(action, r.Revision)
			wrong.Reader = q.Reader
			f.reject(wrong)
			f.reject(f.action(action, waiting))
			f.reject(f.action("request", r.Revision))
			f.submit(action, r.Revision)
			f.reject(f.action(action, r.Revision))
			if action == "confirm" {
				select {
				case <-out:
					t.Fatal("confirmed without another Mod heartbeat")
				case <-time.After(15 * time.Millisecond):
				}
				f.poll()
				f.expect(out, planHookExit)
			} else {
				f.expect(out, planHookDeny)
			}
			f.read("desktop")
			f.v.OK = action == "confirm"
			if f.post("/plan/done", f.v).Code != 200 {
				t.Fatal("done not accepted")
			}
			late := f.v
			late.OK = !late.OK
			if f.post("/plan/done", late).Code != 409 {
				t.Fatal("replayed finish changed the result")
			}
			f.v.Mode = modeSample("plan", 0)
			f.v.Mode.CanExit = true
			f.poll()
			if action == "confirm" {
				f.read("desktop")
				f.v.Mode = modeSample("auto", 1)
				f.poll()
				if r, err := f.b.Permissions(t.Context(), f.phone); err != nil || r.Mode != "auto" || r.PlanExit != "" {
					t.Fatal("did not follow Desktop's actual mode")
				}
			} else if f.read("request").Revision == rev {
				t.Fatal("old offer replayed")
			}
		})
	}
}

func TestPlanExitHandoffTimeoutDoesNotExpireDecision(t *testing.T) {
	for _, kind := range []string{"no-pre", "no-request", "deciding"} {
		t.Run(kind, func(t *testing.T) {
			f := newPlanFixture(t)
			f.request()
			var out <-chan string
			switch kind {
			case "no-request":
				if f.native(t.Context(), true) != planHookPass {
					t.Fatal("pre returned a decision")
				}
			case "deciding":
				out = f.startHook(t.Context())
			}
			f.b.mu.Lock()
			f.b.engines[f.v.ID].exit.handshake = time.Now().Add(-2 * planHandshake)
			f.b.mu.Unlock()
			f.poll()
			f.poll()
			if kind == "deciding" {
				f.submit("cancel", f.read("confirm").Revision)
				f.expect(out, planHookDeny)
				return
			}
			f.read("desktop")
			if f.native(t.Context(), false) != planHookPass {
				t.Fatal("expired request received an answer")
			}
		})
	}
}

func TestPlanExitUncertainReturnsNativeControl(t *testing.T) {
	for _, kind := range []string{"plan-present", "lost-key", "other-key", "version", "native-reply",
		"turn", "pending", "stalled", "socket-cancel", "duplicate-request", "duplicate-pre",
		"project-changed", "disconnect", "shutdown", "mode-changed", "missing-mode"} {
		t.Run(kind, func(t *testing.T) {
			f := newPlanFixture(t)
			f.request()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			out := f.startHook(ctx)
			f.poll()
			f.poll()
			rev := f.read("confirm").Revision
			f.submit("confirm", rev)
			switch kind {
			case "plan-present":
				f.v.Mode.NoPlan = false
				f.poll()
			case "lost-key":
				f.v.Mode.ExitKey = ""
				f.poll()
			case "other-key":
				f.v.Mode.ExitKey = uuid.NewString()
				f.poll()
			case "version":
				(*f.v.Mode.Version)++
				f.poll()
			case "native-reply":
				f.v.OK = true
				if w := f.post("/plan/done", f.v); w.Code != 200 {
					t.Fatal("done was not consumed")
				}
				f.poll()
			case "turn":
				f.v.Turn = &turn{TID: "entered", State: "running"}
				if w := f.post("/turn", f.v); w.Code != 200 {
					t.Fatal(w.Code)
				}
			case "pending":
				f.v.PendingCall = "other-call"
				f.poll()
			case "stalled":
				f.b.mu.Lock()
				f.b.engines[f.v.ID].seen = time.Now().Add(-2 * modeTTL)
				f.b.mu.Unlock()
				f.poll()
			case "socket-cancel":
				cancel()
			case "duplicate-pre", "duplicate-request":
				if got := f.native(t.Context(), kind == "duplicate-pre"); got != planHookPass {
					t.Fatal("duplicate hook", got)
				}
			case "project-changed":
				p := f.b.cfg.Projects[0].Path
				if err := os.Rename(p, p+".held"); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Remove(p); _ = os.Rename(p+".held", p) })
				if err := os.Mkdir(p, 0700); err != nil {
					t.Fatal(err)
				}
				f.poll()
			case "disconnect":
				if err := os.Remove(filepath.Join(filepath.Dir(f.b.cfg.Socket), "enabled")); err != nil {
					t.Fatal(err)
				}
			case "shutdown":
				f.b.shutdown()
			case "mode-changed":
				f.v.Mode = modeSample("default", 1)
				f.poll()
			case "missing-mode":
				f.v.Mode = nil
				f.poll()
			}
			f.expect(out, planHookPass)
			f.reject(f.action("confirm", rev))
		})
	}
}

func TestPlanExitHookCorrelation(t *testing.T) {
	for _, kind := range []string{"missing-pre", "wrong-prompt", "wrong-path", "wrong-sid",
		"wrong-call-prefix", "already-seen-call", "already-seen-prompt", "duplicate-json-field"} {
		t.Run(kind, func(t *testing.T) {
			f := newPlanFixture(t)
			f.request()
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			switch kind {
			case "missing-pre":
			case "wrong-call-prefix":
				f.note.Call = "toolu_" + uuid.NewString()
				if w := f.post("/plan/native", f.note); w.Body.String() != planHookPass {
					t.Fatal(w.Body.String())
				}
			case "duplicate-json-field":
				body, _ := json.Marshal(f.note)
				w := httptest.NewRecorder()
				r := httptest.NewRequest("POST", "http://localhost/plan/native", strings.NewReader(
					strings.TrimSuffix(string(body), "}")+`,"phase":"pre"}`))
				f.b.ServeHTTP(w, r)
				if w.Body.String() != planHookPass {
					t.Fatal(w.Body.String())
				}
			default:
				if kind == "already-seen-call" || kind == "already-seen-prompt" {
					if f.native(ctx, true) != planHookPass {
						t.Fatal("pre decided a permission")
					}
					if f.post("/plan/done", f.v).Code != 200 {
						t.Fatal("done rejected")
					}
					f.v.Mode = modeSample("plan", 0)
					f.v.Mode.CanExit = true
					f.poll()
					f.request()
					if kind == "already-seen-call" {
						f.note.Prompt = uuid.NewString()
					} else {
						f.note.Call = "toolu_plugin_" + strings.ReplaceAll(uuid.NewString(), "-", "")
					}
				}
				if f.native(ctx, true) != planHookPass {
					t.Fatal("pre decided a permission")
				}
				switch kind {
				case "wrong-prompt":
					f.note.Prompt = uuid.NewString()
				case "wrong-path":
					f.note.Path = t.TempDir()
				case "wrong-sid":
					f.note.SID = uuid.NewString()
				}
			}
			if got := f.native(ctx, false); got != planHookPass || ctx.Err() != nil {
				t.Fatal("unrelated PermissionRequest was held or answered", got)
			}
			f.poll()
			f.poll()
			if r, err := f.b.Permissions(t.Context(), f.phone); err != nil || r.PlanExit == "confirm" {
				t.Fatal("native request leak", r, err)
			}
		})
	}
}

func TestPlanExitStateInvalidation(t *testing.T) {
	for _, kind := range []string{"user", "desktop", "invalid-session", "preflight-changed", "busy", "stale-offer", "missing-reader", "deadline"} {
		t.Run(kind, func(t *testing.T) {
			f := newPlanFixture(t)
			req := f.action("request", f.read("request").Revision)
			switch kind {
			case "user", "desktop":
				f.b.cfg.UserPlugin = kind != "user"
				f.b.cfg.DesktopModes = kind != "desktop"
				if slices.Contains(f.b.Capabilities(), "permission.plan-exit") {
					t.Fatal("capability outside user plugin + desktop modes")
				}
			case "invalid-session":
				f.v.SID = "cli"
				f.b.engines[f.v.ID].sid = f.v.SID
				f.poll()
			case "preflight-changed":
				f.v.Mode.CanExit = false
				f.poll()
				f.v.Mode.CanExit = true
				f.poll()
			case "busy":
				f.v.Turn = &turn{State: "running", TID: "x"}
				f.poll()
			case "stale-offer":
				(*f.v.Mode.Version)++
				f.poll()
			case "missing-reader":
				req.Reader = ""
			case "deadline":
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				if _, err := f.b.SetPermissions(ctx, req); err == nil {
					t.Fatal("cancelled set accepted")
				}
				return
			}
			f.reject(req)
		})
	}
}

func TestPlanExitReuseAfterNativeRefusal(t *testing.T) {
	for _, kind := range []string{"same-prompt", "before-first-turn", "replayed-call"} {
		t.Run(kind, func(t *testing.T) {
			f := newPlanFixture(t)
			if kind == "before-first-turn" {
				f.note.Prompt = ""
			}
			f.request()
			out := f.startHook(t.Context())
			f.poll()
			f.poll()
			prev := f.read("confirm")
			f.submit("cancel", prev.Revision)
			f.expect(out, planHookDeny)
			if w := f.post("/plan/done", f.v); w.Code != 200 {
				t.Fatal(w.Code)
			}
			oldKey := f.v.Key
			f.v.Mode = modeSample("plan", 0)
			f.v.Mode.CanExit = true
			f.poll()
			f.request()
			if oldKey == f.v.Key {
				t.Fatal("exit key reused")
			}
			f.reject(f.action("confirm", prev.Revision))
			if kind == "replayed-call" {
				if f.native(t.Context(), true) != planHookPass {
					t.Fatal("approved a pre event")
				}
				f.read("desktop")
				return
			}
			f.note.Call = "toolu_plugin_" + strings.ReplaceAll(uuid.NewString(), "-", "")
			out = f.startHook(t.Context())
			f.poll()
			f.poll()
			next := f.read("confirm")
			if next.Revision == prev.Revision {
				t.Fatal("confirmation ticket reused")
			}
			f.submit("confirm", next.Revision)
			f.poll()
			f.expect(out, planHookExit)
		})
	}
}

func TestPlanExitIdentityConflicts(t *testing.T) {
	for _, kind := range []string{"absent-pre-prompt", "absent-request-prompt", "wrong-parent",
		"wrong-engine", "no-unix-peer", "same-sid-two-engines"} {
		t.Run(kind, func(t *testing.T) {
			f := newPlanFixture(t)
			f.request()
			switch kind {
			case "absent-pre-prompt", "absent-request-prompt":
				if kind == "absent-pre-prompt" {
					f.note.Prompt = ""
				}
				if f.native(t.Context(), true) != planHookPass {
					t.Fatal("decided on PreToolUse")
				}
				if kind == "absent-pre-prompt" {
					f.note.Prompt = uuid.NewString()
				} else {
					f.note.Prompt = ""
				}
				if f.native(t.Context(), false) != planHookPass {
					t.Fatal("prompt mismatch")
				}
			case "wrong-parent":
				f.b.mu.Lock()
				n := f.note
				n.Parent = os.Getpid() + 10
				f.b.beginPlanHook(context.WithValue(t.Context(), planPeerKey{}, os.Getpid()+11), n)
				f.b.mu.Unlock()
			case "wrong-engine", "no-unix-peer":
				v := f.v
				if kind == "wrong-engine" {
					v.peerPID = os.Getpid() + 1
				}
				f.b.mu.Lock()
				f.b.handle("/poll", v)
				f.b.mu.Unlock()
			case "same-sid-two-engines":
				self := *f.v.Self
				self.ID = otherID
				v := f.v
				v.ID = otherID
				v.Self = &self
				if f.post("/poll", v).Code != 200 {
					t.Fatal("unable to register second fixture")
				}
			}
			f.read("desktop")
		})
	}
}

// A still-polling engine must not keep a discovered project alive after the
// original directory is replaced at the same path.
func TestPlanExitDiscoveryRequiresLiveProject(t *testing.T) {
	_, b, root := discoveryFixture(t, false)
	v := discoveryEvent(filepath.Join(root, "one/repo"))
	status, rows := discoveryRequest(b, v)
	if status != 200 || len(rows) != 1 {
		t.Fatal(status, rows)
	}
	v.Project = rows[0].ID
	v.Self = &session.Info{Project: v.Project, ID: v.ID, Title: "Fixture"}
	if b.handle("/poll", v) == nil || b.live(v.ID) == nil {
		t.Fatal("missing fixture")
	}
	if err := os.Rename(v.Path, v.Path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(v.Path, 0700); err != nil {
		t.Fatal(err)
	}
	if b.live(v.ID) != nil {
		t.Fatal("replaced discovered workspace remained live")
	}
}
