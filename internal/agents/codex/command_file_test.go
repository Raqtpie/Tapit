package codex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestCommandFileRequiresIndependentRoot(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	a := Adapter{Home: t.TempDir(), Socket: filepath.Join(dir, "lab.sock"), Projects: []string{dir, other}, Commands: true, WriteRoot: dir, EditRoot: dir}
	old, err := a.plan()
	if err != nil || old.CommandFileRoot != "" || slices.Contains((&client{cfg: old}).Capabilities(), "approval.command-file") {
		t.Fatal("existing registration widened", err)
	}
	a.CommandFileRoot = dir
	fresh, err := a.plan()
	if err != nil || fresh.CommandFileRoot != fresh.Projects[0].Dir || sameScope(old, fresh) || !slices.Contains((&client{cfg: fresh}).Capabilities(), "approval.command-file") {
		t.Fatal("missing command file grant", err)
	}
	a.CommandFileRoot = other
	moved, err := a.plan()
	if err != nil || sameScope(fresh, moved) {
		t.Fatal("grant changed projects silently", err)
	}
	a.CommandFileRoot = t.TempDir()
	if _, err = a.plan(); err == nil {
		t.Fatal("unregistered project")
	}
	a.CommandFileRoot = dir
	a.Commands = false
	if _, err = a.plan(); err == nil {
		t.Fatal("command approval not enabled")
	}
	a.Commands = true
	a.Projects = nil
	if e := a.Install(t.Context()); e == nil || len(a.Projects) > 0 {
		t.Fatal("implicit cwd grant")
	}
}

func fileProfile(path string) object {
	return object{"network": nil, "fileSystem": object{
		"read": nil, "write": []string{path},
		"entries": []object{{"path": object{"type": "path", "path": path}, "access": "write"}},
	}}
}

func TestCommandFileDetailsAndRouting(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs Unix link count")
	}
	c, s := example(t)
	dir, err := filepath.EvalSymlinks(s.project.Dir)
	if err != nil {
		t.Fatal(err)
	}
	s.project.Dir, c.cfg.Projects[0].Dir = dir, dir
	path := filepath.Join(dir, "allowed.txt")
	if err := os.WriteFile(path, []byte("seed"), 0600); err != nil {
		t.Fatal(err)
	}
	s.syncTurn(turn{ID: "t", Status: "inProgress"})
	c.cfg.SessionApprovals, c.cfg.NetworkApprovals, c.cfg.EditRoot = true, true, dir
	params := object{"kind": "command", "threadId": tid, "turnId": "t", "itemId": "host-call", "environmentId": "local", "cwd": dir, "command": "printf ok > allowed.txt",
		"additionalPermissions": fileProfile(path), "availableDecisions": []string{"accept", "acceptForSession", "cancel"}}
	send := func() { sendEvent(c, "item/commandExecution/requestApproval", params, "100") }
	send()
	if len(s.pending) > 0 {
		t.Fatal("old grants authorized additional access")
	}
	c.cfg.CommandFileRoot = dir
	c.cfg.Commands = false
	send()
	c.cfg.Commands = true
	c.cfg.CommandFileRoot = t.TempDir()
	send()
	c.cfg.CommandFileRoot = dir
	sendEvent(c, "item/permissions/requestApproval", params, "100")
	if len(s.pending) > 0 {
		t.Fatal("wrong permission mechanism or project")
	}
	for _, tc := range []struct {
		k string
		v any
	}{
		{"kind", "stdin"}, {"kind", nil}, {"environmentId", "remote"}, {"environmentId", nil}, {"approvalId", "retry"},
		{"cwd", filepath.Dir(dir)}, {"cwd", nil}, {"command", " "}, {"command", "bad\u202e"}, {"command", strings.Repeat("a", 5001)},
		{"availableDecisions", nil}, {"availableDecisions", []string{"cancel", "acceptForSession"}}, {"availableDecisions", []string{"accept"}},
		{"networkApprovalContext", object{"host": "127.0.0.1", "protocol": "http"}}, {"grantRoot", dir},
	} {
		value := params[tc.k]
		params[tc.k] = tc.v
		send()
		params[tc.k] = value
		if len(s.pending) > 0 {
			t.Fatalf("unexpected authorization for %s", tc.k)
		}
	}
	send()
	send()
	if len(s.pending) != 1 {
		t.Fatal("missing or duplicate request")
	}
	req := s.pending[0]
	card := req.msg.Details
	if !req.msg.Valid() || !req.msg.HostManaged || req.allowSession || card == nil || card.AllowSession ||
		card.Operation != "command_file_write" || card.TargetKind != "file" || card.Target != "allowed.txt" || card.Content != params["command"] || card.Negative != "cancel" || len(req.files) != 1 {
		t.Fatal("incorrect contents, decision or scope")
	}
	if !req.files[0].unchanged() {
		t.Fatal("valid file rejected")
	}
	if err := os.WriteFile(path, []byte("updated"), 0600); err != nil {
		t.Fatal(err)
	}
	if req.files[0].unchanged() {
		t.Fatal("stale file review")
	}
	sendEvent(c, "serverRequest/resolved", object{"threadId": tid, "requestId": 100}, "")
	if len(s.pending) != 0 {
		t.Fatal("stale grant after external answer")
	}
}

func TestCommandFileRequiresUnambiguousNativeScope(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs Unix link count")
	}
	dir := t.TempDir()
	write := func(name, text string, mode os.FileMode) string {
		p := filepath.Join(dir, name)
		if e := os.WriteFile(p, []byte(text), mode); e != nil {
			t.Fatal(e)
		}
		return p
	}
	p := write("notes.md", "text", 0600)
	encode := func(v any) json.RawMessage {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	if _, ok := commandFile(dir, encode(fileProfile(p))); !ok {
		t.Fatal("valid profile rejected")
	}
	if e := os.Mkdir(filepath.Join(dir, "sub.txt"), 0700); e != nil {
		t.Fatal(e)
	}
	link := filepath.Join(dir, "linked.txt")
	if e := os.Symlink(p, link); e != nil {
		t.Fatal(e)
	}
	two := write("two.txt", "second", 0600)
	if e := os.Link(two, filepath.Join(dir, "hard.txt")); e != nil {
		t.Fatal(e)
	}
	for _, name := range []string{dir, link, two, filepath.Join(dir, "missing.txt"), filepath.Join(dir, "sub.txt"),
		write("sub.txt/nested.txt", "x", 0600), write("run.txt", "x", 0700), write("x.bin", "x", 0600), write("binary.md", "a\x00b", 0600),
		dir + "/./notes.md", dir + "/sub.txt/../notes.md", filepath.Join(filepath.Dir(dir), "notes.md"), "notes.md"} {
		if _, ok := commandFile(dir, encode(fileProfile(name))); ok {
			t.Fatalf("unexpected path %q", name)
		}
	}
	for _, change := range []func(object, object, object){
		func(q, f, e object) { q["network"] = object{"enabled": true} },
		func(q, f, e object) { q["futureGrant"] = true },
		func(q, f, e object) { f["read"] = []string{p} },
		func(q, f, e object) { f["write"] = []string{p, p} },
		func(q, f, e object) { delete(f, "write") },
		func(q, f, e object) { delete(f, "entries") },
		func(q, f, e object) { f["entries"] = []object{e, e} },
		func(q, f, e object) { f["globScanMaxDepth"] = 0 },
		func(q, f, e object) { e["path"].(object)["path"] = two },
		func(q, f, e object) { e["path"].(object)["type"] = "glob_pattern" },
		func(q, f, e object) { e["path"].(object)["pattern"] = "*" },
		func(q, f, e object) { e["access"] = "read" },
		func(q, f, e object) { e["access"] = "deny" },
	} {
		q := fileProfile(p)
		f := q["fileSystem"].(object)
		entry := f["entries"].([]object)[0]
		change(q, f, entry)
		if _, ok := commandFile(dir, encode(q)); ok {
			t.Fatal("mixed or ambiguous grant")
		}
	}
	raw := string(encode(fileProfile(p)))
	raw = strings.Replace(raw, `"network":null`, `"network":{"enabled":true},"network":null`, 1)
	if _, ok := commandFile(dir, []byte(raw)); ok {
		t.Fatal("duplicate grant accepted")
	}
}
