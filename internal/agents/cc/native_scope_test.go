//go:build darwin

package cc

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"tapit/internal/agents"
	"tapit/protocol/approval"
)

func scopeSuggestion(tool, content, dest string) string {
	return fmt.Sprintf(`[{"type":"addRules","behavior":"allow","rules":[{"toolName":%q,"ruleContent":%q}],"destination":%q}]`, tool, content, dest)
}
func directorySuggestion(dir string) string {
	return fmt.Sprintf(`[{"type":"setMode","mode":"acceptEdits","destination":"session"},{"type":"addDirectories","directories":[%q],"destination":"session"}]`, dir)
}
func nativeScopeFixture(t *testing.T, tool string) *nativeFixture {
	t.Helper()
	f := newNativeFixture(t, "Write")
	cfg := f.b.cfg
	proj := cfg.WriteRoot
	base := filepath.Dir(proj)
	external := filepath.Join(base, "fixture")
	if err := os.Mkdir(external, 0700); err != nil {
		t.Fatal(err)
	}
	cfg.Projects[0].ScopeIdentity = hintIdentity(cfg.Projects[0])
	cfg.CommandRoot, cfg.EditRoot, cfg.EditIdentity = proj, proj, cfg.Projects[0].ScopeIdentity
	cfg.SessionWriteRoot, cfg.SessionReadRoot = external, external
	cfg.SessionWriteIdentity = hintIdentity(project{Path: external})
	cfg.SessionReadIdentity = cfg.SessionWriteIdentity
	cfg.SessionApprovals, cfg.PersistentApprovals, cfg.OutsideSandbox, cfg.WebFetchApprovals = true, true, true, true
	if err := save(filepath.Join(filepath.Dir(cfg.Socket), "enabled"), cfg); err != nil {
		t.Fatal(err)
	}
	f.bind(cfg)
	n, v := &f.request, &f.mod
	n.Tool = tool
	var input any
	var suggestion string
	file := filepath.Join(external, "review.txt")
	if tool == "Read" || tool == "Edit" {
		if err := os.WriteFile(file, []byte("Before\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	switch tool {
	case "Read":
		v.Read, v.Path, v.Content = true, file, ""
		input = map[string]any{"file_path": file}
		suggestion = scopeSuggestion("Read", "/"+external+"/**", "session")
	case "Write":
		v.Path = file
		input = map[string]any{"file_path": file, "content": v.Content}
		suggestion = directorySuggestion(external)
	case "Edit":
		v.Path, v.Edit, v.Old, v.Content = file, true, "Before", "After"
		input = map[string]any{"file_path": file, "old_string": v.Old, "new_string": v.Content, "replace_all": false}
		suggestion = directorySuggestion(external)
	case "WebFetch":
		v.Path, v.Content, v.WebFetch = "https://example.test/note", "fixture-only prompt", true
		input = map[string]any{"url": v.Path, "prompt": v.Content}
		suggestion = scopeSuggestion("WebFetch", "domain:example.test", "localSettings")
	case "Bash", "Outside":
		v.Content, v.Path, v.Command, v.OutsideSandbox = "touch demo.txt", proj, true, tool == "Outside"
		n.Tool = "Bash"
		input = map[string]any{"command": v.Content, "dangerouslyDisableSandbox": v.OutsideSandbox}
		suggestion = scopeSuggestion("Bash", v.Content, "localSettings")
	default:
		t.Fatal(tool)
	}
	data, err := json.Marshal(map[string]any{"cwd": proj, "hook_event_name": "PermissionRequest", "permission_mode": "default",
		"session_id": n.SID, "prompt_id": n.Prompt, "tool_name": n.Tool, "tool_input": input,
		"permission_suggestions": json.RawMessage(suggestion)})
	if err != nil {
		t.Fatal(err)
	}
	rec, ok := readNativeHook(strings.NewReader(string(data)), proj, cfg.hookScope(n.Tool).encode())
	if !ok {
		t.Fatalf("%s proposal not read", tool)
	}
	rec.Parent = n.Parent
	*n = rec
	return f
}
func scopePending(f *nativeFixture) approval.Request {
	f.t.Helper()
	offer := f.request.Offer
	f.request.Offer = ""
	f.stage()
	f.request.Offer = offer
	f.exchange("wait")
	f.noCard()
	f.exchange("wait")
	return f.read()
}

func TestNativeScopeDecisions(t *testing.T) {
	for _, tc := range []struct{ tool, choice, op, rule, destination string }{
		{"Bash", "session", "command", "Bash(touch demo.txt)", "session"},
		{"Bash", "persistent", "command", "Bash(touch demo.txt)", "localSettings"},
		{"Bash", "once", "command", "", ""},
		{"Outside", "once", "command", "", ""},
		{"Outside", "deny", "command", "", ""},
		{"WebFetch", "once", "web_fetch", "", ""},
		{"WebFetch", "persistent", "web_fetch", "WebFetch(domain:example.test)", "localSettings"},
		{"Read", "directory_session", "read", "Read", "session"},
		{"Read", "once", "read", "", ""},
		{"Write", "directory_session", "create", "Edit", "session"},
		{"Edit", "directory_session", "replace", "Edit", "session"},
		{"Edit", "deny", "replace", "", ""},
	} {
		t.Run(tc.tool+"-"+tc.choice, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := nativeScopeFixture(t, tc.tool)
				if !slices.Contains(f.b.Capabilities(), "approval.scopes") {
					t.Fatal("no negotiation")
				}
				card := scopePending(f)
				d := card.Details
				if d == nil || !agents.ApprovalScopeMatches("cc", *d) || d.Operation != tc.op || d.Negative != "decline" {
					t.Fatalf("bad scoped detail: %+v", d)
				}
				if tc.tool == "Bash" && (!d.AllowSession || d.SessionRule != "Bash(touch demo.txt)" || d.PersistentRule != d.SessionRule || d.PersistentScope != "project") {
					t.Fatal("bad command rules")
				}
				if tc.tool == "Outside" && (!d.OutsideSandbox || d.PersistentScope != "" || d.AllowSession) {
					t.Fatal("unsafe sandbox display")
				}
				if tc.tool == "WebFetch" {
					raw, _ := json.Marshal(card)
					if d.NetworkProtocol != "https" || d.Target != "example.test" || strings.Contains(string(raw), "/note") || strings.Contains(string(raw), "fixture-only") {
						t.Fatal("leaked web request")
					}
				}
				if d.SessionDirectory != "" {
					access := "write"
					if tc.tool == "Read" {
						access = "read"
					}
					if d.SessionDirectory != f.b.cfg.SessionWriteRoot || d.DirectoryAccess != access || d.Target != f.mod.Path {
						t.Fatal("wrong directory")
					}
				}
				// Changing a copy of the card must never alter the retained proposal.
				d.SessionRule = "Bash(changed)"
				if f.read().Details.SessionRule == d.SessionRule {
					t.Fatal("mutable host proposal")
				}
				wrong := "directory_session"
				if tc.tool == "Read" || tc.tool == "Write" || tc.tool == "Edit" || tc.tool == "Outside" || tc.tool == "WebFetch" {
					wrong = "session"
				}
				if err := <-f.phone(card, wrong); err == nil || f.read().Ref != card.Ref {
					t.Fatal("accepted unrelated scope")
				}
				result := f.phone(card, tc.choice)
				f.exchange(tc.choice)
				select {
				case <-result:
					t.Fatal("phone claimed delivery before the PermissionRequest receipt")
				default:
				}
				f.request.Received = tc.choice
				f.exchange("received")
				if err := <-result; err != nil {
					t.Fatal(err)
				}
				reply := f.request.finalReply(tc.choice)
				if tc.rule == "" {
					want := nativeHookOnce
					if tc.choice == "deny" {
						want = planHookDeny
					}
					if reply != want {
						t.Fatal("single decision widened")
					}
				} else {
					rule := tc.rule
					if rule == "Edit" || rule == "Read" {
						rule += "(/" + f.b.cfg.SessionWriteRoot + "/**)"
					}
					var body struct {
						HookSpecificOutput struct {
							Decision struct {
								Behavior           string
								UpdatedPermissions []struct {
									Type, Destination, Behavior string
									Rules                       []struct{ ToolName, RuleContent string }
								}
							}
						}
					}
					if json.Unmarshal([]byte(reply), &body) != nil {
						t.Fatal("invalid decision")
					}
					dec := body.HookSpecificOutput.Decision
					if dec.Behavior != "allow" || len(dec.UpdatedPermissions) != 1 {
						t.Fatalf("unexpected approval %s", reply)
					}
					row := dec.UpdatedPermissions[0]
					if row.Type != "addRules" || row.Destination != tc.destination || row.Behavior != "allow" || len(row.Rules) != 1 ||
						row.Rules[0].ToolName+"("+row.Rules[0].RuleContent+")" != rule {
						t.Fatalf("mismatched scope %s", reply)
					}
				}
				if err := <-f.phone(card, tc.choice); err == nil {
					t.Fatal("receipt replay")
				}
			})
		})
	}
}

func TestNativeScopeAlternatives(t *testing.T) {
	bash := hookScope{Tool: "Bash", Session: true, Persistent: true, Outside: true}
	n := nativeHookNote{Tool: "Bash", Content: "touch fixture.txt", Path: nhRoot, Scope: bash.encode(), Phase: "request"}
	exact := scopeSuggestion("Bash", n.Content, "localSettings")
	alongside := strings.TrimSuffix(exact, "]") + "," + strings.TrimPrefix(directorySuggestion(n.Path), "[")
	n.Offer = n.nativeOffer(json.RawMessage(alongside), bash)
	if n.Offer != "localSettings" {
		t.Fatal("missed exact Bash suggestion alongside other options")
	}
	for _, choice := range []string{"session", "persistent"} {
		reply := n.finalReply(choice)
		if strings.Contains(reply, "setMode") || strings.Contains(reply, "addDirectories") || strings.Count(reply, "addRules") != 1 {
			t.Fatal("wrong companion update")
		}
	}
	for _, bad := range []string{
		scopeSuggestion("Bash", "touch *", "localSettings"),
		scopeSuggestion("Bash", "touch fixture.txt extra", "localSettings"),
		scopeSuggestion("Bash", "touch fixture.txt", "userSettings"),
		scopeSuggestion("Bash", "touch fixture.txt", "projectSettings"),
		scopeSuggestion("Edit", "touch fixture.txt", "localSettings"),
		strings.Replace(exact, "allow", "ask", 1), strings.Replace(exact, "addRules", "replaceRules", 1),
		strings.Replace(exact, `"behavior":`, `"behavior":"deny","behavior":`, 1),
		strings.Replace(exact, `"toolName":`, `"toolName":"Edit","toolName":`, 1),
		strings.Replace(exact, `"rules":`, `"extra":true,"extra":false,"rules":`, 1),
		strings.Replace(exact, `"rules":[`, `"rules":[{"toolName":"Other"},`, 1),
		strings.TrimSuffix(exact, "]") + "," + strings.TrimPrefix(exact, "["),
		directorySuggestion(n.Path), "{}", "null", "",
	} {
		n.Offer = n.nativeOffer(json.RawMessage(bad), bash)
		if n.Offer != "" || n.finalReply("session") != planHookPass || n.finalReply("persistent") != planHookPass {
			t.Fatal("invalid proposal exposed a grant", bad)
		}
	}
	n.Offer = "session"
	if n.finalReply("persistent") != planHookPass {
		t.Fatal("persisted temporary suggestion")
	}
	n.OutsideSandbox = true
	if n.nativeOffer(json.RawMessage(exact), bash) != "" || n.finalReply("session") != planHookPass {
		t.Fatal("extended sandbox exception")
	}
	for _, tool := range []string{"Write", "Edit", "Read"} {
		scope := hookScope{Tool: tool, Directory: nhRoot}
		note := nativeHookNote{Tool: tool, File: nhFile, Phase: "request", Scope: scope.encode()}
		for _, bad := range []string{
			`[{"type":"setMode","mode":"acceptEdits","destination":"session"}]`,
			directorySuggestion(filepath.Dir(nhRoot)),
			directorySuggestion(nhRoot + "/nested"),
			strings.Replace(directorySuggestion(nhRoot), "session", "localSettings", 1),
			strings.Replace(directorySuggestion(nhRoot), `"directories":[`, `"directories":["/tmp",`, 1),
			scopeSuggestion("Write", "/"+nhRoot+"/**", "session"),
			scopeSuggestion("Edit", "/"+nhRoot+"/**", "localSettings"),
		} {
			if note.nativeOffer(json.RawMessage(bad), scope) != "" {
				t.Fatal("expanded directory proposal", bad)
			}
		}
		if tool == "Read" && note.nativeOffer(json.RawMessage(directorySuggestion(nhRoot)), scope) != "" {
			t.Fatal("read acquired workspace proposal")
		}
	}
	web := hookScope{Tool: "WebFetch", Persistent: true}
	note := nativeHookNote{Tool: "WebFetch", File: "https://example.test/path", Phase: "request", Scope: web.encode()}
	for _, v := range []string{"domain:other.test", "domain:*.example.test", "example.test", "domain:example.test/path"} {
		if note.nativeOffer(json.RawMessage(scopeSuggestion("WebFetch", v, "localSettings")), web) != "" {
			t.Fatal("accepted mismatched domain")
		}
	}
	for _, v := range []string{"file:///tmp/file", "https://example.test:443", "https://example.test/f?k=a", "https://example.test/#x",
		"https://person@example.test/", "https://127.0.0.1/", "https://localhost", "https://foo..example.test",
		"https://example.test/a/../b", "https://example.test/%2e", "https://xn--foo.example.test", "https://bad.example.test."} {
		if _, _, ok := webTarget(v); ok {
			t.Fatal("accepted unsafe target", v)
		}
	}
}

func TestNativeScopeChanges(t *testing.T) {
	for _, tc := range []struct{ tool, change, choice string }{
		{"Read", "replace-file", "directory_session"}, {"Read", "replace-root", "once"}, {"Write", "new-file", "directory_session"},
		{"Edit", "different-source", "directory_session"}, {"Bash", "settings-link", "persistent"},
		{"WebFetch", "revoke", "persistent"}, {"Read", "cross-project", "directory_session"}, {"Bash", "replaced-project", "session"},
	} {
		t.Run(tc.tool+"-"+tc.change, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := nativeScopeFixture(t, tc.tool)
				card := scopePending(f)
				root := f.b.cfg.SessionReadRoot
				proj := f.b.cfg.CommandRoot
				must := func(err error) {
					if err != nil {
						t.Fatal(err)
					}
				}
				switch tc.change {
				case "replace-file":
					must(os.Rename(f.mod.Path, f.mod.Path+".old"))
					must(os.WriteFile(f.mod.Path, []byte("Before\n"), 0600))
				case "replace-root":
					must(os.Rename(root, root+".old"))
					must(os.Mkdir(root, 0700))
					must(os.WriteFile(f.mod.Path, []byte("Before\n"), 0600))
				case "new-file":
					must(os.WriteFile(f.mod.Path, []byte("Other"), 0600))
				case "different-source":
					must(os.WriteFile(f.mod.Path, []byte("Before shifted\n"), 0600))
				case "settings-link":
					must(os.Symlink(root, filepath.Join(proj, ".claude")))
				case "revoke":
					changed := f.b.cfg
					changed.PersistentApprovals = false
					must(save(filepath.Join(filepath.Dir(changed.Socket), "enabled"), changed))
				case "cross-project":
					f.b.cfg.Projects = append(f.b.cfg.Projects, project{ID: "unrelated", Path: root})
					must(save(filepath.Join(filepath.Dir(f.b.cfg.Socket), "enabled"), f.b.cfg))
				case "replaced-project":
					must(os.Rename(proj, proj+".old"))
					must(os.Mkdir(proj, 0700))
				}
				if err := <-f.phone(card, tc.choice); err == nil {
					t.Fatal("stale approval accepted")
				}
				f.noCard()
			})
		})
	}
}

func TestNativeScopeStaleCallbacks(t *testing.T) {
	for _, tool := range []string{"Bash", "Read", "Edit", "WebFetch", "Outside"} {
		t.Run(tool, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := nativeScopeFixture(t, tool)
				old := scopePending(f)
				f.restart()
				f.exchange("wait")
				fresh := f.read()
				if old.Ref == fresh.Ref || old.CallID != fresh.CallID {
					t.Fatal("invalid recovered card")
				}
				if <-f.phone(old, "once") == nil {
					t.Fatal("late decision accepted")
				}
				bad := f.request
				if tool == "Outside" {
					bad.OutsideSandbox = false
				} else {
					bad.Offer = ""
				}
				if f.b.nativeReviewStep(t.Context(), bad, 43) != nil {
					t.Fatal("replacement callback changed grant")
				}
				if f.read().Ref != fresh.Ref {
					t.Fatal("late callback retired fresh challenge")
				}
				ack := f.phone(fresh, "once")
				f.exchange("once")
				bad = f.request
				bad.Received = "persistent"
				if f.b.nativeReviewStep(t.Context(), bad, 43) != nil {
					t.Fatal("wrong receipt accepted")
				}
				f.request.Received = "once"
				f.exchange("received")
				if err := <-ack; err != nil {
					t.Fatal(err)
				}
				if f.request.finalReply("once") != nativeHookOnce {
					t.Fatal("recovered one-time decision modified host rules")
				}
			})
		})
	}
}

func TestNativeDirectoryProjectDiscovery(t *testing.T) {
	home, err := os.MkdirTemp("/private/tmp", "cc-discover-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	t.Setenv("HOME", home)
	a := &Adapter{Home: filepath.Join(home, "tapit"), UserPlugin: true, DiscoverProjects: true, DynamicDirectories: true}
	cfg, err := a.prepare()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Registration == nil || !cfg.validApprovalScopes(a.Home) || len(cfg.approvalHookTargets()) != 3 {
		t.Fatal("no hooks on first install without projects")
	}
	for _, target := range cfg.approvalHookTargets() {
		s, ok := parseHookScope(target.scope)
		if !ok || !s.Dynamic || s.Tool != target.tool || target.root != liveProject {
			t.Fatal("incorrect directory hook target")
		}
	}
	hooks, err := desktopCommands(cfg)
	if err != nil || len(hooks["PermissionRequest"].([]any)) != 3 {
		t.Fatal("missing native registrations", err)
	}
	cfg.SessionReadRoot = home
	if cfg.validApprovalScopes(a.Home) {
		t.Fatal("fixed directory without matching project")
	}
}

func TestNativeScopeRegistration(t *testing.T) {
	base, err := os.MkdirTemp("/private/tmp", "cc-scope-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	dir := func(name string) string {
		root := filepath.Join(base, name)
		if err := os.Mkdir(root, 0700); err != nil {
			t.Fatal(err)
		}
		return root
	}
	user, home, first, second := dir("user"), dir("tapit"), dir("A"), dir("B")
	t.Setenv("HOME", user)
	app := func() *Adapter {
		return &Adapter{Home: home, Projects: []string{first, second}, UserPlugin: true}
	}
	read, write := dir("read"), dir("write")
	hidden, keys, broad := dir(".hidden"), dir("keys"), dir("broad*")
	link := filepath.Join(base, "alias")
	if err := os.Symlink(read, link); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"/", user, home, base, "relative", link, hidden, keys, broad, read + "/../read"} {
		a := app()
		a.SessionReadRoot = bad
		if _, err := a.prepare(); err == nil {
			t.Fatalf("accepted invalid root %s", bad)
		}
	}
	for _, fn := range []func(*Adapter){
		func(a *Adapter) { a.UserPlugin = false; a.WebFetchApprovals = true },
		func(a *Adapter) { a.Projects = nil; a.DiscoverProjects = true; a.SessionReadRoot = read },
		func(a *Adapter) { a.SessionWriteRoot = write },
		func(a *Adapter) { a.WriteRoot = first; a.SessionWriteRoot = second },
		func(a *Adapter) { a.OutsideSandbox = true },
		func(a *Adapter) { a.SessionApprovals = true },
		func(a *Adapter) { a.PersistentApprovals = true },
	} {
		a := app()
		fn(a)
		if _, err := a.prepare(); err == nil {
			t.Fatal("missing companion authorization")
		}
	}
	a := app()
	a.WebFetchApprovals = true
	a.PersistentApprovals = true
	a.GeneralDir = dir("general")
	a.SessionReadRoot, a.SessionWriteRoot = read, write
	a.WriteRoot, a.EditRoot, a.CommandRoot = first, first, first
	a.SessionApprovals, a.OutsideSandbox = true, true
	cfg, err := a.prepare()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.approvalHookTargets()) != 5 {
		t.Fatal("scope not restricted to selected roots")
	}
	hooks, err := desktopCommands(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"PreToolUse", "PermissionRequest", "PostToolUse", "PostToolUseFailure"} {
		list := hooks[op].([]any)
		if len(list) != 5 {
			t.Fatal(op)
		}
		seen := map[string]bool{}
		for _, item := range list {
			row := item.(map[string]any)
			tool := row["matcher"].(string)
			if seen[tool] {
				t.Fatalf("duplicate %s hook for %s", tool, op)
			}
			seen[tool] = true
			args := row["hooks"].([]any)[0].(map[string]any)["args"].([]string)
			if len(args) != 7 || args[5] != "--scope" {
				t.Fatal("incorrect scope argv")
			}
			if tool == "Read" || tool == "WebFetch" {
				if !matchesHookProject(args[4], first) || !matchesHookProject(args[4], second) ||
					matchesHookProject(args[4], a.GeneralDir) || matchesHookProject(args[4], read) {
					t.Fatal("incorrect project set")
				}
			} else if args[4] != first {
				t.Fatal("unexpected single-project route")
			}
			p, ok := parseHookScope(args[6])
			if !ok || p != cfg.hookScope(tool) {
				t.Fatal("incorrect scope policy")
			}
		}
	}
	if err := os.Mkdir(a.root(), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"enabled", "install.json"} {
		if err := save(filepath.Join(a.root(), name), cfg); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.readConfig("enabled"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(read, read+"-old"); err != nil {
		t.Fatal(err)
	}
	dir("read")
	if _, err := a.readConfig("enabled"); err == nil {
		t.Fatal("accepted replacement")
	}
	if _, err := a.readConfig("install.json"); err != nil {
		t.Fatal("cannot disconnect after replacement")
	}
}

func TestNativeScopeInputMismatch(t *testing.T) {
	for _, tool := range []string{"Bash", "Outside", "WebFetch", "Read", "Write", "Edit"} {
		t.Run(tool, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := nativeScopeFixture(t, tool)
				offer := f.request.Offer
				f.request.Offer = ""
				f.stage()
				f.request.Offer = offer
				bad := f.request
				switch tool {
				case "Outside", "Bash":
					bad.OutsideSandbox = !bad.OutsideSandbox
					bad.Offer = ""
				case "WebFetch":
					bad.File = "https://example.test/other"
				default:
					bad.File = filepath.Join(filepath.Dir(bad.File), "different.txt")
				}
				if f.b.nativeReviewStep(t.Context(), bad, 43) != nil {
					t.Fatal("different request admitted")
				}
				f.noCard()
				f.exchange("wait")
				f.exchange("wait")
				f.read()
			})
		})
	}
}
