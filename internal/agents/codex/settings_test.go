package codex

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	"tapit/protocol/model"
)

func TestCodexSeparateSettingsGrants(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	a := Adapter{Home: t.TempDir(), Projects: []string{dir, other}, Socket: filepath.Join(dir, "private.sock")}
	pre, err := a.plan()
	if err != nil || pre.FullAccess || pre.SessionApprovals || pre.EditRoot != "" {
		t.Fatal("expanded default grant", err)
	}
	a.FullAccess = true
	if _, err := a.plan(); err == nil {
		t.Fatal("full access without permission switch")
	}
	a.PermissionSwitch = true
	a.SessionApprovals = true
	if _, err := a.plan(); err == nil {
		t.Fatal("session rules without command approvals")
	}
	a.Commands = true
	a.EditRoot = t.TempDir()
	if _, err := a.plan(); err == nil {
		t.Fatal("outside registered projects")
	}
	a.EditRoot = dir
	a.WriteRoot = other
	active, err := a.plan()
	if err != nil || active.EditRoot != active.Projects[0].Dir || active.WriteRoot != active.Projects[1].Dir || !active.FullAccess || !active.SessionApprovals {
		t.Fatal("missing grant", err)
	}
	for _, change := range []func(*settings){
		func(p *settings) { p.FullAccess = false },
		func(p *settings) { p.SessionApprovals = false },
		func(p *settings) { p.EditRoot = active.WriteRoot },
	} {
		altered := active
		change(&altered)
		if sameScope(active, altered) {
			t.Fatal("silently reused registration with changed grants")
		}
	}
	c := client{cfg: pre}
	original := c.Capabilities()
	if slices.Contains(original, "permission.set") || slices.Contains(original, "approval.decision") || !slices.Contains(original, "model.read") || !slices.Contains(original, "model.set") {
		t.Fatalf("default capabilities %v", original)
	}
	c.cfg.EditRoot = active.EditRoot
	if !slices.Contains(c.Capabilities(), "approval.decision") {
		t.Fatal("edit-only grant missing")
	}
}

func TestFullAccessRequiresKnownRestorableProfileAndIdleState(t *testing.T) {
	all := profileAccess{workspace: true, readOnly: true, full: true, user: true, auto: true}
	key := permissionKey{mode: "on-request", sandbox: "workspaceWrite", profile: workspaceProfile}
	base := state{policy: permissionState{permissionKey: key, profiles: all, idle: true, revision: "fresh", selection: selection{"m", "high"}}}
	if !slices.Equal(base.permissionView(tid, true).Choices, []string{"on-request", "approve-for-me", "full-access"}) {
		t.Fatal("missing full-access grant")
	}
	for reason, change := range map[string]func(*state){
		"unknown profile":             func(s *state) { s.policy.profile = "confidential" },
		"unknown sandbox":             func(s *state) { s.policy.sandbox = "other" },
		"mismatched identity":         func(s *state) { s.policy.sandbox = "readOnly" },
		"extra roots or restrictions": func(s *state) { s.policy.modified = true },
		"network":                     func(s *state) { s.policy.network = true },
		"custom":                      func(s *state) { s.policy.mode = "custom" },
		"no full grant":               func(s *state) { s.policy.profiles.full = false },
		"no fallback":                 func(s *state) { s.policy.profiles.readOnly = false },
		"no restoration":              func(s *state) { s.policy.profiles.workspace = false },
		"manual unavailable":          func(s *state) { s.policy.profiles.user = false },
	} {
		s := base
		change(&s)
		if slices.Contains(s.permissionView(tid, true).Choices, "full-access") {
			t.Error(reason)
		}
	}
	for reason, change := range map[string]func(*state){
		"unknown host status": func(s *state) { s.policy.idle = false },
		"running":             func(s *state) { s.status = "running" },
		"approval":            func(s *state) { s.pending = []*request{{}} },
		"question":            func(s *state) { s.questions = []*pendingQuestion{{}} },
		"replaying":           func(s *state) { s.replaying = true },
	} {
		s := base
		change(&s)
		v := s.settingsView(tid, true)
		if len(v.permissions.Choices) != 0 || v.model.Writable {
			t.Error(reason)
		}
	}
	full := base
	full.policy.note(permissionKey{mode: "full-access", sandbox: "dangerFullAccess", profile: fullProfile})
	if full.policy.restoreProfile() != readOnlyProfile || len(full.permissionView(tid, false).Choices) > 0 {
		t.Fatal("untrusted original profile")
	}
	full.policy.restore = workspaceProfile
	if full.policy.restoreProfile() != workspaceProfile {
		t.Fatal("lost verified restore point")
	}
	full.policy.profiles.workspace = false
	if full.policy.restoreProfile() != readOnlyProfile {
		t.Fatal("attempted to restore a profile no longer allowed by the host")
	}
	full.policy.note(key)
	if full.policy.restore != "" {
		t.Fatal("external update left obsolete restore point")
	}
}

func TestSettingsEventsInvalidateModelAndPolicyRevisions(t *testing.T) {
	c, s := example(t)
	event := func(id, dir, name, effort string) {
		sendEvent(c, "thread/settings/updated", object{"threadId": id, "threadSettings": object{
			"cwd": dir, "model": name, "effort": effort, "modelProvider": "offline", "approvalPolicy": "on-request", "approvalsReviewer": "user",
			"sandboxPolicy": object{"type": "workspaceWrite"}, "activePermissionProfile": object{"id": workspaceProfile},
		}}, "")
	}
	event(tid, s.project.Dir, "m", "low")
	old := s.policy.revision
	event(foreign, s.project.Dir, "other", "high")
	event(tid, s.project.Dir, "m", "low")
	if old == "" || old != s.policy.revision || !s.policy.checked.IsZero() {
		t.Fatal("duplicate or unrelated change")
	}
	event(tid, s.project.Dir, "m", "high")
	changed := s.policy.revision
	if changed == old || !s.policy.checked.IsZero() {
		t.Fatal("missed effort change")
	}
	event(tid, s.project.Dir, "m", "low")
	if s.policy.revision == old || s.policy.revision == changed {
		t.Fatal("reused stale revision after ABA")
	}
	event(tid, s.project.Dir+"-other", "m", "low")
	if s.policy.revision != "" || s.policy.model != "" {
		t.Fatal("kept settings after project change")
	}
}

func TestSettingsModelSelectionUsesHostDefault(t *testing.T) {
	var m nativeModel
	if err := json.Unmarshal([]byte(`{"model":"m","defaultReasoningEffort":"low","supportedReasoningEfforts":[{"reasoningEffort":"low"},{"reasoningEffort":"high"}]}`), &m); err != nil {
		t.Fatal(err)
	}
	for requested, want := range map[string]string{"": "low", "high": "high", "low": "low"} {
		got, err := resolveSelection([]nativeModel{m}, model.Set{Model: "m", Effort: requested})
		if err != nil || got.model != "m" || got.effort != want {
			t.Fatal("host model selection", got, err)
		}
	}
	hidden, unknown := m, m
	hidden.Hidden = true
	unknown.DefaultReasoningEffort = "unsupported"
	for _, row := range []struct {
		rows []nativeModel
		q    model.Set
	}{
		{nil, model.Set{Model: "m"}},
		{[]nativeModel{hidden}, model.Set{Model: "m"}},
		{[]nativeModel{unknown}, model.Set{Model: "m"}},
		{[]nativeModel{m, m}, model.Set{Model: "m"}},
		{[]nativeModel{m}, model.Set{Model: "wrong", Effort: "low"}},
		{[]nativeModel{m}, model.Set{Model: "m", Effort: "unsupported"}},
	} {
		if _, err := resolveSelection(row.rows, row.q); err == nil {
			t.Fatal("accepted invalid catalog choice")
		}
	}
}

func TestFullAccessManagedRequirements(t *testing.T) {
	rules := managedRequirements{AllowedApprovalPolicies: []json.RawMessage{json.RawMessage(`"on-request"`), json.RawMessage(`{"granular":{}}`)}}
	if rules.permitsPolicy("never") || !rules.permitsPolicy("on-request") || rules.permits([]string{}, "danger-full-access") || !rules.permits(nil, "read-only") {
		t.Fatal("managed policy limits ignored")
	}
}

func TestEffortlessModelAndMissingSpeedMetadata(t *testing.T) {
	rows := []nativeModel{{Model: "native-lite", DisplayName: "Lite"}}
	chosen, err := resolveSelection(rows, model.Set{Model: "native-lite"})
	if err != nil || chosen.model != "native-lite" || chosen.effort != "" {
		t.Fatal(chosen, err)
	}
	if _, err := resolveSelection(rows, model.Set{Model: "native-lite", Effort: "high"}); err == nil {
		t.Fatal("invented reasoning support")
	}
	view := catalogSnapshot(model.Snapshot{SessionID: "s", Model: "native-lite"}, rows)
	if !view.Valid() || len(view.Models) != 1 || view.Fast != nil || view.Models[0].Efforts == nil || len(view.Models[0].Efforts) != 0 {
		t.Fatal(view)
	}
}
