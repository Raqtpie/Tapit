package codex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"tapit/internal/agents"
)

func testScope(t *testing.T) (*client, *state, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Codex local directory grants require a Unix host")
	}
	c, s := example(t)
	dir, err := filepath.EvalSymlinks(s.project.Dir)
	if err != nil {
		t.Fatal(err)
	}
	c.cfg.Projects[0].Dir, s.project.Dir = dir, dir
	path := filepath.Join(dir, "target")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	s.syncTurn(turn{ID: "a", Status: "inProgress"})
	return c, s, path
}

func TestScopedApprovalPlan(t *testing.T) {
	_, s, dir := testScope(t)
	a := Adapter{Projects: []string{s.project.Dir}, Socket: filepath.Join(s.project.Dir, "socket")}
	old, e := a.plan()
	if e != nil || old.hasApprovalScopes() {
		t.Fatal("unexpected scope without an explicit grant", e)
	}
	a.SessionReadRoot = dir
	r, e := a.plan()
	if e != nil || r.SessionReadRoot != dir || r.SessionWriteRoot != "" || sameScope(old, r) {
		t.Fatal("invalid root", e)
	}
	caps := (&client{cfg: r}).Capabilities()
	if !slices.Contains(caps, "approval.scopes") || !slices.Contains(caps, "approval.decision") {
		t.Fatal("missing scope capability")
	}
	a.SessionWriteRoot = dir
	w, e := a.plan()
	if e != nil || w.SessionWriteRoot != dir || sameScope(r, w) {
		t.Fatal("missing independent write opt-in", e)
	}
	link := filepath.Join(s.project.Dir, "link")
	if e = os.Symlink(dir, link); e != nil {
		t.Fatal(e)
	}
	for _, bad := range []string{"relative", t.TempDir(), link, dir + "/../target", filepath.Dir(s.project.Dir)} {
		a.SessionWriteRoot = bad
		if _, err := a.plan(); err == nil {
			t.Fatal("accepted directory", bad)
		}
	}
	a.SessionWriteRoot = s.project.Dir
	if _, e = a.plan(); e != nil {
		t.Fatal(e)
	}
	a.PersistentApprovals = true
	if _, err := a.plan(); err == nil {
		t.Fatal("persistent without command approval")
	}
	a.PersistentApprovals = false
	a.OutsideSandbox = true
	if _, err := a.plan(); err == nil {
		t.Fatal("outside without command approval")
	}
	a.Commands = true
	o, e := a.plan()
	if e != nil || !o.OutsideSandbox || o.PersistentApprovals {
		t.Fatal(e)
	}
	a.PersistentApprovals = true
	all, e := a.plan()
	if e != nil || sameScope(o, all) || !all.PersistentApprovals {
		t.Fatal(e)
	}
	a.OutsideSandbox = false
	onlyRules, e := a.plan()
	if e != nil || sameScope(all, onlyRules) {
		t.Fatal(e)
	}
	a.Home = t.TempDir()
	a.Projects = nil
	if err := a.Install(t.Context()); err == nil || len(a.Projects) != 0 {
		t.Fatal("implicit project grant")
	}
}

func testDirectoryParams(projectDir, path, access string) object {
	fs := object{"read": nil, "write": nil, "entries": []object{{"access": access, "path": object{"type": "path", "path": path}}}}
	fs[access] = []string{path}
	return object{"threadId": tid, "turnId": "a", "itemId": "dir", "cwd": projectDir, "environmentId": "local", "permissions": object{"network": nil, "fileSystem": fs}}
}

func TestLiveDirectoryOfferOutsideProject(t *testing.T) {
	for _, access := range []string{"read", "write"} {
		t.Run(access, func(t *testing.T) {
			c, s, pin := testScope(t)
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(root, "资料")
			if err := os.Mkdir(target, 0700); err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(testDirectoryParams(s.project.Dir, target, access))
			if err != nil {
				t.Fatal(err)
			}
			if directoryOffer(c.cfg, s.project, raw) != nil {
				t.Fatal("directory scope widened without a grant")
			}
			c.cfg.DynamicDirectories = true
			g := directoryOffer(c.cfg, s.project, raw)
			if g == nil || g.path != target || g.access != access || !g.unchanged(c.cfg) {
				t.Fatal("missing exact live grant")
			}
			pinned := c.cfg
			if access == "read" {
				pinned.SessionReadRoot, pinned.SessionReadIdentity = pin, scopeIdentity(pin)
			} else {
				pinned.SessionWriteRoot, pinned.SessionWriteIdentity = pin, scopeIdentity(pin)
			}
			if directoryOffer(pinned, s.project, raw) != nil || g.unchanged(pinned) {
				t.Fatal("explicit pin ignored")
			}
			if err := os.Rename(target, target+".old"); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(target, 0700); err != nil {
				t.Fatal(err)
			}
			if g.unchanged(c.cfg) {
				t.Fatal("replacement directory inherited approval")
			}
		})
	}
}

func TestRequestedDirectoryScope(t *testing.T) {
	for _, access := range []string{"read", "write"} {
		t.Run(access, func(t *testing.T) {
			c, s, dir := testScope(t)
			params := testDirectoryParams(s.project.Dir, dir, access)
			emit := func() { sendEvent(c, "item/permissions/requestApproval", params, "24") }
			c.cfg.Commands, c.cfg.WriteRoot, c.cfg.SessionApprovals = true, s.project.Dir, true
			if access == "read" {
				c.cfg.SessionWriteRoot = dir
			} else {
				c.cfg.SessionReadRoot = dir
			}
			emit()
			if len(s.pending) != 0 {
				t.Fatal("another grant widened access")
			}
			c.cfg.SessionReadRoot, c.cfg.SessionWriteRoot = dir, dir
			c.cfg.SessionReadIdentity, c.cfg.SessionWriteIdentity = scopeIdentity(dir), scopeIdentity(dir)
			emit()
			emit()
			if len(s.pending) != 1 {
				t.Fatal("one native request expected")
			}
			r := s.pending[0]
			d := r.msg.Details
			if !r.msg.Valid() || !r.msg.HostManaged || d == nil || d.Operation != "directory_"+access || d.Target != dir || !d.AllowSession || d.TargetKind != "directory" || d.Content != "" || d.Negative != "decline" {
				t.Fatalf("wrong card %+v", d)
			}
			for _, choice := range []string{"session", "once", "deny", "directory_session", "persistent", "other"} {
				reply, ok := r.result(c.cfg, choice)
				if choice != "session" && choice != "once" && choice != "deny" {
					if ok {
						t.Fatal("accepted another option", choice)
					}
					continue
				}
				if !ok {
					t.Fatal(choice)
				}
				duration := "turn"
				if choice == "session" {
					duration = "session"
				}
				grants := object{}
				if choice != "deny" {
					grants["fileSystem"] = object{access: []string{dir}, "entries": []object{{"path": object{"type": "path", "path": dir}, "access": access}}}
				}
				expected, _ := json.Marshal(object{"scope": duration, "permissions": grants})
				got, _ := json.Marshal(reply)
				if string(got) != string(expected) {
					t.Fatalf("%s unexpected reply %s", choice, got)
				}
			}
			if err := os.Rename(dir, dir+"-old"); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			if _, ok := r.result(c.cfg, "session"); ok {
				t.Fatal("changed directory was approved")
			}
			if _, ok := r.result(c.cfg, "deny"); !ok {
				t.Fatal("cannot refuse changed directory")
			}
			sendEvent(c, "serverRequest/resolved", object{"threadId": tid, "requestId": 24}, "")
			if len(s.pending) != 0 {
				t.Fatal("desktop resolution left a live card")
			}
			emit()
			if len(s.pending) != 0 {
				t.Fatal("replacement inherited the old registration")
			}
		})
	}
}

func TestRejectAmbiguousDirectory(t *testing.T) {
	c, s, dir := testScope(t)
	c.cfg.SessionReadRoot = dir
	c.cfg.SessionReadIdentity = scopeIdentity(dir)
	invalid := []func(object, object, object, object){
		func(m, p, f, e object) { m["cwd"] = filepath.Dir(s.project.Dir) },
		func(m, p, f, e object) { m["environmentId"] = "remote" },
		func(m, p, f, e object) { m["additionalPermissions"] = p },
		func(m, p, f, e object) { p["network"] = object{"enabled": true} },
		func(m, p, f, e object) { f["read"] = []string{dir, dir + "2"} },
		func(m, p, f, e object) { f["write"] = []string{dir} },
		func(m, p, f, e object) { f["entries"] = []object{e, e} },
		func(m, p, f, e object) { e["access"] = "write" },
		func(m, p, f, e object) { e["path"].(object)["type"] = "glob" },
		func(m, p, f, e object) { e["path"].(object)["path"] = dir + "/." },
		func(m, p, f, e object) { delete(f, "entries") },
		func(m, p, f, e object) { delete(p, "network") },
	}
	for n, mutate := range invalid {
		m := testDirectoryParams(s.project.Dir, dir, "read")
		p := m["permissions"].(object)
		fs := p["fileSystem"].(object)
		mutate(m, p, fs, fs["entries"].([]object)[0])
		sendEvent(c, "item/permissions/requestApproval", m, "1")
		if len(s.pending) > 0 {
			t.Fatalf("accepted ambiguous card %d", n)
		}
	}
	raw, _ := json.Marshal(testDirectoryParams(s.project.Dir, dir, "read"))
	for _, k := range []string{"cwd", "threadId", "permissions", "EnvironmentId"} {
		dup := append([]byte("{\""+k+"\":null,"), raw[1:]...)
		if directoryOffer(c.cfg, s.project, dup) != nil {
			t.Fatalf("duplicate/alias %s", k)
		}
	}
	if directoryOffer(c.cfg, project{ID: "sibling", Dir: filepath.Join(s.project.Dir, "other")}, raw) != nil {
		t.Fatal("cross-project offer")
	}
}

func testPrefixParams(projectDir string) object {
	tokens := []string{"echo", "TAPIT_SCOPE"}
	return object{"kind": "command", "command": "echo TAPIT_SCOPE ONE", "threadId": tid, "turnId": "a", "itemId": "cmd", "cwd": projectDir, "environmentId": "local",
		"proposedExecpolicyAmendment": tokens, "availableDecisions": []any{"accept", object{"acceptWithExecpolicyAmendment": object{"execpolicy_amendment": tokens}}, "cancel"}}
}

func TestExactPersistentCommandOffer(t *testing.T) {
	c, s, _ := testScope(t)
	p := testPrefixParams(s.project.Dir)
	for _, tc := range []struct{ outside, rule bool }{{}, {true, false}, {false, true}, {true, true}} {
		c.cfg.PersistentApprovals, c.cfg.OutsideSandbox = tc.rule, tc.outside
		c.cfg.SessionApprovals = true
		sendEvent(c, "item/commandExecution/requestApproval", p, "14")
		if len(s.pending) != 1 {
			t.Fatal("missing command", tc)
		}
		r := s.pending[0]
		card := r.msg
		if !card.Valid() || card.Details == nil || card.Details.AllowSession || card.Details.OutsideSandbox != tc.outside || (len(card.Details.PersistentArgv) > 0) != tc.rule {
			t.Fatalf("wrong offer %+v", card.Details)
		}
		if _, ok := r.result(c.cfg, "session"); ok {
			t.Fatal("prefix used as a session grant")
		}
		if reply, ok := r.result(c.cfg, "once"); !ok || reply["decision"] != "accept" {
			t.Fatal("lost once")
		}
		if reply, ok := r.result(c.cfg, "deny"); !ok || reply["decision"] != "cancel" {
			t.Fatal("lost cancel")
		}
		reply, ok := r.result(c.cfg, "persistent")
		if ok != tc.rule {
			t.Fatal("local opt-in mismatch")
		}
		if tc.rule {
			if card.Details.PersistentScope != "user" || !slices.Equal(card.Details.PersistentArgv, []string{"echo", "TAPIT_SCOPE"}) {
				t.Fatal("wrong display")
			}
			b, _ := json.Marshal(reply)
			if string(b) != `{"decision":{"acceptWithExecpolicyAmendment":{"execpolicy_amendment":["echo","TAPIT_SCOPE"]}}}` {
				t.Fatal("wrong response")
			}
			r.ruleSource = nil
			if _, ok = r.result(c.cfg, "persistent"); ok {
				t.Fatal("missing host proposal")
			}
		}
		s.pending = nil
	}
}

func TestInvalidCommandProposalsNeverPersist(t *testing.T) {
	c, s, _ := testScope(t)
	c.cfg.PersistentApprovals = true
	for i, change := range []func(object){
		func(m object) { m["availableDecisions"] = []string{"accept", "cancel"} },
		func(m object) { m["proposedExecpolicyAmendment"] = []string{"echo"} },
		func(m object) { m["approvalId"] = "other" },
		func(m object) {
			m["availableDecisions"] = append(m["availableDecisions"].([]any), m["availableDecisions"].([]any)[1])
		},
		func(m object) { m["proposedNetworkPolicyAmendments"] = []object{{"host": "example.invalid"}} },
		func(m object) {
			m["availableDecisions"].([]any)[1].(object)["acceptWithExecpolicyAmendment"].(object)["future"] = true
		},
		func(m object) { m["proposedExecpolicyAmendment"].([]string)[1] = "foo\u202e" },
		func(m object) { m["proposedExecpolicyAmendment"].([]string)[1] = strings.Repeat("x", 2100) },
	} {
		m := testPrefixParams(s.project.Dir)
		change(m)
		sendEvent(c, "item/commandExecution/requestApproval", m, "77")
		if len(s.pending) != 1 || s.pending[0].offers(c.cfg, "persistent") {
			t.Fatal(i)
		}
		s.pending = nil
	}
}

// App Server 0.180 may fold earlier session grants into a new command's
// additionalPermissions. It must not appear as a single-file operation.
func TestMergedCommandScopeStaysOnHost(t *testing.T) {
	c, s, dir := testScope(t)
	root := s.project.Dir
	other := filepath.Join(root, "other")
	if err := os.Mkdir(other, 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "sample.txt")
	if err := os.WriteFile(target, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	c.cfg.CommandFileRoot, c.cfg.SessionReadRoot, c.cfg.SessionWriteRoot = root, dir, other
	c.cfg.PersistentApprovals, c.cfg.OutsideSandbox = true, true
	m := testPrefixParams(root)
	m["availableDecisions"] = []string{"accept", "cancel"}
	m["command"] = "printf test > sample.txt"
	profile := fileProfile(target)
	fs := profile["fileSystem"].(object)
	fs["read"], fs["write"] = []string{dir}, []string{target, other}
	fs["entries"] = append(fs["entries"].([]object),
		object{"path": object{"type": "path", "path": dir}, "access": "read"},
		object{"path": object{"type": "path", "path": other}, "access": "write"})
	m["additionalPermissions"] = profile
	sendEvent(c, "item/commandExecution/requestApproval", m, "62")
	if len(s.pending) != 0 {
		t.Fatal("silently narrowed a mixed grant")
	}
	m["additionalPermissions"] = fileProfile(target)
	sendEvent(c, "item/commandExecution/requestApproval", m, "63")
	if len(s.pending) != 1 || s.pending[0].msg.Details.Operation != "command_file_write" || s.pending[0].offers(c.cfg, "persistent") {
		t.Fatal("wrong single-file projection")
	}
}

func TestScopedCommandOffersAreIndependent(t *testing.T) {
	c, s, _ := testScope(t)
	c.cfg.PersistentApprovals, c.cfg.OutsideSandbox, c.cfg.SessionApprovals = true, true, true
	m := testPrefixParams(s.project.Dir)
	m["availableDecisions"] = append(m["availableDecisions"].([]any), "acceptForSession")
	sendEvent(c, "item/commandExecution/requestApproval", m, "17")
	if len(s.pending) != 1 {
		t.Fatal("missing scoped card")
	}
	r := s.pending[0]
	if !r.msg.Details.AllowSession || !r.offers(c.cfg, "persistent") || !agents.ApprovalScopeMatches("codex", *r.msg.Details) {
		t.Fatal("incomplete options")
	}
	value, ok := r.result(c.cfg, "session")
	if !ok || value["decision"] != "acceptForSession" {
		t.Fatal("wrong session response")
	}
	c.cfg.SessionApprovals = false
	if _, ok = r.result(c.cfg, "session"); ok {
		t.Fatal("session approval after revocation")
	}
	if _, ok = r.result(c.cfg, "persistent"); !ok {
		t.Fatal("lost independent persistent offer")
	}
	r.msg.Details.PersistentArgv = []string{"echo"}
	if _, ok = r.result(c.cfg, "persistent"); ok {
		t.Fatal("accepted a different prefix")
	}
}
