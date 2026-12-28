package agy

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"tapit/protocol/approval"
	"tapit/protocol/session"
)

func TestIndependentCommandAndTreeScope(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "workspace")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	a := &Adapter{General: true, NativeCreate: true, WriteRoot: dir, PermissionSwitch: true}
	_, scope, err := a.installScope(t.Context(), filepath.Join(base, ".gemini"))
	if err != nil || scope.CommandRoot != "" || scope.StopAll {
		t.Fatal("implicit grant", err)
	}
	data, err := json.Marshal(scope)
	if err != nil {
		t.Fatal(err)
	}
	var basic map[string]any
	if err := json.Unmarshal(data, &basic); err != nil || basic["command_root"] != nil ||
		basic["command_identity"] != nil || basic["native_command"] != nil || basic["edit_root"] != nil ||
		basic["edit_identity"] != nil || basic["stop_all"] != nil ||
		basic["session_write_root"] != nil || basic["session_write_identity"] != nil {
		t.Fatal("new grants in basic scope")
	}
	a.StopAll = true
	if _, _, err := a.installScope(t.Context(), base); err == nil {
		t.Fatal("tree cancellation without native interruption")
	}
	a.NativeStop = true
	symlink := filepath.Join(base, "alias")
	if err := os.Symlink(dir, symlink); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"/", ".", "relative", base, symlink, dir + "/.", dir + "/",
		"/" + dir, dir + "/../workspace", filepath.Join(base, "absent")} {
		a.CommandRoot = invalid
		if _, _, err := a.installScope(t.Context(), filepath.Join(base, ".gemini")); err == nil {
			t.Fatal("invalid command root", invalid)
		}
	}
	for _, name := range []string{"workspace ", " work", "a\u200bb", "a\u202eb", "a\nb", "\x01", "a\u2028b"} {
		a.CommandRoot = filepath.Join(base, name)
		if err := os.Mkdir(a.CommandRoot, 0700); err != nil {
			t.Fatal(err)
		}
		if _, _, err := a.installScope(t.Context(), filepath.Join(base, ".gemini")); err == nil {
			t.Fatalf("ambiguous directory %q", name)
		}
	}
	a.WriteRoot = ""
	a.CommandRoot = dir
	_, scope, err = a.installScope(t.Context(), filepath.Join(base, ".gemini"))
	if err != nil || scope.CommandRoot != dir || scope.CommandIdentity == "" || !scope.StopAll {
		t.Fatal("explicit grants missing", err)
	}
	if err := os.Rename(dir, dir+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if next := scopedDirectory(dir); next == "" || next == scope.CommandIdentity {
		t.Fatal("directory replaced without identity change")
	}
	c := &Client{sessionID: "s", CommandsEnabled: true, StopEnabled: true}
	if slices.Contains(c.Capabilities(), "approval.decision") || slices.Contains(c.Capabilities(), "session.stop.all") {
		t.Fatal("legacy command root granted native approval or cancellation")
	}
	c.NativeCommandEnabled, c.CommandProject = true, "workspace"
	if !slices.Contains(c.Capabilities(), "approval.decision") {
		t.Fatal("explicit native command grant lost")
	}
	stop := session.Stop{Target: session.Target{SessionID: "s", TurnID: "t"}, All: true}
	if err := c.Stop(t.Context(), stop); !errors.Is(err, ErrUnavailable) {
		t.Fatal("old worker should reject broad cancellation before IPC", err)
	}
	c.StopAllEnabled = true
	if !slices.Contains(c.Capabilities(), "session.stop.all") {
		t.Fatal("missing explicit tree cancellation")
	}
}

func TestNativeCommandsRequireExplicitGrant(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(base, "project")
	if err := os.Mkdir(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	a := &Adapter{General: true, NativeCommand: true, WriteRoot: workspace, EditRoot: workspace}
	if _, _, err := a.installScope(t.Context(), filepath.Join(base, ".gemini")); err == nil {
		t.Fatal("native commands without command-root")
	}
	a.CommandRoot = workspace
	for _, native := range []bool{true, false} {
		a.NativeCommand = native
		_, scope, err := a.installScope(t.Context(), filepath.Join(base, ".gemini"))
		if err != nil || scope.NativeCommand != native || scope.CommandIdentity == "" {
			t.Fatal("wrong command delegation", err)
		}
		c := &Client{sessionID: "s", CommandsEnabled: true, NativeCommandEnabled: native, CommandProject: "project"}
		var r reply
		r.Data.Approval = &approval.Request{Ref: approval.Ref{SessionID: "s", TurnID: "1", ApprovalID: "a", CallID: "c", InstanceID: "i"},
			Details: &approval.Details{Operation: "command", TargetKind: "project", Target: "project", Content: "/bin/echo TEST", Negative: "decline"}}
		for _, managed := range []bool{false, true} {
			p := r.Data.Approval
			p.HostManaged = managed
			p.ExpiresAtMS = time.Now().Add(time.Hour).UnixMilli()
			if managed {
				p.ExpiresAtMS = 0
			}
			for _, support := range []bool{false, true} {
				_, err := c.readPayload(session.Read{SessionID: "s", IncludeHostLifetime: support}, r)
				if (err == nil) != (native && managed && support) {
					t.Fatal("command scope or lifetime confusion", native, managed, support)
				}
			}
		}
	}
}

func TestApprovalOperationScope(t *testing.T) {
	req := session.Read{SessionID: "s"}
	var r reply
	r.Data.Approval = &approval.Request{ExpiresAtMS: time.Now().Add(time.Hour).UnixMilli(), Ref: approval.Ref{
		ApprovalID: "a", SessionID: "s", InstanceID: "i", TurnID: "t", CallID: "c",
	}}
	for _, op := range []string{"command", "create", "overwrite", "replace", "other"} {
		kind := "file"
		if op == "command" {
			kind = "project"
		}
		r.Data.Approval.Details = &approval.Details{Operation: op, TargetKind: kind, Target: "sample", Content: "demo", Negative: "decline"}
		for _, enabled := range []bool{true, false} {
			c := &Client{sessionID: "s", CommandsEnabled: enabled, WriteEnabled: !enabled}
			if _, err := c.readPayload(req, r); err == nil {
				t.Fatal("legacy preflight accepted", op, enabled)
			}
			native := r
			p := *r.Data.Approval
			p.HostManaged, p.ExpiresAtMS = true, 0
			native.Data.Approval = &p
			want := !enabled && (op == "create" || op == "overwrite")
			if _, err := c.readPayload(session.Read{SessionID: "s", IncludeHostLifetime: true}, native); (err == nil) != want {
				t.Fatal("wrong native scope", op, enabled, err)
			}
		}
	}
}

func TestNativeCommandReadNegotiation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("macOS plugin socket")
	}
	dir, err := os.MkdirTemp("/tmp", "tapit-commands-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "worker.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	for _, enabled := range []bool{false, true} {
		for _, managed := range []bool{false, true} {
			client := &Client{sessionID: "s", socket: socket, CommandsEnabled: true, NativeCommandEnabled: enabled}
			done := make(chan error, 1)
			go func() {
				_, err := client.Read(t.Context(), session.Read{SessionID: "s", IncludeHostLifetime: managed})
				done <- err
			}()
			if err := listener.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
				t.Fatal(err)
			}
			conn, err := listener.Accept()
			if err != nil {
				t.Fatal(err)
			}
			var req struct {
				Op   string
				Body map[string]any
			}
			err = json.NewDecoder(conn).Decode(&req)
			conn.Close()
			if !errors.Is(<-done, ErrUnavailable) || err != nil || req.Op != "read" || req.Body["session_id"] != "s" {
				t.Fatal("wrong request", err)
			}
			val, ok := req.Body["include_native_command"]
			if ok != (enabled && managed) || ok && val != true {
				t.Fatal("unexpected native grant", req.Body)
			}
		}
	}
}

func TestEditRequiresSeparateScopeAndCapableReader(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(base, "code")
	for _, dir := range []string{workspace, filepath.Join(base, ".hidden")} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(workspace, alias); err != nil {
		t.Fatal(err)
	}
	a := &Adapter{General: true, EditRoot: workspace}
	_, scope, err := a.installScope(t.Context(), filepath.Join(base, ".gemini"))
	if err != nil || scope.EditRoot != workspace || scope.EditIdentity == "" || scope.CommandRoot != "" {
		t.Fatal("wrong editing scope", err)
	}
	for _, dir := range []string{alias, base, workspace + "/.", filepath.Join(base, ".hidden")} {
		a.EditRoot = dir
		if _, _, err := a.installScope(t.Context(), filepath.Join(base, ".gemini")); err == nil {
			t.Fatal("invalid edit root", dir)
		}
	}
	c := &Client{sessionID: "s", EditEnabled: true}
	if !slices.Contains(c.Capabilities(), "approval.decision") {
		t.Fatal("edit-only delegation missing")
	}
	var r reply
	r.Data.Approval = &approval.Request{HostManaged: true, Ref: approval.Ref{
		ApprovalID: "a", SessionID: "s", InstanceID: "i", TurnID: "t", CallID: "c",
	}, Details: &approval.Details{Operation: "replace", TargetKind: "file", Target: "sample.go", Content: "diff", Negative: "decline"}}
	for _, lifetime := range []bool{false, true} {
		for _, changes := range []bool{false, true} {
			req := session.Read{SessionID: "s", IncludeHostLifetime: lifetime, IncludeChanges: changes}
			if _, err := c.readPayload(req, r); (err == nil) != (lifetime && changes) {
				t.Fatal("missing lifetime or edit support", err)
			}
		}
	}
	r.Data.Approval.HostManaged = false
	req := session.Read{SessionID: "s", IncludeHostLifetime: true, IncludeChanges: true}
	for _, expiry := range []int64{0, 1} {
		r.Data.Approval.ExpiresAtMS = expiry
		if _, err := c.readPayload(req, r); err == nil {
			t.Fatal("accepted expired or unqualified approval")
		}
	}
}
