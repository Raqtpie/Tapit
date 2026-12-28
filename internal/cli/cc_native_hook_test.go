//go:build darwin || linux

package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCCNativeHookHiddenAndNoProfile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TAPIT_HOME", filepath.Join(home, "uninitialized"))
	var out bytes.Buffer
	if err := Run(t.Context(), []string{"--help"}, &out, &out, "test"); err != nil || strings.Contains(out.String(), "cc-native-hook") {
		t.Fatal("internal command exposed", err)
	}
	for _, args := range [][]string{nil, {"--help"}, {"--socket", "/not-opened"}, {"--root", "/tmp"}, {"--socket", "relative", "--root", "/xyz"}, {"--socket", "/xyz", "--root", "/a/../b"}, {"--socket", "x", "--root", "y", "extra"}} {
		out.Reset()
		if err := Run(t.Context(), append([]string{"cc-native-hook"}, args...), &out, &out, "test"); err != nil || out.String() != "{}\n" {
			t.Fatalf("invalid hook invocation %v: %v, %q", args, err, out.String())
		}
	}
	if files, err := os.ReadDir(home); err != nil || len(files) != 0 {
		t.Fatal("unexpected profile access", err)
	}
}

func TestCCNativeHookLiteralArguments(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "native-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "Tapit 测试 '$.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err = os.Chmod(socket, 0600); err != nil {
		t.Fatal(err)
	}
	const root = "/fixture/Tapit 测试 '$"
	const request = `{"hook_event_name":"PermissionRequest","permission_mode":"default","tool_name":"Bash","tool_input":{"command":"echo example"},"cwd":"` + root + `","session_id":"841b1456-3ee2-402d-9fa2-a4bcf822e902","prompt_id":"1c04cd26-3279-480d-b8ee-dd993aa71a29"}`
	var calls atomic.Int32
	server := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var data map[string]any
		if r.Method != "POST" || r.URL.Path != "/review/native" || json.NewDecoder(r.Body).Decode(&data) != nil ||
			data["path"] != root || data["content"] != "echo example" || data["nonce"] == nil {
			t.Error("invalid hook request")
			return
		}
		const marker = "116fa273-0b79-4abc-9d15-f8909917af79.aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		switch calls.Add(1) {
		case 1:
			fmt.Fprintf(w, `{"nonce":%q,"choice":"wait","token":%q}`, data["nonce"], marker)
		case 2:
			fmt.Fprintf(w, `{"nonce":%q,"choice":"deny","token":%q}`, data["nonce"], marker)
		case 3:
			fmt.Fprintf(w, `{"nonce":%q,"choice":"received","token":%q}`, data["nonce"], marker)
		default:
			t.Error("request should not be retried")
		}
	})}
	defer server.Close()
	go server.Serve(listener)
	run := func(path, want string) {
		t.Helper()
		var out bytes.Buffer
		cmd := ccNativeHook()
		cmd.SetIn(strings.NewReader(request))
		cmd.SetArgs([]string{"--socket", socket, "--root", path})
		cmd.SetOut(&out)
		if err := cmd.ExecuteContext(t.Context()); err != nil || out.String() != want+"\n" {
			t.Fatalf("response %q, %v", out.String(), err)
		}
	}
	run("/unselected", "{}")
	if calls.Load() != 0 {
		t.Fatal("sent payload from another project")
	}
	run(root, `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny"}}}`)
	if calls.Load() != 3 {
		t.Fatal("wrong number of decisions")
	}
}
