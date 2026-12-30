package cli

import (
	"strings"
	"testing"

	"tapit/internal/agents/agy"
	"tapit/internal/agents/cc"
	"tapit/internal/agents/codex"
)

func TestPermissionScopeOptIns(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	for _, tc := range []struct {
		name string
		f    connectionFlags
	}{
		{"cc", connectionFlags{fullAccess: true, permissionSwitch: true}},
		{"agy", connectionFlags{userPlugin: true}},
		{"codex", connectionFlags{userPlugin: true}},
		{"cc", connectionFlags{userPlugin: true, cliCreate: true, projects: []string{project}}},
		{"cc", connectionFlags{editRoot: project}},
		{"cc", connectionFlags{commandFileRoot: project, projects: []string{project}, commands: true}},
		{"codex", connectionFlags{commandFileRoot: project, commands: true}},
		{"codex", connectionFlags{commandFileRoot: project, projects: []string{project}}},
		{"codex", connectionFlags{commandFileRoot: "relative", projects: []string{project}, commands: true}},
		{"agy", connectionFlags{networkApprovals: true}},
		{"agy", connectionFlags{sessionWriteRoot: "relative"}},
		{"codex", connectionFlags{sessionWriteRoot: project}},
		{"cc", connectionFlags{sessionWriteRoot: project}},
		{"agy", connectionFlags{nativeCommand: true}},
		{"agy", connectionFlags{cliCreate: true, projects: []string{project}}},
		{"cc", connectionFlags{cliCreate: true, generalDir: project}},
		{"cc", connectionFlags{cliTools: true, projects: []string{project}, dir: project}},
		{"cc", connectionFlags{cliTools: true, cliCreate: true, projects: []string{project}}},
		{"agy", connectionFlags{cliTools: true, cliCreate: true, projects: []string{project}, commandRoot: project}},
		{"codex", connectionFlags{cliCreate: true, projects: []string{project}}},
		{"agy", connectionFlags{nativeCommand: true, commandRoot: "relative"}},
		{"cc", connectionFlags{nativeCommand: true, commandRoot: project, projects: []string{project}}},
		{"codex", connectionFlags{nativeCommand: true, commandRoot: project}},
		{"agy", connectionFlags{desktopModes: true}},
		{"codex", connectionFlags{desktopModes: true}},
		{"codex", connectionFlags{fullAccess: true}},
		{"codex", connectionFlags{sessionApprovals: true}},
		{"codex", connectionFlags{editRoot: "relative"}},
	} {
		if _, err := tc.f.adapter(home, tc.name); err == nil {
			t.Fatalf("incompatible flags for %s", tc.name)
		}
	}
	for _, enabled := range []bool{false, true} {
		f := connectionFlags{permissionSwitch: true, fullAccess: enabled, sessionApprovals: enabled, networkApprovals: enabled}
		a, err := f.adapter(home, "codex")
		if err != nil {
			t.Fatal(err)
		}
		c := a.(*codex.Adapter)
		if c.FullAccess != enabled || c.SessionApprovals != enabled || c.NetworkApprovals != enabled || c.Commands {
			t.Fatal("new grants not independent")
		}
	}
}

func TestGrantsStayWithTheirAgent(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	f := connectionFlags{projects: []string{project}, commandRoot: project, permissionSwitch: true, stopAll: true}
	a, err := f.adapter(home, "cc")
	if err != nil {
		t.Fatal(err)
	}
	if a.(*cc.Adapter).CLICreate {
		t.Fatal("implicit CLI authority")
	}
	cli, err := (connectionFlags{projects: []string{project}, cliCreate: true}).adapter(home, "cc")
	if err != nil || !cli.(*cc.Adapter).CLICreate || cli.(*cc.Adapter).NativeCreate {
		t.Fatal("independent CLI scope")
	}
	claude := a.(*cc.Adapter)
	if !claude.StopAll || !claude.PermissionSwitch || claude.CommandRoot != project || claude.WriteRoot != "" || claude.NativeCreate {
		t.Fatal("CC scope")
	}
	if _, err := f.adapter(home, "agy"); err == nil {
		t.Fatal("AGY tree without native stop")
	}
	f.native, f.nativeCommand = true, true
	a, err = f.adapter(home, "agy")
	if err != nil {
		t.Fatal(err)
	}
	ag := a.(*agy.Adapter)
	if !ag.NativeCommand || !ag.StopAll || !ag.NativeStop || !ag.PermissionSwitch || ag.CommandRoot != project || ag.WriteRoot != "" {
		t.Fatal("AGY scope")
	}
	if _, err := f.adapter(home, "cc"); err == nil {
		t.Fatal("native flag silently ignored")
	}
	f.native, f.nativeCommand = false, false
	if _, err := f.adapter(home, "codex"); err == nil {
		t.Fatal("Codex accepted a command root")
	}
	f.commandRoot = ""
	a, err = f.adapter(home, "codex")
	if err != nil {
		t.Fatal(err)
	}
	cx := a.(*codex.Adapter)
	if !cx.StopAll || !cx.PermissionSwitch || cx.Commands || cx.WriteRoot != "" {
		t.Fatal("Codex scope")
	}
}

func TestCodexDiscoveryDefault(t *testing.T) {
	for _, tc := range []struct {
		f    connectionFlags
		want bool
	}{
		{connectionFlags{}, true},
		{connectionFlags{discoverProjects: true}, true},
		{connectionFlags{projects: []string{t.TempDir()}}, false},
		{connectionFlags{generalDir: t.TempDir()}, false},
	} {
		a, err := tc.f.adapter(t.TempDir(), "codex")
		if err != nil || a.(*codex.Adapter).DiscoverProjects != tc.want {
			t.Fatalf("wrong discovery setting for %+v, %v", tc.f, err)
		}
	}
}

func TestCodexStatusHints(t *testing.T) {
	for _, tc := range []struct{ dock, handoff, want string }{
		{"ready", "", ""},
		{"waiting-for-desktop", "", "Open Codex Desktop from the Dock"},
		{"waiting-for-desktop", "completed", "from the Dock to start its App Server"},
		{"private", "", "fully quit Codex Desktop"},
		{"unsupported-flag", "completed", "unrecognized App Server option"},
		{"conflict", "", "conflicting Codex startup settings"},
		{"offline", "", "login helper"},
		{"offline", "restart-required", codexRestartHint},
		{"restart-required", "", "tapit plugins upgrade codex"},
		{"restart-required", "restart-required", codexRestartHint},
		{"waiting-for-desktop", "restart-required", codexRestartHint},
		{"waiting-for-desktop", "restart-failed", codexRestartHint},
		{"waiting-for-desktop", "restarting", "Wait for tapit plugins restart codex"},
	} {
		hint := codexStatusHint(tc.dock, tc.handoff)
		if !strings.Contains(hint, tc.want) || tc.want == "" && hint != "" {
			t.Errorf("unexpected guidance for %s / %s: %q", tc.dock, tc.handoff, hint)
		}
	}
}

func TestAGYDiscoveryAndGeneralAreIndependentOfCreate(t *testing.T) {
	for _, row := range []struct {
		in                connectionFlags
		discover, general bool
	}{
		{connectionFlags{}, true, true},
		{connectionFlags{create: true}, true, true},
		{connectionFlags{general: true}, false, true},
		{connectionFlags{projects: []string{"existing"}}, false, false},
		{connectionFlags{selector: "one"}, false, false},
		{connectionFlags{discoverProjects: true, general: true}, true, true},
	} {
		got, err := row.in.adapter(t.TempDir(), "agy")
		if err != nil {
			t.Fatal(err)
		}
		a := got.(*agy.Adapter)
		if a.DiscoverProjects != row.discover || a.General != row.general || a.NativeCreate != row.in.create {
			t.Fatalf("unexpected AGY scope %+v", a)
		}
	}
}
