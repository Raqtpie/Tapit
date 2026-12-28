package cli

import (
	"testing"

	"tapit/internal/agents/agy"
	"tapit/internal/agents/cc"
	"tapit/internal/agents/codex"
)

func TestConnectOffersNativeDirectoriesWithoutExplicitPaths(t *testing.T) {
	home := t.TempDir()
	for _, name := range []string{"cc", "agy", "codex"} {
		f := connectionFlags{userPlugin: name == "cc"}
		a, err := f.adapter(home, name)
		if err != nil {
			t.Fatal(err)
		}
		switch c := a.(type) {
		case *cc.Adapter:
			if !c.DynamicDirectories || !c.DiscoverProjects || c.SessionApprovals || c.OutsideSandbox {
				t.Fatal("CC discovery should include only live directory prompts")
			}
		case *agy.Adapter:
			if !c.DynamicDirectories || c.SessionApprovals || c.OutsideSandbox {
				t.Fatal("AGY missing live directory option or unrelated grant")
			}
		case *codex.Adapter:
			if !c.DynamicDirectories || c.Commands || c.FullAccess {
				t.Fatal("Codex missing live directory option or unrelated grant")
			}
		default:
			t.Fatal("wrong adapter")
		}
	}
}

func TestNativeApprovalScopeFlags(t *testing.T) {
	h, p := t.TempDir(), t.TempDir()
	named := []string{p}
	for _, bad := range []struct {
		name  string
		flags connectionFlags
	}{
		{"cc", connectionFlags{projects: named, sessionReadRoot: p}},
		{"cc", connectionFlags{userPlugin: true, discoverProjects: true, sessionReadRoot: p}},
		{"cc", connectionFlags{userPlugin: true, projects: named, sessionWriteRoot: p}},
		{"cc", connectionFlags{userPlugin: true, projects: named, persistentApprovals: true}},
		{"cc", connectionFlags{userPlugin: true, projects: named, webFetchApprovals: true, outsideSandbox: true}},
		{"cc", connectionFlags{projects: named, commandRoot: p, sessionApprovals: true}},
		{"codex", connectionFlags{projects: named, sessionReadRoot: "relative"}},
		{"codex", connectionFlags{projects: named, networkApprovals: true, persistentApprovals: true}},
		{"codex", connectionFlags{commands: true, webFetchApprovals: true}},
		{"agy", connectionFlags{persistentApprovals: true}},
		{"agy", connectionFlags{persistentApprovals: true, sessionWriteRoot: p}},
		{"agy", connectionFlags{commandRoot: p, outsideSandbox: true}},
		{"agy", connectionFlags{nativeCommand: true, commandRoot: p, webFetchApprovals: true}},
		{"agy", connectionFlags{commandRoot: p, sessionApprovals: true}},
	} {
		if _, err := bad.flags.adapter(h, bad.name); err == nil {
			t.Fatalf("unexpected grant: %s %+v", bad.name, bad.flags)
		}
	}
	onlyRead, readErr := (connectionFlags{sessionReadRoot: p, persistentApprovals: true}).adapter(h, "agy")
	if readErr != nil {
		t.Fatal(readErr)
	}
	if c := onlyRead.(*agy.Adapter); c.NativeCommand || !c.PersistentApprovals || c.SessionReadRoot != p || c.OutsideSandbox {
		t.Fatal("read grant implied a command")
	}
	common := connectionFlags{projects: named, sessionWriteRoot: p, sessionReadRoot: p, sessionApprovals: true, persistentApprovals: true, outsideSandbox: true}
	f := common
	f.commands = true
	a, err := f.adapter(h, "codex")
	if err != nil {
		t.Fatal(err)
	}
	if c := a.(*codex.Adapter); !c.Commands || c.FullAccess || !c.OutsideSandbox || !c.SessionApprovals || !c.PersistentApprovals || c.SessionReadRoot != p || c.SessionWriteRoot != p {
		t.Fatal("codex grant mismatch")
	}
	f = common
	f.commandRoot, f.nativeCommand = p, true
	a, err = f.adapter(h, "agy")
	if err != nil {
		t.Fatal(err)
	}
	if c := a.(*agy.Adapter); !c.NativeCommand || !c.OutsideSandbox || !c.SessionApprovals || !c.PersistentApprovals || c.SessionReadRoot != p || c.SessionWriteRoot != p {
		t.Fatal("agy grant mismatch")
	}
	f = common
	f.commandRoot, f.dir, f.userPlugin, f.webFetchApprovals = p, p, true, true
	a, err = f.adapter(h, "cc")
	if err != nil {
		t.Fatal(err)
	}
	if c := a.(*cc.Adapter); !c.UserPlugin || !c.WebFetchApprovals || !c.OutsideSandbox || !c.SessionApprovals || !c.PersistentApprovals || c.SessionReadRoot != p || c.SessionWriteRoot != p {
		t.Fatal("cc grant mismatch")
	}
	f = connectionFlags{userPlugin: true, projects: named, webFetchApprovals: true, persistentApprovals: true}
	a, err = f.adapter(h, "cc")
	if err != nil {
		t.Fatal(err)
	}
	if c := a.(*cc.Adapter); c.CommandRoot != "" || c.OutsideSandbox || c.SessionApprovals || c.SessionReadRoot != "" || c.SessionWriteRoot != "" {
		t.Fatal("WebFetch implied other grants")
	}
}
