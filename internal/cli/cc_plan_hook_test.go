//go:build unix

package cli

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCCPlanHookHiddenAndNoProfile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TAPIT_HOME", filepath.Join(home, "uninitialized"))
	var out bytes.Buffer
	if err := Run(t.Context(), []string{"--help"}, &out, &out, "test"); err != nil || strings.Contains(out.String(), "cc-plan-hook") {
		t.Fatal("hook exposed in help", err)
	}
	for _, args := range [][]string{nil, {"--help"}, {"--socket"}, {"--socket", "relative"}, {"--socket", "/a", "--socket", "/b"}} {
		out.Reset()
		if err := Run(t.Context(), append([]string{"cc-plan-hook"}, args...), &out, &out, "test"); err != nil || out.String() != "{}\n" {
			t.Fatal("invalid hook invocation must return control to Desktop", err, out.String())
		}
	}
	if files, err := os.ReadDir(home); err != nil || len(files) != 0 {
		t.Fatal("hook must not initialize a profile", err)
	}
}

func TestCCPlanHookExecArguments(t *testing.T) {
	// Keep the socket name short on Darwin, even when TMPDIR is long.
	dir, err := os.MkdirTemp("/tmp", "tapit-plan-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "Tapit's 测试 $.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := os.Chmod(socket, 0600); err != nil {
		t.Fatal(err)
	}
	const ids = `"sid":"841b1456-3ee2-402d-9fa2-a4bcf822e902","prompt":"1c04cd26-3279-480d-b8ee-dd993aa71a29"`
	const request = `{"hook_event_name":"PermissionRequest","permission_mode":"plan","tool_name":"ExitPlanMode","tool_input":{},"cwd":"/fixture","session_id":"841b1456-3ee2-402d-9fa2-a4bcf822e902","prompt_id":"1c04cd26-3279-480d-b8ee-dd993aa71a29"}`
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/plan/native" {
			t.Error("unexpected request")
		}
		io.WriteString(w, "{"+ids+`,"decision":"deny"}`)
	})}
	defer server.Close()
	go server.Serve(l)
	run := func(want string) {
		t.Helper()
		var out bytes.Buffer
		cmd := ccPlanHook()
		cmd.SetArgs([]string{"--socket", socket})
		cmd.SetOut(&out)
		cmd.SetIn(strings.NewReader(request))
		if err := cmd.ExecuteContext(t.Context()); err != nil || out.String() != want+"\n" {
			t.Fatal("unexpected hook response", err, out.String())
		}
	}
	run(`{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny"}}}`)
	if err := server.Close(); err != nil {
		t.Fatal(err)
	}
	run("{}")
}
