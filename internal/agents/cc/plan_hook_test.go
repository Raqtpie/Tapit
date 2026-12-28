//go:build unix

package cc

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	phSession = "1e20b2ac-3c15-4cdb-82f9-5dee10f27197"
	phPrompt  = "7b826f18-65f2-44f7-aba1-8e49d9000b88"
	phCall    = "toolu_plugin_6c2f72b4a5e84d3599678a6c57a6c314"
	phBase    = `"session_id":"` + phSession + `","prompt_id":"` + phPrompt + `","cwd":"/tmp/合成 project","permission_mode":"plan","tool_name":"ExitPlanMode","tool_input":{}`
	phInput   = `{"hook_event_name":"PermissionRequest",` + phBase + `}`
	phPre     = `{"hook_event_name":"PreToolUse","tool_use_id":"` + phCall + `",` + phBase + `}`
	phAnswer  = `{"sid":"` + phSession + `","prompt":"` + phPrompt + `","decision":"exit"}`
	phPass    = "{}\n"
)

func phSocket(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	// The default test directory on macOS can exceed the Unix socket path limit.
	dir, err := os.MkdirTemp("/tmp", "ph-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	s := &http.Server{Handler: handler}
	t.Cleanup(func() { s.Close(); l.Close() })
	if err = os.Chmod(sock, 0600); err != nil {
		t.Fatal(err)
	}
	go s.Serve(l)
	return sock
}

func phRun(t *testing.T, ctx context.Context, socket, input, expected string) {
	t.Helper()
	var output strings.Builder
	if err := RunPlanHook(ctx, socket, strings.NewReader(input), &output); err != nil || output.String() != expected {
		t.Fatalf("hook returned %q, %v, want %q", output.String(), err, expected)
	}
}

func TestPlanHookPrivateEnvelope(t *testing.T) {
	const start = `{"sid":"` + phSession + `","path":"/tmp/合成 project","phase":"`
	const rest = `","prompt":"` + phPrompt + `"`
	seen := make(chan string, 2)
	sock := phSocket(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Host != "localhost" || r.RequestURI != "/plan/native" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("unexpected bridge request")
		}
		body, _ := io.ReadAll(r.Body)
		seen <- string(body)
		// An exit decision on a pre-event must never reach the host.
		io.WriteString(w, phAnswer)
	})
	ctx := t.Context()
	phRun(t, ctx, sock, phPre, phPass)
	input := strings.TrimSuffix(phInput, "}") + `,"session_title":"sensitive","model":"private","effort":"high","transcript_path":"/private","context_window":{"used":21},"session_root_dir":"/tmp/合成 project"}`
	phRun(t, ctx, sock, input, `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow","updatedInput":{}}}}`+"\n")
	end := `,"ppid":` + strconv.Itoa(os.Getppid()) + "}"
	if len(seen) != 2 || <-seen != start+"pre"+rest+`,"call":"`+phCall+`"`+end || <-seen != start+"request"+rest+end {
		t.Fatal("bridge should receive only the allowlisted event fields")
	}
}

func TestPlanHookIgnoresUnrelatedInput(t *testing.T) {
	var count atomic.Int32
	sock := phSocket(t, func(w http.ResponseWriter, _ *http.Request) { count.Add(1); io.WriteString(w, phAnswer) })
	for name, extra := range map[string]string{
		"subagent": `"agent_id":"sub"`, "null-agent": `"agent_id":null`, "mcp": `"mcp_server":"x"`,
		"different-root": `"session_root_dir":"/other"`, "request-call": `"tool_use_id":"id"`,
		"unknown": `"planFilePath":"/tmp/file"`, "alias": `"TOOL_INPUT":{}`, "duplicate": `"tool_input":{}`,
		"escaped-duplicate": `"tool_\u0069nput":{"plan":""}`,
		"suggestion":        `"permission_suggestions":[{"type":"setMode"}]`,
		"bad-suggestion":    `"permission_suggestions":null`,
	} {
		t.Run(name, func(t *testing.T) {
			phRun(t, t.Context(), sock, strings.TrimSuffix(phInput, "}")+","+extra+"}", phPass)
		})
	}
	for _, field := range []string{`{"plan":"text"}`, `{"plan":""}`, `{"planFilePath":""}`, `{"allowedPrompts":[]}`, `{"unknown":null,"unknown":null}`, "null", "[]", "false", `"{}"`} {
		phRun(t, t.Context(), sock, strings.Replace(phInput, "{}", field, 1), phPass)
	}
	for _, input := range []string{
		"{}", phInput + " {}", phInput + strings.Repeat(" ", 32<<10), phInput[:len(phInput)-1],
		strings.Replace(phInput, "PermissionRequest", "PostToolUse", 1), strings.Replace(phInput, "ExitPlanMode", "Other", 1),
		strings.Replace(phInput, `"plan"`, `"default"`, 1), strings.Replace(phInput, "tool_input", "other", 1),
		strings.Replace(phInput, phSession, "local_123", 1), strings.Replace(phInput, phPrompt, "00000000-0000-0000-0000-000000000000", 1),
		strings.Replace(phInput, phPrompt, "", 1), strings.Replace(phInput, `"`+phPrompt+`"`, "null", 1),
		strings.Replace(phInput, `"`+phPrompt+`"`, "false", 1),
		strings.Replace(phInput, phPrompt, strings.ToUpper(phPrompt), 1), strings.Replace(phInput, phSession, "{"+phSession+"}", 1),
		strings.Replace(phPre, phCall, "", 1), strings.Replace(phPre, phCall, `invalid\n`, 1),
		strings.Replace(phPre, phCall, strings.Replace(phCall, "plugin_", "", 1), 1),
		strings.Replace(phPre, phCall, phCall[:len(phCall)-1], 1),
		strings.Replace(phPre, phCall, phCall+"a", 1),
		strings.Replace(phPre, phCall, strings.Replace(phCall, "6c", "6C", 1), 1),
		strings.Replace(phInput, "/tmp/", "relative/", 1), strings.Replace(phInput, "/tmp/", "/tmp/../", 1),
		strings.Replace(phInput, "/tmp/", `/tmp/\u0000`, 1), strings.Replace(phInput, "/tmp/", `/tmp/\ud800`, 1),
		strings.Replace(phInput, "/tmp/", "/tmp/\xff", 1),
	} {
		phRun(t, t.Context(), sock, input, phPass)
	}
	if n := count.Load(); n != 0 {
		t.Fatalf("%d unrelated inputs reached the socket", n)
	}
}

func TestPlanHookResponseMustMatch(t *testing.T) {
	for name, body := range map[string]string{
		"explicit-deny":  strings.Replace(phAnswer, `"exit"`, `"deny"`, 1),
		"other-session":  strings.Replace(phAnswer, phSession, phPrompt, 1),
		"other-prompt":   strings.Replace(phAnswer, phPrompt, phSession, 1),
		"missing-prompt": strings.Replace(phAnswer, `"prompt":"`+phPrompt+`",`, "", 1),
		"unexpected":     strings.Replace(phAnswer, "exit", "allow", 1),
		"case":           strings.Replace(phAnswer, "decision", "Decision", 1),
		"duplicate":      strings.Replace(phAnswer, `"decision"`, `"decision":"deny","decision"`, 1),
		"extra":          strings.Replace(phAnswer, "}", `,"updatedInput":{}}`, 1),
		"trailing":       phAnswer + " {}", "large": phAnswer + strings.Repeat(" ", 1024),
		"unknown": "{}", "empty": "", "failure": phAnswer, "redirect": phAnswer,
	} {
		t.Run(name, func(t *testing.T) {
			var count atomic.Int32
			socket := phSocket(t, func(w http.ResponseWriter, r *http.Request) {
				if count.Add(1) == 1 {
					switch name {
					case "failure":
						w.WriteHeader(http.StatusServiceUnavailable)
					case "redirect":
						w.Header().Set("Location", "/other")
						w.WriteHeader(http.StatusTemporaryRedirect)
					}
				}
				io.WriteString(w, body)
			})
			want := phPass
			if name == "explicit-deny" {
				want = `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny"}}}` + "\n"
			}
			phRun(t, t.Context(), socket, phInput, want)
			if count.Load() != 1 {
				t.Fatal("bridge was retried or redirect followed")
			}
		})
	}
}

func TestPlanHookUnavailable(t *testing.T) {
	sock := phSocket(t, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("insecure socket or cancelled input was used")
		io.WriteString(w, phAnswer)
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	phRun(t, ctx, sock, phInput, phPass)
	phRun(t, t.Context(), "s", phInput, phPass)
	phRun(t, t.Context(), sock+".absent", phInput, phPass)
	if err := os.Symlink(sock, sock+".link"); err != nil {
		t.Fatal(err)
	}
	phRun(t, t.Context(), sock+".link", phInput, phPass)
	if err := os.Chmod(sock, 0660); err != nil {
		t.Fatal(err)
	}
	phRun(t, t.Context(), sock, phInput, phPass)
	if err := os.Chmod(sock, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Dir(sock), 0750); err != nil {
		t.Fatal(err)
	}
	phRun(t, t.Context(), sock, phInput, phPass)
}

func TestPlanHookCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	reached := make(chan struct{})
	socket := phSocket(t, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		io.WriteString(w, phAnswer)
		w.(http.Flusher).Flush()
		close(reached)
		<-r.Context().Done()
	})
	var output strings.Builder
	result := make(chan error, 1)
	go func() { result <- RunPlanHook(ctx, socket, strings.NewReader(phInput), &output) }()
	select {
	case <-reached:
		cancel()
	case <-time.After(3 * time.Second):
		t.Fatal("no request")
	}
	select {
	case err := <-result:
		if err != nil || output.String() != phPass {
			t.Fatalf("cancelled reply %q, %v", output.String(), err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancellation did not close the pending request")
	}
}

type phShortWriter struct{}

func (phShortWriter) Write(b []byte) (int, error) { return len(b) - 1, nil }

func TestPlanHookIO(t *testing.T) {
	if err := RunPlanHook(t.Context(), "", strings.NewReader(phInput), phShortWriter{}); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("short write: %v", err)
	}
	r, w := io.Pipe()
	defer w.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var output strings.Builder
	result := make(chan error, 1)
	go func() { result <- RunPlanHook(ctx, "/tmp/unavailable", r, &output) }()
	if _, err := w.Write([]byte("{")); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-result:
		if err != nil || output.String() != phPass {
			t.Fatalf("partial input %q, %v", output.String(), err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancellation did not interrupt stdin")
	}
}

func TestPlanHookReplyWithoutPromptMustEchoNonce(t *testing.T) {
	input := strings.Replace(phInput, `"prompt_id":"`+phPrompt+`",`, "", 1)
	for _, what := range []string{"correct", "missing", "other", "both", "null"} {
		t.Run(what, func(t *testing.T) {
			sock := phSocket(t, func(w http.ResponseWriter, r *http.Request) {
				fields := planHookFields(r.Body, planHookInLimit, "sid", "phase", "path", "ppid", "nonce")
				n := planHookString(fields["nonce"])
				if !planHookUUID(n) || string(fields["ppid"]) != strconv.Itoa(os.Getppid()) {
					t.Error("missing origin or nonce")
				}
				parts := `,"nonce":"` + n + `"`
				switch what {
				case "missing":
					parts = ""
				case "other":
					parts = `,"nonce":"` + phPrompt + `"`
				case "both":
					parts += `,"prompt":"` + phPrompt + `"`
				case "null":
					parts += `,"prompt":null`
				}
				_, _ = io.WriteString(w, `{"sid":"`+phSession+`","decision":"exit"`+parts+"}")
			})
			want := planHookPass
			if what == "correct" {
				want = planHookExit
			}
			phRun(t, t.Context(), sock, input, want)
		})
	}
}
