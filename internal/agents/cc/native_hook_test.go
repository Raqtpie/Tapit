//go:build darwin || linux

package cc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	nhRoot    = "/private/tmp/Fixture-44"
	nhCall    = "toolu_FIX01WA3_0_0"
	nhToken   = "116fa273-0b79-4abc-9d15-f8909917af79.aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	nhFile    = nhRoot + "/sample.txt"
	nhFixture = `{"hook_event_name":"PermissionRequest","session_id":"` + phSession + `","prompt_id":"` + phPrompt + `","cwd":"` + nhRoot + `","permission_mode":"default","tool_name":"Write","tool_input":{"file_path":"` + nhFile + `","content":"example"},"permission_suggestions":[{"type":"addRules","destination":"session"}],"transcript_path":"/never/open","context_window":500,"model":"offline","effort":"high"}`
)

func nhTool(tool, input string) string {
	return strings.Replace(strings.Replace(nhFixture, `"Write"`, `"`+tool+`"`, 1), `{"file_path":"`+nhFile+`","content":"example"}`, input, 1)
}
func nhRun(t *testing.T, ctx context.Context, socket, in, want string) {
	t.Helper()
	var out bytes.Buffer
	if err := RunNativeHook(ctx, socket, nhRoot, strings.NewReader(in), &out); err != nil || out.String() != want {
		t.Fatalf("unexpected response %q, err=%v, want %q", out.String(), err, want)
	}
}
func TestNativeHookFields(t *testing.T) {
	for _, fixture := range []struct{ input, tool, file, old, content string }{
		{nhFixture, "Write", nhFile, "", "example"},
		{strings.Replace(nhFixture, `"example"`, `""`, 1), "Write", nhFile, "", ""},
		{nhTool("Edit", `{"file_path":"`+nhRoot+`/sample.go","old_string":"before","new_string":"after","replace_all":false}`), "Edit", nhRoot + "/sample.go", "before", "after"},
		{nhTool("Edit", `{"file_path":"`+nhRoot+`/sample.go","old_string":"before","new_string":""}`), "Edit", nhRoot + "/sample.go", "before", ""},
		{nhTool("Bash", `{"command":"echo one && echo two | cat"}`), "Bash", "", "", "echo one && echo two | cat"},
		{nhTool("Bash", `{"command":"echo ok","description":"local test","timeout":1500,"run_in_background":false,"dangerouslyDisableSandbox":false}`), "Bash", "", "", "echo ok"},
	} {
		n, ok := readNativeHook(strings.NewReader(fixture.input), nhRoot)
		if !ok || n.Tool != fixture.tool || n.Path != nhRoot || n.File != fixture.file || n.Content != fixture.content || n.Old != fixture.old || n.SID != phSession || n.Prompt != phPrompt || n.Call != "" || !planHookUUID(n.Nonce) {
			t.Fatalf("unexpected native event: %#v, %v", n, ok)
		}
	}
	noPrompt := strings.Replace(nhFixture, `"prompt_id":"`+phPrompt+`",`, "", 1)
	v, ok := readNativeHook(strings.NewReader(noPrompt), nhRoot)
	if !ok || v.Prompt != "" || v.Phase != "request" {
		t.Fatal("must distinguish absent prompt from empty prompt")
	}
	for name, phase := range map[string]string{"PreToolUse": "pre", "PostToolUse": "post", "PostToolUseFailure": "failure"} {
		jsonEvent := strings.Replace(nhFixture, `"PermissionRequest"`, `"`+name+`","tool_use_id":"`+nhCall+`"`, 1)
		if phase == "post" {
			jsonEvent = strings.Replace(jsonEvent, `"context_window"`, `"duration_ms":2,"tool_response":{"output":"PRIVATE"},"context_window"`, 1)
		}
		if phase == "failure" {
			jsonEvent = strings.Replace(jsonEvent, `"context_window"`, `"error":"PRIVATE","is_interrupt":false,"context_window"`, 1)
		}
		n, ok := readNativeHook(strings.NewReader(jsonEvent), nhRoot)
		if !ok || n.Phase != phase || n.Call != nhCall || n.Nonce != "" {
			t.Fatalf("failed %s", name)
		}
		raw, _ := json.Marshal(n)
		if strings.Contains(string(raw), "PRIVATE") || strings.Contains(string(raw), "suggestions") || strings.Contains(string(raw), "transcript") {
			t.Fatal("forwarded private envelope")
		}
	}
}
func TestNativeHookInvalidEvents(t *testing.T) {
	change := func(from, to string) string { return strings.Replace(nhFixture, from, to, 1) }
	for i, bad := range []string{
		nhFixture + " {}", strings.Repeat(" ", nativeHookInLimit) + nhFixture,
		change("default", "plan"), change("default", "auto"), change("default", "bypassPermissions"),
		change("default", "acceptEdits"), change("PermissionRequest", "PreToolUse"),
		change(phPrompt, ""), change(phSession, "x"), change(nhRoot, "/private/tmp/other"),
		change(`"cwd":`, `"agent_id":"child","cwd":`), change(`"cwd":`, `"mcp_server":"other","cwd":`),
		change(`"cwd":`, `"cwd":"ignored","cwd":`), change(`"cwd":`, `"Cwd":`),
		change(`"cwd":`, `"session_root_dir":"/other","cwd":`),
		change(`"content"`, `"content":"first","content"`), change(`"example"`, `null`),
		change(`"example"`, `"\ud800"`), change(`"example"`, `"\u0000"`), change("example", strings.Repeat("𐌀", 2049)),
		change(nhFile, nhRoot+"/../secret.txt"), change(nhFile, "/outside/sample.txt"),
		nhTool("Bash", `{"command":"echo ok","run_in_background":true}`),
		nhTool("Bash", `{"command":"echo ok","extraPermission":true}`),
		nhTool("Bash", `{"command":"echo ok","extraPermission":"false"}`),
		nhTool("Bash", `{"command":"echo ok","dangerouslyDisableSandbox":true}`),
		nhTool("Bash", `{"command":"echo ok","run_in_background":null}`),
		nhTool("Bash", `{"command":"echo ok","timeout":-1}`),
		nhTool("Bash", `{"command":"echo ok","timeout":1.25}`),
		nhTool("Bash", `{"command":"echo ok","unknown":true,"unknown":false}`),
		nhTool("Bash", `{"command":"echo ok\necho bad"}`),
		nhTool("Edit", `{"file_path":"`+nhRoot+`/sample.go","old_string":"a","new_string":"b","replace_all":true}`),
		nhTool("Edit", `{"file_path":"`+nhRoot+`/sample.go","old_string":"a","new_string":null}`),
		nhTool("Edit", `{"file_path":"`+nhRoot+`/config.go","old_string":"a","new_string":"b"}`),
	} {
		if _, ok := readNativeHook(strings.NewReader(bad), nhRoot); ok {
			t.Fatalf("case %d should remain in Desktop", i)
		}
	}
}

func TestNativeHookRoundTrip(t *testing.T) {
	for _, choice := range []string{"once", "deny"} {
		t.Run(choice, func(t *testing.T) {
			var calls atomic.Int32
			var initial atomic.Value
			sock := phSocket(t, func(w http.ResponseWriter, r *http.Request) {
				data, err := io.ReadAll(r.Body)
				if err != nil || r.URL.Path != "/review/native" || r.Method != "POST" || r.Host != "localhost" ||
					bytes.Contains(data, []byte("suggestions")) || bytes.Contains(data, []byte("transcript")) {
					t.Error("unexpected private envelope")
					return
				}
				var n nativeHookNote
				if json.Unmarshal(data, &n) != nil || !planHookUUID(n.Nonce) || n.Parent != os.Getppid() || n.SID != phSession || n.Prompt != phPrompt || n.Phase != "request" {
					t.Error("invalid note")
					return
				}
				state := ""
				switch calls.Add(1) {
				case 1:
					if n.Token != "" || n.Received != "" {
						t.Error("unexpected state on open")
					}
					initial.Store(n)
					state = "wait"
				case 2:
					if n.Token != nhToken || n.Received != "" {
						t.Error("missing pending marker")
					}
					state = choice
				case 3:
					if n.Token != nhToken || n.Received != choice {
						t.Error("missing receipt")
					}
					state = "received"
				default:
					t.Error("repeated final acknowledgement")
					return
				}
				n.Token, n.Received = "", ""
				if n != initial.Load().(nativeHookNote) {
					t.Error("request changed between polls")
					return
				}
				fmt.Fprintf(w, `{"nonce":%q,"choice":%q,"token":%q}`, n.Nonce, state, nhToken)
			})
			want := nativeHookOnce
			if choice == "deny" {
				want = planHookDeny
			}
			nhRun(t, t.Context(), sock, nhFixture, want)
			if calls.Load() != 3 {
				t.Fatal("unexpected request count")
			}
		})
	}
}

func TestNativeHookNoAmbiguousAnswer(t *testing.T) {
	for _, tc := range []string{"no-hello", "mismatched-nonce", "mismatched-token", "extra-field", "duplicate-reply", "missing-receipt", "lost-receipt", "non-approval", "redirect", "missing-token", "malformed"} {
		t.Run(tc, func(t *testing.T) {
			var count atomic.Int32
			sock := phSocket(t, func(w http.ResponseWriter, r *http.Request) {
				var n nativeHookNote
				if json.NewDecoder(r.Body).Decode(&n) != nil {
					t.Error("bad request")
					return
				}
				num := count.Add(1)
				if num > 3 {
					t.Error("unexpected retry")
					return
				}
				state, marker, extra := "wait", nhToken, ""
				if num == 2 {
					state = "once"
				}
				if num == 3 {
					state = "received"
				}
				switch tc {
				case "no-hello", "non-approval":
					state = "once"
				case "mismatched-nonce":
					if num == 2 {
						n.Nonce = phPrompt
					}
				case "mismatched-token":
					if num == 2 {
						marker = strings.Replace(nhToken, "aaaa", "bbbb", 1)
					}
				case "extra-field":
					extra = `,"updatedPermissions":[]`
				case "duplicate-reply":
					extra = `,"choice":"once"`
				case "missing-token":
					marker = ""
				case "missing-receipt":
					if num == 3 {
						return
					}
				case "lost-receipt":
					if num == 3 {
						c, _, e := w.(http.Hijacker).Hijack()
						if e != nil {
							t.Error(e)
						} else {
							c.Close()
						}
						return
					}
				case "redirect":
					w.Header().Set("Location", "/else")
					w.WriteHeader(301)
				case "malformed":
					io.WriteString(w, "{}")
					return
				}
				fmt.Fprintf(w, `{"nonce":%q,"choice":%q,"token":%q%s}`, n.Nonce, state, marker, extra)
			})
			in := nhFixture
			if tc == "non-approval" {
				in = strings.Replace(in, `"PermissionRequest"`, `"PreToolUse","tool_use_id":"`+nhCall+`"`, 1)
			}
			nhRun(t, t.Context(), sock, in, phPass)
			if tc == "lost-receipt" && count.Load() != 3 {
				t.Fatal("lost receipt was retried")
			}
		})
	}
}

func TestNativeHookPrivateSocketOrCancellation(t *testing.T) {
	var hits atomic.Int32
	sock := phSocket(t, func(w http.ResponseWriter, r *http.Request) { hits.Add(1) })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	nhRun(t, ctx, sock, nhFixture, phPass)
	if err := os.Symlink(sock, sock+".link"); err != nil {
		t.Fatal(err)
	}
	nhRun(t, t.Context(), sock+".link", nhFixture, phPass)
	if err := os.Chmod(sock, 0660); err != nil {
		t.Fatal(err)
	}
	nhRun(t, t.Context(), sock, nhFixture, phPass)
	if err := os.Chmod(sock, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Dir(sock), 0755); err != nil {
		t.Fatal(err)
	}
	nhRun(t, t.Context(), sock, nhFixture, phPass)
	if hits.Load() != 0 {
		t.Fatal("invalid input reached peer")
	}
}

func TestNativeHookRebindAfterWait(t *testing.T) {
	var count atomic.Int32
	sock := phSocket(t, func(w http.ResponseWriter, r *http.Request) {
		var n nativeHookNote
		if json.NewDecoder(r.Body).Decode(&n) != nil {
			t.Error("bad request")
			return
		}
		state := ""
		switch count.Add(1) {
		case 1:
			state = "wait"
		case 2:
			state = "retry"
		case 3:
			if n.Token != nhToken {
				t.Error("changed marker after reconnect")
			}
			state = "deny"
		case 4:
			state = "received"
		default:
			t.Error("unexpected retry")
			return
		}
		fmt.Fprintf(w, `{"nonce":%q,"choice":%q,"token":%q}`, n.Nonce, state, nhToken)
	})
	for _, name := range []string{"enabled", pendingPrefix + nhToken} {
		if err := os.WriteFile(filepath.Join(filepath.Dir(sock), name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	nhRun(t, ctx, sock, nhFixture, planHookDeny)
	if count.Load() != 4 {
		t.Fatal("wrong reply count")
	}
}

func TestNativeHookManifest(t *testing.T) {
	cfg := settings{Socket: "/tmp/test ' $/cc.sock", UserPlugin: true, DesktopModes: true,
		CommandRoot: nhRoot, EditRoot: nhRoot + "-edit", WriteRoot: nhRoot + "-write"}
	for _, variant := range []string{"all", "single", "project", "inline", "unselected"} {
		t.Run(variant, func(t *testing.T) {
			local := cfg
			if variant == "project" {
				local.UserPlugin = false
			}
			if variant == "inline" {
				local.Launch = &launchSpec{Probe: true}
			}
			if variant == "single" {
				local.DesktopModes = false
				local.EditRoot, local.CommandRoot = "", ""
			}
			if variant == "unselected" {
				local.WriteRoot, local.EditRoot, local.CommandRoot, local.DesktopModes = "", "", "", false
			}
			dir := t.TempDir()
			if err := stage(dir, local, project{Market: "tapit-cc-012345abcdef"}); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(dir, "tapit-cc", "hooks", "hooks.json"))
			if err != nil {
				t.Fatal(err)
			}
			var m struct {
				Hooks map[string][]struct {
					Matcher string
					Hooks   []struct {
						Type, Command, OnFailure string
						Args                     []string
						Timeout                  int
					}
				}
			}
			if err = json.Unmarshal(data, &m); err != nil {
				t.Fatal(err)
			}
			if variant == "project" || variant == "inline" || variant == "unselected" {
				if m.Hooks != nil {
					t.Fatal("unexpected registration")
				}
				return
			}
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			targets := map[string]string{"Write": local.WriteRoot}
			if variant == "all" {
				targets["Bash"], targets["Edit"] = local.CommandRoot, local.EditRoot
			}
			if runtime.GOOS != "darwin" {
				clear(targets)
			}
			for _, kind := range []string{"PreToolUse", "PermissionRequest", "PostToolUse", "PostToolUseFailure"} {
				rules := m.Hooks[kind]
				if variant == "all" && (kind == "PreToolUse" || kind == "PermissionRequest") {
					if len(rules) == 0 || rules[0].Matcher != "ExitPlanMode" {
						t.Fatal("lost plan registration")
					}
					rules = rules[1:]
				}
				if len(rules) != len(targets) {
					t.Fatalf("unexpected rule count for %s", kind)
				}
				for _, rule := range rules {
					if len(rule.Hooks) != 1 {
						t.Fatal("incorrect hook count")
					}
					h := rule.Hooks[0]
					want := []string{"cc-native-hook", "--socket", cfg.Socket, "--root", targets[rule.Matcher]}
					if h.Type != "command" || h.Command != exe || h.OnFailure != "continue" || !slices.Equal(h.Args, want) ||
						(kind == "PermissionRequest" && h.Timeout <= 7200) || (kind != "PermissionRequest" && h.Timeout > 5) {
						t.Fatalf("unexpected hook for %s/%s", kind, rule.Matcher)
					}
				}
			}
		})
	}
}
