package agy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"tapit/protocol/approval"
	"tapit/protocol/session"
)

func TestExtendedApprovalsRequireExplicitGrants(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := func(name string) string {
		t.Helper()
		v := filepath.Join(base, name)
		if err := os.MkdirAll(v, 0700); err != nil {
			t.Fatal(err)
		}
		return v
	}
	agent, home := dir(".gemini"), dir("tapit")
	read, nested, files := dir("read"), dir("read/nested"), dir("write")
	work := dir("work")
	link := filepath.Join(base, "link")
	if err := os.Symlink(read, link); err != nil {
		t.Fatal(err)
	}
	a := Adapter{General: true, Home: home}
	for _, bad := range []string{"relative", "/", base, home, agent, dir("tapit/nested"), read + "/.", read + "/", link,
		dir("rule*"), dir(".hidden"), dir("root,other"), dir("root(etc)"), dir("root\n"), filepath.Join(base, "missing")} {
		a.SessionReadRoot = bad
		if _, _, err := a.installScope(t.Context(), agent); err == nil {
			t.Fatalf("unsafe read root %q", bad)
		}
	}
	for _, pair := range [][2]string{{read, read}, {read, link}, {read, nested}, {nested, read}} {
		for _, target := range []*string{&a.EditRoot, &a.WriteRoot, &a.SessionWriteRoot} {
			a.SessionReadRoot, *target = pair[0], pair[1]
			if _, _, err := a.installScope(t.Context(), agent); err == nil {
				t.Fatal("read root overlaps write", pair)
			}
			*target = ""
		}
	}
	a.SessionReadRoot = read
	_, grant, err := a.installScope(t.Context(), agent)
	if err != nil || grant.SessionReadIdentity == "" || grant.SessionReadRoot != read || grant.SessionWriteRoot != "" ||
		grant.NativeCommand || grant.SessionApprovals || grant.OutsideSandbox {
		t.Fatal("read opt-in is not independent", err)
	}
	a.SessionReadRoot = ""
	a.NativeCommand = true
	a.CommandRoot = work
	_, basic, err := a.installScope(t.Context(), agent)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(basic)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"session_read", "session_approvals", "persistent_approvals", "outside_sandbox"} {
		if strings.Contains(string(raw), key) {
			t.Fatalf("native command gained %s", key)
		}
	}
	for options := 1; options <= 7; options++ {
		a.SessionApprovals = options&1 != 0
		a.PersistentApprovals = options&2 != 0
		a.OutsideSandbox = options&4 != 0
		for _, native := range []bool{false, true} {
			for _, root := range []string{"", work} {
				a.NativeCommand, a.CommandRoot = native, root
				a.SessionWriteRoot, a.SessionReadRoot = files, read
				_, s, err := a.installScope(t.Context(), agent)
				if options == 2 && !native {
					if err != nil || !s.PersistentRead || s.NativeCommand {
						t.Fatal("single-file persistence implied a native command", err)
					}
					continue
				}
				if !native || root == "" {
					if err == nil {
						t.Fatalf("options %d require a native command root", options)
					}
					continue
				}
				if err != nil || !s.NativeCommand || s.CommandRoot != work || s.CommandIdentity == "" ||
					s.SessionApprovals != a.SessionApprovals || s.PersistentRead != a.PersistentApprovals ||
					s.OutsideSandbox != a.OutsideSandbox || s.SessionReadRoot != read || s.SessionWriteRoot != files {
					t.Fatalf("options %d not preserved independently: %v", options, err)
				}
			}
		}
	}
}

func TestApprovalScopesAreIndependentCapabilities(t *testing.T) {
	for bits := 0; bits < 16; bits++ {
		c := Client{CommandsEnabled: true, NativeCommandEnabled: true, CommandProject: "work",
			SessionApprovals: bits&1 != 0, PersistentRead: bits&2 != 0, OutsideSandbox: bits&4 != 0}
		if bits&8 != 0 {
			c.SessionReadRoot = "/tmp/text"
		}
		caps := c.Capabilities()
		if slices.Contains(caps, "approval.scopes") != (bits&13 != 0) || slices.Contains(caps, "approval.directory-session") ||
			!slices.Contains(caps, "approval.decision") || c.canDecide("directory_session") != (bits&8 != 0) ||
			c.canDecide("session") != (bits&1 != 0) || c.canDecide("persistent") != (bits&10 == 10) ||
			c.canDecide("always") || !c.canDecide("once") || !c.canDecide("deny") {
			t.Fatalf("mixed capabilities %d", bits)
		}
		c.NativeCommandEnabled = false
		if c.canDecide("session") || c.canDecide("persistent") != (bits&10 == 10) || c.approvalScopes() != (bits&8 != 0) {
			t.Fatal("non-native command received scoped choices")
		}
	}
	read := Client{SessionReadRoot: "/tmp/sample"}
	if !read.canApprove() || !read.canDecide("directory_session") || read.canDecide("session") ||
		read.canDecide("persistent") || !slices.Contains(read.Capabilities(), "approval.scopes") {
		t.Fatal("a read-only root must work without command or write delegation")
	}
}

func TestScopedOffersRequireExactRootAndFlags(t *testing.T) {
	const root = "/private/tmp/read"
	base := Client{sessionID: "s", SessionReadRoot: root, CommandsEnabled: true, NativeCommandEnabled: true, CommandProject: "work",
		SessionApprovals: true, OutsideSandbox: true}
	raw := reply{}
	p := &approval.Request{HostManaged: true, Ref: approval.Ref{ApprovalID: "a", SessionID: "s", TurnID: "1", InstanceID: "i", CallID: "c"}}
	raw.Data.Approval = p
	full := session.Read{SessionID: "s", IncludeHostLifetime: true, IncludeApprovalScopes: true}
	check := func(client Client, v session.Read, d approval.Details, want bool) {
		t.Helper()
		p.Details = &d
		got, err := client.readPayload(v, raw)
		if (err == nil) != want || want && got != p {
			t.Fatalf("unexpected result for %+v: %v", d, err)
		}
	}
	read := approval.Details{Operation: "read", TargetKind: "file", Target: root + "/hello.txt", DirectoryAccess: "read",
		SessionDirectory: root, Negative: "decline"}
	cmd := approval.Details{Operation: "command", TargetKind: "project", Target: "work", Content: "/usr/bin/printf ok",
		Negative: "decline", OutsideSandbox: true, SessionRule: "/usr/bin/printf", AllowSession: true}
	saved := read
	saved.PersistentRule, saved.PersistentScope = "read_file("+read.Target+")", "user"
	check(base, full, saved, false) // a command grant is not a file grant
	files := Client{sessionID: "s", SessionReadRoot: root, PersistentRead: true}
	check(files, full, saved, true)
	if !files.canDecide("persistent") || files.canDecide("session") || files.scopedCommands() {
		t.Fatal("saved read must be independent of command access")
	}
	files.DynamicRead = true
	check(files, full, saved, false)
	if files.canDecide("persistent") {
		t.Fatal("dynamic parents cannot be saved")
	}
	files.DynamicRead = false
	files.SessionReadRoot += "-other"
	check(files, full, saved, false)
	for _, d := range []approval.Details{read, cmd} {
		check(base, full, d, true)
		for _, v := range []session.Read{{SessionID: "s", IncludeHostLifetime: true}, {SessionID: "s", IncludeApprovalScopes: true}} {
			check(base, v, d, false)
		}
		p.HostManaged = false
		p.ExpiresAtMS = 1 << 62
		check(base, full, d, false)
		p.HostManaged = true
		p.ExpiresAtMS = 0
	}
	for _, target := range []string{root, root + "/other/a.md", root + "/.hidden.txt", root + "/file.go", root + "/../read/a.md", root + "-else/a.txt"} {
		d := read
		d.Target = target
		check(base, full, d, false)
	}
	c := base
	c.SessionReadRoot = ""
	c.SessionWriteRoot = root
	check(c, full, read, false)
	c.SessionReadRoot = root + "-else"
	check(c, full, read, false)
	for _, mutate := range []func(*approval.Details){
		func(d *approval.Details) { d.Content = "not empty" },
		func(d *approval.Details) { d.DirectoryAccess = "write" },
		func(d *approval.Details) { d.Negative = "cancel" },
		func(d *approval.Details) { d.SessionRule = "read_file(*)"; d.AllowSession = true },
	} {
		d := read
		mutate(&d)
		check(base, full, d, false)
	}
	for _, rule := range []string{"", "*", "/usr/bin/print", "/usr/bin/printf ", "command(/usr/bin/printf)", "regex:.*",
		"/usr/bin/printf\n", strings.Repeat("a", 1025)} {
		d := cmd
		d.SessionRule = rule
		check(base, full, d, false)
	}
	for _, change := range []func(*Client){
		func(c *Client) { c.SessionApprovals = false },
		func(c *Client) { c.CommandProject = "other" },
		func(c *Client) { c.OutsideSandbox = false },
		func(c *Client) { c.NativeCommandEnabled = false },
		func(c *Client) { c.CommandsEnabled = false },
	} {
		c := base
		change(&c)
		check(c, full, cmd, false)
	}
	once := cmd
	once.AllowSession, once.SessionRule = false, ""
	c = base
	c.SessionApprovals = false
	check(c, full, once, true)
	once.OutsideSandbox = false
	// Ordinary in-sandbox commands also use Details; the native command root
	// and host lifetime are still required.
	check(c, full, once, true)
	once.Target = "another"
	check(c, full, once, false)
	// A valid file grant may never enable a persistent command prefix.
	persist := cmd
	persist.PersistentRule, persist.PersistentScope = cmd.SessionRule, "project"
	c = base
	c.PersistentRead = true
	check(c, full, persist, false)
	persist.PersistentScope = "unspecified"
	check(base, full, persist, false)
	persist.PersistentScope = "project"
	persist.PersistentRule = "/usr/bin/printf ok"
	check(base, full, persist, false)
}
