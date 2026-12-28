//go:build darwin

package cc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tapit/internal/agents"
	"tapit/protocol/approval"
	"tapit/protocol/session"
)

// A real child process exercises the transport's LOCAL_PEERPID association.
// No model, shell command, or external desktop application is launched.
func TestNativeHookChildProcess(t *testing.T) {
	sock, root := os.Getenv("TAPIT_TEST_NATIVE_SOCK"), os.Getenv("TAPIT_TEST_NATIVE_ROOT")
	if sock == "" || root == "" {
		return
	}
	var args []string
	if token := os.Getenv("TAPIT_TEST_NATIVE_SCOPE"); token != "" {
		args = []string{token}
	}
	if RunNativeHook(t.Context(), sock, root, os.Stdin, os.Stdout, args...) != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func TestNativeHookLiveProcess(t *testing.T) {
	for _, scenario := range []string{"write-restart", "edit-post", "bash-restart", "scoped-restart", "scoped-web", "scoped-read", "prompt-mismatch", "missing-prompt", "call-mismatch"} {
		t.Run(scenario, func(t *testing.T) {
			a, b, v := isolatedScope(t, func(a *Adapter) {
				a.UserPlugin = true
				a.EditRoot, a.CommandRoot = a.WriteRoot, a.WriteRoot
				if strings.HasPrefix(scenario, "scoped-") {
					a.SessionApprovals, a.PersistentApprovals, a.WebFetchApprovals = true, true, true
					a.SessionReadRoot = t.TempDir()
				}
			})
			v.SID = phSession
			b.engines[v.ID].sid = v.SID
			v.Turn = &turn{TID: "native-fixture", State: "running"}
			v.Mode = modeSample("default", 0)
			f := &planFixture{t: t, b: b, v: v}
			f.poll()
			cwd := b.cfg.WriteRoot
			tool := "Write"
			body := map[string]any{"file_path": filepath.Join(cwd, "sample.txt"), "content": "hello"}
			stage := v
			stage.TID, stage.Call, stage.Path, stage.Content = v.Turn.TID, nhCall, filepath.Join(cwd, "sample.txt"), "hello"
			switch scenario {
			case "edit-post":
				tool = "Edit"
				stage.Path, stage.Edit, stage.Old, stage.Content = filepath.Join(cwd, "sample.go"), true, "before", "after"
				if err := os.WriteFile(stage.Path, []byte("before\n"), 0600); err != nil {
					t.Fatal(err)
				}
				body = map[string]any{"file_path": stage.Path, "old_string": "before", "new_string": "after", "replace_all": false}
			case "scoped-web":
				tool = "WebFetch"
				stage.WebFetch, stage.Path, stage.Content = true, "https://example.test/document", "Private query"
				body = map[string]any{"url": stage.Path, "prompt": stage.Content}
			case "scoped-read":
				tool = "Read"
				stage.Read, stage.Path, stage.Content = true, filepath.Join(b.cfg.SessionReadRoot, "public.txt"), ""
				if err := os.WriteFile(stage.Path, []byte("public fixture"), 0600); err != nil {
					t.Fatal(err)
				}
				body = map[string]any{"file_path": stage.Path}
			case "bash-restart", "scoped-restart":
				tool = "Bash"
				stage.Path, stage.Command, stage.Content = cwd, true, "echo example"
				body = map[string]any{"command": stage.Content, "description": "fictitious command", "timeout": 500}
			}
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			runHook := func(kind string) <-chan string {
				t.Helper()
				data := map[string]any{"cwd": cwd, "session_id": phSession, "permission_mode": "default", "prompt_id": phPrompt,
					"hook_event_name": kind, "tool_name": tool, "tool_input": body}
				if scenario == "missing-prompt" {
					delete(data, "prompt_id")
				}
				if kind == "PermissionRequest" {
					if scenario == "prompt-mismatch" {
						delete(data, "prompt_id")
					}
					if scenario == "call-mismatch" {
						data["tool_use_id"] = "toolu_other"
					}
					data["permission_suggestions"] = []map[string]string{{"type": "addRules", "destination": "session"}}
					switch scenario {
					case "scoped-web":
						data["permission_suggestions"] = json.RawMessage(scopeSuggestion("WebFetch", "domain:example.test", "localSettings"))
					case "scoped-read":
						data["permission_suggestions"] = json.RawMessage(scopeSuggestion("Read", "/"+b.cfg.SessionReadRoot+"/**", "session"))
					case "scoped-restart":
						data["permission_suggestions"] = json.RawMessage(scopeSuggestion("Bash", stage.Content, "localSettings"))
					}
				} else {
					data["tool_use_id"] = nhCall
				}
				raw, err := json.Marshal(data)
				if err != nil {
					t.Fatal(err)
				}
				cmd := exec.CommandContext(ctx, exe, "-test.run=^TestNativeHookChildProcess$")
				cmd.Env = []string{"GORACE=atexit_sleep_ms=0", "TAPIT_TEST_NATIVE_SOCK=" + f.b.cfg.Socket, "TAPIT_TEST_NATIVE_ROOT=" + cwd}
				cmd.Env = append(cmd.Env, "TAPIT_TEST_NATIVE_SCOPE="+f.b.cfg.hookScope(tool).encode())
				cmd.Stdin = bytes.NewReader(raw)
				out := make(chan string, 1)
				go func() {
					data, err := cmd.Output()
					if err != nil {
						out <- "failed: " + err.Error()
						return
					}
					out <- string(data)
				}()
				return out
			}
			if got := <-runHook("PreToolUse"); got != planHookPass {
				t.Fatal("preflight cannot decide", got)
			}
			if w := f.post("/native-stage", stage); w.Code != 200 || !strings.Contains(w.Body.String(), `"staged":true`) {
				t.Fatalf("failed to stage native request: %d %s", w.Code, w.Body.String())
			}
			f.v.PendingCall, f.v.NativePending = nhCall, true
			f.poll()
			result := runHook("PermissionRequest")
			query := session.Read{SessionID: v.ID, Step: -1, IncludeHostLifetime: true}
			card := func() approval.Request {
				t.Helper()
				for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
					f.poll()
					raw, err := f.b.Read(ctx, query)
					if err != nil {
						t.Fatal(err)
					}
					if req, ok := raw.(approval.Request); ok {
						if req.SessionID != v.ID || req.CallID != nhCall || req.TurnID != v.Turn.TID || !req.HostManaged || req.ExpiresAtMS != 0 {
							t.Fatal("incorrect native approval")
						}
						return req
					}
					select {
					case got := <-result:
						t.Fatalf("native request ended early: %q", got)
					case <-time.After(25 * time.Millisecond):
					}
				}
				t.Fatal("missing native card")
				return approval.Request{}
			}
			if strings.HasSuffix(scenario, "mismatch") {
				if got := <-result; got != planHookPass {
					t.Fatal("mismatch must remain on desktop", got)
				}
				if raw, _ := f.b.Read(ctx, query); raw.Kind() == "approval.request" {
					t.Fatal("mismatch created a phone approval")
				}
				return
			}
			original := card()
			choice, want := "deny", planHookDeny
			if strings.HasPrefix(scenario, "scoped-") {
				if original.Details == nil || !agents.ApprovalScopeMatches("cc", *original.Details) {
					t.Fatal("missing native scope")
				}
				note := nativeHookNote{Tool: tool, Content: stage.Content, Scope: b.cfg.hookScope(tool).encode(), Offer: "localSettings"}
				switch scenario {
				case "scoped-web":
					choice, note.File = "persistent", stage.Path
				case "scoped-read":
					choice, note.File, note.Offer = "directory_session", stage.Path, "directory"
				default:
					choice = "session"
				}
				want = note.finalReply(choice)
				if want == planHookPass || want == nativeHookOnce {
					t.Fatal("expected exact scoped edit")
				}
			}
			decision := approval.Decision{Ref: original.Ref, Choice: choice}
			if strings.HasSuffix(scenario, "restart") {
				a.Shutdown()
				// The same original hook must survive an actual listener replacement.
				rt, err := a.Open(ctx)
				if err != nil {
					t.Fatal(err)
				}
				f.b = rt.(*bridge)
				updated := card()
				if updated.Ref == original.Ref || updated.CallID != original.CallID || !sameReviewDetails(updated, original) {
					t.Fatal("restart did not bind the original call to a new reference")
				}
				if err = f.b.Decide(ctx, decision); !errors.Is(err, agents.ErrApprovalUnavailable) {
					t.Fatal("stale decision reached target", err)
				}
				decision.Ref = updated.Ref
			}
			if scenario == "edit-post" {
				if got := <-runHook("PostToolUse"); got != planHookPass {
					t.Fatal("completion cannot decide", got)
				}
				if got := <-result; got != planHookPass {
					t.Fatal("desktop took precedence but a second decision was returned", got)
				}
			} else {
				if err := f.b.Decide(ctx, decision); err != nil {
					t.Fatal(err)
				}
				if got := <-result; got != want {
					t.Fatal("unexpected native reply", got)
				}
			}
			if err = f.b.Decide(ctx, decision); !errors.Is(err, agents.ErrApprovalUnavailable) {
				t.Fatal("duplicate decision not rejected", err)
			}
		})
	}
}
