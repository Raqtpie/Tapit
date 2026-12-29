package agy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/google/uuid"

	"tapit/internal/lifecycle"
	"tapit/internal/release"
)

const telemetryPath = "sidecars/link/telemetry.py"
const usagePath = "sidecars/link/usage.py"
const workerPath = "sidecars/link/worker.py"

var legacyBundle = []string{
	"plugin.json", "sidecars/link/sidecar.json", workerPath,
	"sidecars/link/catalog.py", "hooks.json", "hook.py", "tapit-owner",
	"sidecars/link/presets.py", "sidecars/link/native_approval.py", "sidecars/link/native_question.py",
	"sidecars/link/bridge_ipc.py", "sidecars/link/agy_wire.py",
	"sidecars/link/native_command.py", "sidecars/link/native_directory.py",
	"sidecars/link/session_model.py", "sidecars/link/link_platform.py", "sidecars/link/submissions.py",
}
var workerModules = []string{
	"sidecars/link/link_rpc.py", "sidecars/link/session_access.py", "sidecars/link/session_index.py",
	"sidecars/link/session_query.py", "sidecars/link/session_actions.py",
}
var sessionModules = []string{"sidecars/link/session_commands.py", "sidecars/link/session_worktree.py", "sidecars/link/session_panel.py"}
var bundle = slices.Concat(legacyBundle, workerModules, sessionModules)
var fullBundle = append(slices.Clone(bundle), telemetryPath, usagePath)

// Older installations may predate telemetry or the worker split. A group can
// be added only if every file is absent in both copies. Partial installations
// and mismatched or unexpected entries still go through SameFiles and fail.
func installedBundle(source, actual, version string) ([]string, error) {
	names := fullBundle
	if version != release.AGY {
		names = slices.Clone(legacyBundle)
		for _, group := range [][]string{workerModules, sessionModules, {telemetryPath}, {usagePath}} {
			for _, name := range group {
				_, left := os.Lstat(filepath.Join(source, name))
				_, right := os.Lstat(filepath.Join(actual, name))
				if !os.IsNotExist(left) || !os.IsNotExist(right) {
					names = append(names, group...)
					break
				}
			}
		}
	}
	if err := lifecycle.SameFiles(source, actual, names); err != nil {
		return nil, err
	}
	return names, nil
}

func upgradePlan(dir, staged string, names []string) ([]lifecycle.Change, error) {
	changes, err := lifecycle.PluginFiles(dir, staged, names)
	if err != nil {
		return nil, err
	}
	for _, name := range fullBundle {
		if slices.Contains(names, name) {
			continue
		}
		src, err := lifecycle.File(staged, name)
		if err != nil {
			return nil, err
		}
		digest, err := lifecycle.Digest(src)
		if err != nil {
			return nil, err
		}
		changes = append(changes, lifecycle.Change{
			Path: filepath.Join(dir, name), Source: src, Digest: digest, Mode: 0600,
		})
	}
	return changes, nil
}

// Configured distinguishes an absent Link process from a disconnected
// installation. This is only an availability hint, never an access grant.
func (a *Adapter) Configured() bool {
	if a.Home == "" {
		return false
	}
	path, err := lifecycle.File(a.root(), "enabled")
	if err != nil {
		return false
	}
	id, err := os.ReadFile(path)
	return err == nil && (string(id) == "projects" || uuid.Validate(string(id)) == nil)
}

func (a *Adapter) Plugin(ctx context.Context, upgrade bool) (installed, running string, err error) {
	root := a.root()
	if _, e := os.Lstat(root); os.IsNotExist(e) {
		return "", "", nil
	}
	base, e := agyDir()
	if e != nil {
		return "", "", e
	}
	source, actual := filepath.Join(root, "plugin"), installedAt(base)
	if !isOwner(base, root) {
		return "", "", lifecycle.ErrForeign
	}
	v, e := lifecycle.PluginVersion(actual, "plugin.json", pluginName)
	if e != nil {
		return "", "", e
	}
	names, e := installedBundle(source, actual, v)
	if e != nil {
		return "", "", e
	}
	hookPending := false
	active := func() string {
		r, e := a.Open(ctx)
		if e != nil {
			return "offline"
		}
		defer r.Close()
		hookPending = r.(*Client).HookPending
		if version := r.(*Client).Version; version != "" {
			return version
		}
		return "offline"
	}
	live := active()
	if !upgrade || v == release.AGY {
		return v, live, nil
	}
	if e = release.CheckUpgrade(v, release.AGY); e != nil {
		return v, live, e
	}
	if live == "offline" {
		return v, live, errors.New("start AGY and enable the existing Tapit Link before upgrading")
	}
	if hookPending {
		return v, live, errors.New("resolve the pending AGY tool approval before upgrading")
	}
	staged, e := os.MkdirTemp(root, ".upgrade-")
	if e != nil {
		return v, live, e
	}
	defer os.RemoveAll(staged)
	opts, e := savedOptions(root)
	if e != nil {
		return v, live, e
	}
	if e = renderPlugin(root, staged, opts.Owner, opts.Session, opts.WriteRoot, opts.NativeStop); e != nil {
		return v, live, e
	}
	var plan []lifecycle.Change
	for _, dir := range []string{source, actual} {
		changes, e := upgradePlan(dir, staged, names)
		if e != nil {
			return v, live, e
		}
		plan = append(plan, changes...)
	}
	if e = plugin(ctx, "disable", pluginName); e != nil {
		return v, live, e
	}
	enable := func() error {
		recovery, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return plugin(recovery, "enable", pluginName)
	}
	// If staging fails before the health callback, still restore enablement.
	e = lifecycle.Apply(plan, func() error {
		if e := lifecycle.SameFiles(actual, staged, fullBundle); e != nil {
			return e
		}
		return enable()
	}, nil)
	if e != nil {
		return v, live, errors.Join(e, enable())
	}
	return release.AGY, active(), nil
}
