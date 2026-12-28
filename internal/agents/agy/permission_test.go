package agy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"tapit/internal/lifecycle"
	"tapit/protocol/permission"
)

func TestAGYPresetCapabilityIsExplicit(t *testing.T) {
	c := &Client{sessionID: "one"}
	if slices.Contains(c.Capabilities(), "permission.read") {
		t.Fatal("worker without capability advertised presets")
	}
	c.ReadPresets = true
	if !slices.Contains(c.Capabilities(), "permission.read") || slices.Contains(c.Capabilities(), "permission.set") {
		t.Fatal("read-only policy")
	}
	// A rejected command must fail before connecting to a socket.
	c.SwitchPresets = true
	if !slices.Contains(c.Capabilities(), "permission.set") {
		t.Fatal("missing delegated preset change")
	}
	ctx := context.Background()
	for _, mode := range []string{"full-access", "default", "dontAsk", "plan"} {
		if _, err := c.SetPermissions(ctx, permission.Set{SessionID: "one", Mode: mode, Revision: "v"}); !errors.Is(err, ErrUnavailable) {
			t.Fatal(mode, err)
		}
	}
	if _, err := c.Permissions(ctx, permission.Read{SessionID: "other"}); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
}

func TestPresetModuleUpgradePreservesScope(t *testing.T) {
	root := t.TempDir()
	dst, staged := filepath.Join(root, "old"), filepath.Join(root, "staged")
	for _, dir := range []string{dst, staged} {
		if err := renderPlugin(root, dir, "owner", "projects", "", false); err != nil {
			t.Fatal(err)
		}
	}
	marker := filepath.Join(root, "scope.json")
	if err := os.WriteFile(marker, []byte(`{"permission_switch":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	// A failed health check must restore the prior plugin exactly.
	module := filepath.Join(dst, "sidecars/link/worker.py")
	if err := os.WriteFile(module, []byte("fixture worker"), 0600); err != nil {
		t.Fatal(err)
	}
	plan, err := lifecycle.PluginFiles(dst, staged, bundle)
	if err != nil || len(plan) != 1 {
		t.Fatal("invalid replacement plan", err)
	}
	failed := errors.New("simulated enable failure")
	if err = lifecycle.Apply(plan, func() error { return failed }, nil); !errors.Is(err, failed) {
		t.Fatal(err)
	}
	if old, e := os.ReadFile(module); e != nil || string(old) != "fixture worker" {
		t.Fatal("rollback failed", e)
	}
	if err = lifecycle.Apply(plan, func() error { return lifecycle.SameFiles(dst, staged, bundle) }, nil); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(marker); err != nil || string(raw) != `{"permission_switch":false}` {
		t.Fatal("changed opt-in", err)
	}
}
