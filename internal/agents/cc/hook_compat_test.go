//go:build darwin || linux

package cc

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"tapit/protocol/session"
)

func TestHostHookExtensionProjection(t *testing.T) {
	const extra = `"extra":{"future":{"key":[1,true,null,"private"]}},`
	withExtension := func(raw string) string { return "{" + extra + raw[1:] }
	for _, raw := range []string{phInput, phPre} {
		orig, ok := readPlanHook(strings.NewReader(raw))
		if !ok {
			t.Fatal("invalid baseline plan")
		}
		incoming := strings.Replace(withExtension(raw), `"tool_input":{}`, `"tool_input":{"future":"private"}`, 1)
		got, ok := readPlanHook(strings.NewReader(incoming))
		if !ok || orig != got {
			t.Fatal("plan metadata caused a mismatch")
		}
		for _, bad := range []string{`"agent_id":null`, `"mcp_server":"other"`, `"planFilePath":""`, `"plan":"private"`, `"updatedPermissions":[]`, `"extra":2`, `"e\u0078tra":2`, `"Tool_Input":{}`} {
			if _, ok := readPlanHook(strings.NewReader("{" + bad + "," + incoming[1:])); ok {
				t.Fatal("ambiguous plan accepted", bad)
			}
		}
	}
	if f := planHookFields(strings.NewReader(`{"choice":"once","future":"metadata"}`), 1024, "choice"); f != nil {
		t.Fatal("private receipt must retain strict schema")
	}
	for _, tc := range []struct {
		tool, input string
		scope       hookScope
	}{
		{"Write", `{"file_path":"` + nhFile + `","content":"safe","append":false}`, hookScope{}},
		{"Edit", `{"file_path":"` + nhRoot + `/sample.go","old_string":"before","new_string":"after","replace_all":false}`, hookScope{}},
		{"Bash", `{"command":"echo sample","timeout":100,"run_in_background":false}`, hookScope{}},
		{"Read", `{"file_path":"` + nhFile + `"}`, hookScope{Tool: "Read", Directory: nhRoot}},
		{"WebFetch", `{"url":"https://example.test/hello","prompt":"Read"}`, hookScope{Tool: "WebFetch"}},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			parse := func(input string) (nativeHookNote, bool) {
				event := withExtension(nhTool(tc.tool, input))
				if tc.scope.Tool != "" {
					return readNativeHook(strings.NewReader(event), nhRoot, tc.scope.encode())
				}
				return readNativeHook(strings.NewReader(event), nhRoot)
			}
			baseline, ok := parse(tc.input)
			if !ok {
				t.Fatal("invalid baseline input")
			}
			got, ok := parse(withExtension(tc.input))
			if !ok {
				t.Fatal("metadata broke an existing tool")
			}
			got.Nonce = baseline.Nonce
			if got != baseline {
				t.Fatal("unexpected metadata leaked into local approval")
			}
			for _, bad := range []string{"{" + extra + withExtension(tc.input)[1:],
				`{"e\u0078tra":1,` + withExtension(tc.input)[1:]} {
				if _, ok := parse(bad); ok {
					t.Fatal("duplicate extension accepted")
				}
			}
			semantic := map[string]string{"Write": `"append":true`, "Edit": `"replace_all":true`, "Bash": `"dangerouslyDisableSandbox":true`,
				"Read": `"pages":"2"`, "WebFetch": `"URL":"https://other.test/"`}[tc.tool]
			if _, ok := parse("{" + extra + semantic + "," + tc.input[1:]); ok {
				t.Fatal("accepted ambiguous execution semantics")
			}
		})
	}
}

func TestHostHookProposalMetadata(t *testing.T) {
	s := hookScope{Tool: "Bash", Persistent: true}
	n := nativeHookNote{Tool: "Bash", Phase: "request", Content: "echo sample", Scope: s.encode()}
	const update = `[{"future":{"ruleContent":"ignore"},"type":"addRules","behavior":"allow","rules":[{"toolName":"Bash","ruleContent":"echo sample","label":"omitted"}],"destination":"localSettings"}]`
	n.Offer = n.nativeOffer(json.RawMessage(update), s)
	reply := n.finalReply("persistent")
	if n.Offer != "localSettings" || reply == planHookPass || strings.Contains(reply, "omitted") || strings.Contains(reply, "ignore") || !strings.Contains(reply, "echo sample") {
		t.Fatal("expected only the original exact rule")
	}
	for _, bad := range []string{
		strings.Replace(update, "echo sample", "echo *", 1),
		strings.Replace(update, `"label"`, `"label":1,"label"`, 1),
		strings.Replace(update, `"type"`, `"future":true,"type"`, 1),
		strings.Replace(update, `"ruleContent":"echo`, `"ruleContent":"other","ruleContent":"echo`, 1),
		strings.Replace(update, `"destination"`, `"Destination"`, 1),
	} {
		if n.nativeOffer(json.RawMessage(bad), s) != "" {
			t.Fatal("changed or ambiguous proposal")
		}
	}
}

func TestNativeSingleRouteAcrossSelectedProjects(t *testing.T) {
	for _, size := range []int{1, 2, 16, 32} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			cfg := settings{UserPlugin: true, SessionReadRoot: nhRoot, WebFetchApprovals: true, Socket: "/tmp/offline.sock"}
			for i := 0; i < size; i++ {
				cfg.Projects = append(cfg.Projects, project{ID: fmt.Sprint(i), Path: fmt.Sprintf("/private/tmp/test dir/%d", i)})
			}
			targets := cfg.approvalHookTargets()
			if len(targets) != 2 || targets[0].tool != "Read" || targets[1].tool != "WebFetch" {
				t.Fatal("expected one event handler per tool")
			}
			if runtime.GOOS == "darwin" {
				hooks, err := desktopCommands(cfg)
				if err != nil || len(hooks) != 4 {
					t.Fatal("invalid registrations", err)
				}
				for phase, list := range hooks {
					if len(list.([]any)) != 2 {
						t.Fatalf("duplicate handlers at %s", phase)
					}
				}
			}
			for _, target := range targets {
				input := `{"file_path":"` + nhFile + `"}`
				if target.tool == "WebFetch" {
					input = `{"url":"https://example.test","prompt":"Read"}`
				}
				check := func(cwd, group string, want bool) {
					t.Helper()
					event := strings.Replace(nhTool(target.tool, input), `"cwd":"`+nhRoot+`"`, `"cwd":"`+cwd+`"`, 1)
					note, ok := readNativeHook(strings.NewReader(event), group, target.scope)
					if ok != want || ok && (note.Scope != target.scope || note.Path != cwd) {
						t.Fatalf("wrong routing for %s %s %v", target.tool, cwd, ok)
					}
				}
				for _, p := range cfg.Projects {
					check(p.Path, target.root, true)
				}
				check("/private/tmp/not-configured", target.root, false)
				check(cfg.Projects[0].Path+"/nested", target.root, false)
				check(cfg.Projects[0].Path, target.root+"!", false)
			}
		})
	}
	cfg := settings{UserPlugin: true, SessionReadRoot: nhRoot, WebFetchApprovals: true, Projects: []project{{ID: session.GeneralProject, Path: nhRoot}}}
	if len(cfg.approvalHookTargets()) != 0 {
		t.Fatal("registered a general or unselected folder")
	}
}

// A fresh callback has no proof of a live request. A non-reading server
// or an unfinished host envelope must not strand the process for a day.
func TestNativeInitialHandshakeIsBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		reader, writer := net.Pipe()
		defer reader.Close()
		defer writer.Close()
		tr := &http.Transport{DisableKeepAlives: true, DialContext: func(context.Context, string, string) (net.Conn, error) { return reader, nil }}
		go io.Copy(io.Discard, writer)
		n := nativeHookNote{Phase: "request", Nonce: phPrompt}
		if choice, _ := n.exchange(t.Context(), tr); choice != "" || time.Since(start) > nativeAttachTimeout {
			t.Fatalf("unexpected first response %q after %s", choice, time.Since(start))
		}
		input, inputWriter := io.Pipe()
		defer inputWriter.Close()
		start = time.Now()
		var out strings.Builder
		if err := RunNativeHook(t.Context(), "/fixture/socket", nhRoot, input, &out); err != nil || out.String() != planHookPass || time.Since(start) > nativeAttachTimeout {
			t.Fatalf("unfinished input blocked a command: %v", err)
		}
	})
}

func TestNativeRetiredRetryReturnsToDesktop(t *testing.T) {
	for _, tc := range []string{"no-handshake", "missing-marker", "uninstalled", "foreign-marker"} {
		t.Run(tc, func(t *testing.T) {
			var hits atomic.Int32
			sock := phSocket(t, func(w http.ResponseWriter, r *http.Request) {
				var n nativeHookNote
				if err := json.NewDecoder(r.Body).Decode(&n); err != nil {
					t.Error(err)
					return
				}
				state := "retry"
				if hits.Add(1) == 1 && tc != "no-handshake" {
					state = "wait"
				}
				if hits.Load() > 2 {
					t.Error("retired callback retried")
					return
				}
				fmt.Fprintf(w, `{"nonce":%q,"choice":%q,"token":%q}`, n.Nonce, state, nhToken)
			})
			if tc != "uninstalled" {
				if err := os.WriteFile(filepath.Join(filepath.Dir(sock), "enabled"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if tc != "missing-marker" {
				var content []byte
				if tc == "foreign-marker" {
					content = []byte("unrelated")
				}
				if err := os.WriteFile(filepath.Join(filepath.Dir(sock), pendingPrefix+nhToken), content, 0600); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			nhRun(t, ctx, sock, nhFixture, phPass)
			want := int32(2)
			if tc == "no-handshake" {
				want = 1
			}
			if hits.Load() != want {
				t.Fatal("unexpected attempts", hits.Load())
			}
		})
	}
}

func TestNativeSelectedProjectEntry(t *testing.T) {
	cfg := settings{UserPlugin: true, SessionReadRoot: nhRoot, WebFetchApprovals: true, PersistentApprovals: true,
		Projects: []project{{ID: "a", Path: "/private/tmp/fixture A"}, {ID: "b", Path: "/private/tmp/fixture B"}, {ID: session.GeneralProject, Path: "/private/tmp/fixture general"}}}
	for _, target := range cfg.approvalHookTargets() {
		t.Run(target.tool, func(t *testing.T) {
			var hits atomic.Int32
			socket := phSocket(t, func(w http.ResponseWriter, r *http.Request) {
				var n nativeHookNote
				if json.NewDecoder(r.Body).Decode(&n) != nil || n.Path != cfg.Projects[1].Path || n.Scope != target.scope || n.Tool != target.tool || n.Phase != "request" {
					t.Error("unexpected route")
				}
				hits.Add(1)
				io.WriteString(w, "{}")
			})
			input := `{"file_path":"` + nhFile + `","annotation":42}`
			if target.tool == "WebFetch" {
				input = `{"url":"https://example.test","prompt":"Read","annotation":42}`
			}
			for _, cwd := range []string{"/private/tmp/other", "/private/tmp/fixture B/nested", cfg.Projects[2].Path, cfg.Projects[1].Path} {
				raw := strings.Replace(nhTool(target.tool, input), `"cwd":"`+nhRoot+`"`, `"cwd":"`+cwd+`"`, 1)
				var out strings.Builder
				if err := RunNativeHook(t.Context(), socket, target.root, strings.NewReader(raw), &out, target.scope); err != nil || out.String() != planHookPass {
					t.Fatal("unconfirmed original request must remain with desktop")
				}
			}
			if hits.Load() != 1 {
				t.Fatal("expected one matching project only", hits.Load())
			}
		})
	}
}

func TestNativeKnownModifiersRemainMeaningful(t *testing.T) {
	for _, v := range []string{"null", "true", "1", `"false"`} {
		for _, sample := range []string{
			nhTool("Write", `{"file_path":"`+nhFile+`","content":"test","append":`+v+`,"annotation":"ok"}`),
			nhTool("Edit", `{"file_path":"`+nhRoot+`/x.go","old_string":"old","new_string":"new","replace_all":`+v+`,"annotation":"ok"}`),
			nhTool("Bash", `{"command":"echo example","extraPermission":`+v+`,"annotation":"ok"}`),
		} {
			if _, ok := readNativeHook(strings.NewReader(sample), nhRoot); ok {
				t.Fatal("extra metadata hid a known modifier")
			}
		}
	}
}
