package codex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestDesktopWorkspaceAttachment(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	root := filepath.Join(home, "visualizations", "2026", "12", "25", tid)
	th := thread{ID: tid, Cwd: t.TempDir(), CreatedAt: stamp.Unix()}
	if err = os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	mode := func(writeRoot string) permissionKey {
		raw, _ := json.Marshal(object{"type": "workspaceWrite", "writableRoots": []string{writeRoot}, "networkAccess": false, "excludeTmpdirEnvVar": false, "excludeSlashTmp": false})
		return (nativePermissions{ApprovalPolicy: json.RawMessage(`"on-request"`), ApprovalsReviewer: "user", ActivePermissionProfile: json.RawMessage(`{"id":":workspace"}`), Sandbox: raw}).key()
	}
	key := mode(root)
	roots := []string{th.Cwd, root}
	attachment, ok := settingsRoots(home, th, roots, key)
	if !ok || attachment != root {
		t.Fatal("desktop-generated visualization root missing")
	}
	s := state{policy: permissionState{permissionKey: key, idle: true, profiles: profileAccess{user: true, readOnly: true, workspace: true, full: true}}}
	enabled := func() bool { return slices.Contains(s.permissionView(tid, true).Choices, "full-access") }
	if enabled() {
		t.Fatal("unverified path")
	}
	s.policy.profiles.visualization = attachment
	if !enabled() {
		t.Fatal("verified desktop workspace not recognized")
	}
	s.policy.writeRoot = filepath.Join(root, "other")
	if enabled() {
		t.Fatal("changed attachment")
	}
	for _, disabled := range []permissionKey{{profile: "custom", sandbox: "workspaceWrite", writeRoot: root}, {profile: workspaceProfile, sandbox: "workspaceWrite", legacy: true, writeRoot: root}, {profile: workspaceProfile, sandbox: "workspaceWrite", modified: true, writeRoot: root}, mode(th.Cwd), mode("")} {
		if _, ok := settingsRoots(home, th, roots, disabled); ok {
			t.Fatal("unsafe profile")
		}
	}
	for _, bad := range [][]string{{th.Cwd}, {root, th.Cwd}, {th.Cwd, th.Cwd}, {th.Cwd, root, th.Cwd}, {th.Cwd, filepath.Dir(root)}} {
		if _, ok := settingsRoots(home, th, bad, key); ok {
			t.Fatal("different root set accepted")
		}
	}
	for _, p := range []string{filepath.Join(home, "visualizations", "2026", "12", "19", tid), filepath.Join(filepath.Dir(root), foreign), filepath.Join(home, "extra"), filepath.Join(home, "sub", "visualizations", "2026", "12", "25", tid)} {
		if err = os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
		if _, ok := settingsRoots(home, th, []string{th.Cwd, p}, mode(p)); ok {
			t.Fatal("accepted unrelated path")
		}
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	if _, ok := settingsRoots(home, th, roots, key); ok {
		t.Fatal("missing directory")
	}
	if err := os.Symlink(th.Cwd, root); err == nil {
		if _, ok := settingsRoots(home, th, roots, key); ok {
			t.Fatal("symlink accepted")
		}
	}
}

func TestRestoredDesktopThreadKeepsOriginalVisualizationDate(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th := thread{ID: "01a29cfa-594f-7000-8000-000000000000", Cwd: t.TempDir(), CreatedAt: time.Date(2026, 12, 24, 11, 0, 0, 0, time.UTC).Unix()}
	policy := permissionKey{mode: "full-access", profile: fullProfile, sandbox: "dangerFullAccess"}
	for _, day := range []string{"22", "20"} {
		d := filepath.Join(home, "visualizations", "2026", "12", day, th.ID)
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
		if _, ok := settingsRoots(home, th, []string{th.Cwd, d}, policy); ok != (day == "22") {
			t.Fatal(day, ok)
		}
	}
}
