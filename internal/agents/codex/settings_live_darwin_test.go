package codex

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"tapit/protocol/model"
	"tapit/protocol/permission"
)

// Opt in with an absolute path to the official CLI. The child receives neither
// the caller's environment nor access to the caller's home. Only local Unix
// sockets are available. No model responds and no command or file tool runs.
func TestIsolatedCodexSettings(t *testing.T) {
	cli := os.Getenv("TAPIT_CODEX_SETTINGS_CLI")
	if cli == "" {
		t.Skip("set TAPIT_CODEX_SETTINGS_CLI to run the isolated App Server contract")
	}
	if !filepath.IsAbs(cli) {
		t.Fatal("expected an absolute CLI path")
	}
	base, err := os.MkdirTemp("/private/tmp", "tapit-codex-settings-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(base)
	subdir := func(name string) string {
		p := filepath.Join(base, name)
		if err := os.Mkdir(p, 0700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	home, codexHome, dir, tmp := subdir("home"), subdir("codex"), subdir("project"), subdir("tmp")
	cfg := `model_provider = "offline"
approval_policy = "on-request"
default_permissions = ":workspace"
cli_auth_credentials_store = "file"
check_for_update_on_startup = false
[analytics]
enabled = false
[feedback]
enabled = false
[model_providers.offline]
name = "Tapit offline settings contract"
base_url = "http://127.0.0.1:1/v1"
wire_api = "responses"
requires_openai_auth = false
stream_max_retries = 0
request_max_retries = 0
`
	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	socketName := filepath.Join(base, "test.sock")
	profile := `(version 1)(allow default)(deny network*)(allow network* (local unix-socket))(deny file-read* (subpath "/Users"))(deny file-write* (subpath "/Users"))`
	server := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", "-p", profile, cli, "app-server", "--strict-config", "--listen", "unix://"+socketName)
	server.Dir = dir
	server.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "HOME=" + home, "XDG_CONFIG_HOME=" + home, "CODEX_HOME=" + codexHome, "TMPDIR=" + tmp}
	server.Stderr = os.Stderr
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = server.Wait() }()
	wait := func(label string, f func() bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(25 * time.Millisecond) {
			if f() {
				return
			}
		}
		t.Fatalf("timed out waiting for %s", label)
	}
	wait("isolated private socket", func() bool { _, err := socket(socketName); return err == nil })
	peer, err := dial(ctx, settings{Socket: socketName})
	if err != nil {
		t.Fatal("dial peer", err)
	}
	defer peer.shutdown()
	call := func(method string, params object, out any) {
		t.Helper()
		if err := peer.call(ctx, method, params, out); err != nil {
			t.Fatal(method, err)
		}
	}
	var created struct{ Project nativeProject }
	call("project/create", object{"name": "Tapit isolated settings", "roots": []object{{"path": dir}}, "idempotencyKey": "settings"}, &created)
	models, err := peer.nativeCatalog(ctx)
	if err != nil || len(models) < 2 || models[0].DefaultReasoningEffort == "" || models[1].DefaultReasoningEffort == "" {
		t.Fatal("expected two catalog models with defaults", err)
	}
	p := project{Dir: dir, Native: created.Project.ID, ID: "isolated"}
	newThread := func(sandbox string, roots ...string) (string, turn) {
		t.Helper()
		var started threadResult
		args := object{"cwd": dir, "projectId": created.Project.ID, "historyMode": "paginated", "ephemeral": false, "model": models[0].Model}
		if sandbox != "" {
			args["sandbox"], args["approvalPolicy"] = sandbox, "on-request"
		}
		if len(roots) > 0 {
			args["runtimeWorkspaceRoots"] = roots
		}
		call("thread/start", args, &started)
		id := started.Thread.ID
		peer.bind(p, id)
		// The host does not materialize a new thread until the first turn.
		// Interrupt the synthetic offline turn before changing any settings.
		var seed struct{ Turn turn }
		call("turn/start", object{"threadId": id, "input": []object{{"type": "text", "text": "offline settings fixture", "text_elements": []any{}}}}, &seed)
		if seed.Turn.ID == "" {
			t.Fatal("missing seed turn")
		}
		wait("active synthetic thread", func() bool {
			rows, e := peer.threads(ctx, p, id)
			return e == nil && len(rows) == 1 && rows[0].Status.Type == "active"
		})
		call("turn/interrupt", object{"threadId": id, "turnId": seed.Turn.ID}, nil)
		wait("idle synthetic thread", func() bool {
			rows, e := peer.threads(ctx, p, id)
			return e == nil && len(rows) == 1 && rows[0].Status.Type == "idle"
		})
		var turns page[turn]
		call("thread/turns/list", object{"threadId": id, "limit": 1}, &turns)
		if len(turns.Data) != 1 || turns.Data[0].Status != "interrupted" {
			t.Fatal("expected one interrupted offline seed")
		}
		return id, seed.Turn
	}
	id, initial := newThread("")
	var turns page[turn]
	a := Adapter{Home: subdir("tapit"), Socket: socketName, Projects: []string{dir}, PermissionSwitch: true, FullAccess: true}
	if err := a.Install(ctx); err != nil {
		t.Fatal("install", err)
	}
	defer a.Shutdown()
	r, err := a.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c := r.(*client)
	sessionID := prefix + id
	perms := func() permission.Snapshot {
		t.Helper()
		view, e := c.Permissions(ctx, permission.Read{SessionID: sessionID})
		if e != nil || !view.Valid() {
			t.Fatal("read permission", e)
		}
		return view
	}
	set := func(prev permission.Snapshot, mode, sandbox string) permission.Snapshot {
		t.Helper()
		if !slices.Contains(prev.Choices, mode) {
			t.Fatalf("missing %s option in %+v", mode, prev)
		}
		view, e := c.SetPermissions(ctx, permission.Set{SessionID: sessionID, Mode: mode, Revision: prev.Revision})
		if e != nil || !view.Valid() || view.Mode != mode || view.Sandbox != sandbox || view.Revision == prev.Revision {
			t.Fatalf("set %s -> %s failed: %+v %v", mode, sandbox, view, e)
		}
		t.Logf("verified %s / %s", view.Mode, view.Sandbox)
		return view
	}
	event := func(receiver *client, matching func(permissionState) bool) {
		t.Helper()
		wait("settings event from the other client", func() bool {
			receiver.mu.Lock()
			defer receiver.mu.Unlock()
			s := receiver.states[id]
			return s != nil && s.policy.changes > 0 && matching(s.policy)
		})
	}
	original := perms()
	if original.Mode != "on-request" || original.Sandbox != "workspaceWrite" {
		t.Fatal("unexpected baseline")
	}
	full := set(original, "full-access", "dangerFullAccess")
	event(peer, func(p permissionState) bool { return p.mode == "full-access" })
	set(full, "approve-for-me", "workspaceWrite")
	event(peer, func(p permissionState) bool { return p.mode == "approve-for-me" })
	if _, err = c.SetPermissions(ctx, permission.Set{SessionID: sessionID, Mode: "full-access", Revision: original.Revision}); err == nil {
		t.Fatal("accepted stale permission change")
	}
	call("thread/settings/update", object{"threadId": id, "permissions": readOnlyProfile, "approvalPolicy": "on-request", "approvalsReviewer": "user"}, nil)
	event(c, func(p permissionState) bool { return p.profile == readOnlyProfile && p.mode == "on-request" })
	full = set(perms(), "full-access", "dangerFullAccess")
	set(full, "on-request", "readOnly")
	readModel := func() model.Snapshot {
		t.Helper()
		view, e := c.ModelSettings(ctx, model.Read{SessionID: sessionID})
		if e != nil || !view.Valid() || !view.Writable {
			t.Fatalf("read model failure %+v %v", view, e)
		}
		return view
	}
	first := readModel()
	next := models[1]
	otherEffort := ""
	for _, opt := range next.SupportedReasoningEfforts {
		if opt.ReasoningEffort != next.DefaultReasoningEffort {
			otherEffort = opt.ReasoningEffort
			break
		}
	}
	if otherEffort == "" {
		t.Fatal("expected a second model with more than one reasoning effort")
	}
	explicit, err := c.SetModelSettings(ctx, model.Set{SessionID: sessionID, Model: next.Model, Effort: otherEffort, Revision: first.Revision})
	if err != nil || explicit.Model != next.Model || explicit.Effort != otherEffort {
		t.Fatal("explicit effort did not match the live catalog", err)
	}
	event(peer, func(p permissionState) bool {
		return p.model == explicit.Model && p.effort == explicit.Effort && p.profile == readOnlyProfile
	})
	second, err := c.SetModelSettings(ctx, model.Set{SessionID: sessionID, Model: next.Model, Revision: explicit.Revision})
	if err != nil || second.Model != next.Model || second.Effort != next.DefaultReasoningEffort || explicit.Revision == second.Revision {
		t.Fatal("default effort did not match the live catalog", err)
	}
	event(peer, func(p permissionState) bool {
		return p.model == second.Model && p.effort == second.Effort && p.profile == readOnlyProfile
	})
	firstEffort := models[0].DefaultReasoningEffort
	call("thread/settings/update", object{"threadId": id, "model": first.Model, "effort": firstEffort}, nil)
	event(c, func(p permissionState) bool { return p.model == first.Model && p.effort == firstEffort })
	restored := readModel()
	if restored.Model != first.Model || restored.Effort != firstEffort || restored.Revision == first.Revision {
		t.Fatal("peer model change or ABA not observed")
	}
	if _, err = c.SetModelSettings(ctx, model.Set{SessionID: sessionID, Model: second.Model, Revision: second.Revision}); err == nil {
		t.Fatal("accepted stale model change")
	}
	// An external client enters full access. With no locally recorded baseline
	// we may only restore the read-only profile, even after a fresh connection.
	call("thread/settings/update", object{"threadId": id, "permissions": fullProfile, "approvalPolicy": "never", "approvalsReviewer": "user"}, nil)
	event(c, func(p permissionState) bool { return p.mode == "full-access" })
	a.Shutdown()
	r, err = a.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c = r.(*client)
	set(perms(), "on-request", "readOnly")
	call("thread/settings/update", object{"threadId": id, "permissions": workspaceProfile, "approvalPolicy": "on-request", "approvalsReviewer": "user"}, nil)
	event(c, func(p permissionState) bool { return p.sandbox == "workspaceWrite" && p.mode == "on-request" })
	call("thread/turns/list", object{"threadId": id, "limit": 2}, &turns)
	if len(turns.Data) != 1 || turns.Data[0].ID != initial.ID {
		t.Fatal("settings unexpectedly started a turn")
	}
	var seed struct{ Turn turn }
	// A client can deliberately override prior settings with turn/start. The
	// subscriber should observe the host value and must not try to undo it.
	call("turn/start", object{
		"threadId": id, "input": []object{{"type": "text", "text": "offline peer override", "text_elements": []any{}}},
		"permissions": readOnlyProfile, "approvalPolicy": "on-request", "approvalsReviewer": "auto_review",
		"model": second.Model, "effort": second.Effort,
	}, &seed)
	event(c, func(p permissionState) bool {
		return p.mode == "approve-for-me" && p.profile == readOnlyProfile && p.model == second.Model && p.effort == second.Effort
	})
	if busy, e := c.ModelSettings(ctx, model.Read{SessionID: sessionID}); e != nil || busy.Writable || len(perms().Choices) != 0 {
		t.Fatal("active thread must be read only", e)
	}
	call("turn/interrupt", object{"threadId": id, "turnId": seed.Turn.ID}, nil)
	wait("interrupted peer turn", func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.states[id].status == "cancelled"
	})
	if actual := readModel(); actual.Model != second.Model || actual.Effort != second.Effort || perms().Mode != "approve-for-me" {
		t.Fatal("peer turn settings not retained")
	}
	reviewer, err := dial(ctx, settings{Socket: socketName, Projects: []project{p}, PermissionSwitch: true})
	if err != nil {
		t.Fatal("dial reviewer", err)
	}
	defer reviewer.shutdown()
	for _, tc := range []struct{ mode, kind string }{{"read-only", "readOnly"}, {"workspace-write", "workspaceWrite"}} {
		legacyID, originalTurn := newThread(tc.mode)
		sessionID = prefix + legacyID
		rawPolicy := func(wantReviewer string) object {
			t.Helper()
			var view object
			call("thread/resume", object{"threadId": legacyID, "excludeTurns": true}, &view)
			profile, present := view["activePermissionProfile"]
			sandbox, ok := view["sandbox"].(object)
			if !present || profile != nil || !ok || sandbox["type"] != tc.kind || view["approvalPolicy"] != "on-request" || view["approvalsReviewer"] != wantReviewer {
				t.Fatal("legacy host shape or reviewer mismatch", tc.mode)
			}
			return sandbox
		}
		baseline := rawPolicy("user")
		restricted, e := reviewer.Permissions(ctx, permission.Read{SessionID: sessionID})
		if e != nil || !slices.Equal(restricted.Choices, []string{"on-request", "approve-for-me"}) {
			t.Fatal("legacy reviewer-only scope", restricted, e)
		}
		if _, e = reviewer.SetPermissions(ctx, permission.Set{SessionID: sessionID, Revision: restricted.Revision, Mode: "full-access"}); e == nil {
			t.Fatal("reviewer grant allowed full access")
		}
		if _, e = reviewer.SetPermissions(ctx, permission.Set{SessionID: sessionID, Revision: restricted.Revision, Mode: "approve-for-me"}); e != nil {
			t.Fatal("set legacy reviewer", e)
		}
		if !reflect.DeepEqual(baseline, rawPolicy("auto_review")) {
			t.Fatal("reviewer update changed sandbox")
		}
		first := perms()
		if first.Mode != "approve-for-me" {
			t.Fatal("missed legacy reviewer")
		}
		elevated := set(first, "full-access", "dangerFullAccess")
		set(elevated, "on-request", tc.kind)
		if !reflect.DeepEqual(baseline, rawPolicy("user")) {
			t.Fatal("legacy rollback changed sandbox")
		}
		call("thread/turns/list", object{"threadId": legacyID, "limit": 2}, &turns)
		if len(turns.Data) != 1 || turns.Data[0].ID != originalTurn.ID {
			t.Fatal("legacy settings started a turn")
		}
		t.Logf("verified legacy %s with null profile, restricted reviewer and exact restore", tc.mode)
	}
	multi, _ := newThread("read-only", dir, subdir("second-root"))
	var actual struct{ RuntimeWorkspaceRoots []string }
	call("thread/resume", object{"threadId": multi, "excludeTurns": true}, &actual)
	sessionID = prefix + multi
	if len(actual.RuntimeWorkspaceRoots) != 2 || len(perms().Choices) != 0 {
		t.Fatal("legacy sandbox with a second runtime workspace root must stay read only")
	}
	contents, err := os.ReadFile(filepath.Join(codexHome, "config.toml"))
	if err != nil || strings.TrimSpace(string(contents)) != strings.TrimSpace(cfg) {
		t.Fatal("unexpected global configuration change")
	}
	t.Log("verified two clients, model + default effort round-trip, stale write rejection, reconnect fallback and peer turn overrides")
}
