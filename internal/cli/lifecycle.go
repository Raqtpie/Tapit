package cli

import (
	"context"
	"debug/buildinfo"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"tapit/internal/agents"
	"tapit/internal/agents/agy"
	"tapit/internal/agents/cc"
	"tapit/internal/agents/codex"
	"tapit/internal/config"
	"tapit/internal/daemon"
	"tapit/internal/lifecycle"
	"tapit/internal/platform"
	"tapit/internal/release"
)

func (o *options) lifecycle(op string) *cobra.Command {
	var dir, src, hash string
	var disconnect, skipWorker, skipDaemon bool
	desc := map[string]string{"install": "Install this CLI in a user bin directory (no shell edits)", "upgrade": "Update the CLI and login service and stage the Codex login helper", "uninstall": "Remove the managed CLI and login service, retaining Tapit data"}
	cmd := simple(op, desc[op], func(ctx context.Context) error {
		home, err := config.Home(o.root)
		if err != nil {
			return err
		}
		if op == "upgrade" && (src != "" || hash != "") {
			base, e := lifecycle.Resolve(home, dir, o.version, false)
			if e != nil {
				return e
			}
			return lifecycle.VerifiedSource(ctx, src, hash, func(ctx context.Context, path string) error {
				info, e := buildinfo.ReadFile(path)
				if e != nil || info.Path != "tapit/cmd/tapit" {
					return errors.New("expected a local Tapit CLI release")
				}
				args := []string{"--home", home, "upgrade", "--bin-dir", base.Dir}
				if skipWorker {
					args = append(args, "--skip-codex-worker")
				}
				if skipDaemon {
					args = append(args, "--skip-daemon")
				}
				if o.json {
					args = append(args, "--json")
				}
				// Let the child handle interruption and its rollback rather than
				// forcibly killing it between file replacements.
				if err := ctx.Err(); err != nil {
					return err
				}
				sub := exec.Command(path, args...)
				for _, name := range []string{"HOME", "USER", "LOGNAME", "PATH", "TMPDIR", "TEMP", "TMP", "LANG", "SystemRoot", "USERPROFILE", "LOCALAPPDATA"} {
					if value, ok := os.LookupEnv(name); ok {
						sub.Env = append(sub.Env, name+"="+value)
					}
				}
				sub.Stdout = o.out
				sub.Stderr = o.stderr
				return sub.Run()
			})
		}
		i, err := lifecycle.Resolve(home, dir, o.version, op == "install")
		if err != nil {
			return err
		}
		unlock, err := lifecycle.Lock(i.Dir)
		if err != nil {
			return err
		}
		defer unlock()
		// Recheck the receipt after taking the lock, including for a no-op.
		i, err = lifecycle.Resolve(home, i.Dir, o.version, op == "install")
		if err != nil {
			return err
		}
		updates := []string{}
		result := map[string]any{"action": op, "path": i.Path, "version": i.Version}
		if i.Existing != nil {
			result["previous"] = i.Existing.Version
		}
		if op != "install" && filepath.Clean(home) != i.Dir {
			if _, e := os.Stat(home); e == nil {
				releaseLock, e := lifecycle.Lock(home)
				if e != nil {
					return e
				}
				defer releaseLock()
			} else if !os.IsNotExist(e) {
				return e
			}
		}
		switch op {
		case "install":
			if i.Existing != nil && i.Existing.Hash != i.Hash {
				return errors.New("Tapit already installed; run upgrade with the new binary")
			}
			if i.Existing == nil {
				if err = i.Update(nil, nil, nil); err != nil {
					return err
				}
				updates = append(updates, "cli")
			}
		case "upgrade":
			updates, err = updateManaged(ctx, i, skipWorker, skipDaemon)
		case "uninstall":
			err = removeManaged(ctx, i, disconnect)
			result["data_retained"] = true
			result["version"] = i.Existing.Version
			updates = append(updates, "cli")
		}
		if err != nil {
			return err
		}
		result["changed"] = updates
		summary := strings.Join(updates, ", ")
		if len(updates) == 0 {
			summary = "already current"
		}
		if op == "uninstall" {
			summary = "local pairing and data retained"
		}
		hint := ""
		if op == "upgrade" && !skipWorker {
			if phase := codex.HandoffStatus(home, i.Hash); phase == "restart-required" {
				result["codex_handoff"] = phase
				hint = "\n" + codexRestartHint
			}
		}
		return o.emit(result, "Tapit %s · %s · %s\n%s%s", result["version"], op, summary, i.Path, hint)
	})
	cmd.Flags().StringVar(&dir, "bin-dir", "", "managed CLI directory (default ~/.local/bin)")
	if op == "upgrade" {
		cmd.Long = "Update the managed CLI and login service from a local build. For managed Codex, this also stages the login helper without restarting Desktop. Run tapit plugins upgrade codex to check the staged build. " + codexUpgradeHelp
		cmd.Flags().BoolVar(&skipWorker, "skip-codex-worker", false, "leave the Codex login helper untouched")
		cmd.Flags().BoolVar(&skipDaemon, "skip-daemon", false, "leave the shared device daemon and its installed files untouched")
		cmd.Flags().StringVar(&src, "from", "", "local Tapit release binary (requires --sha256)")
		cmd.Flags().StringVar(&hash, "sha256", "", "trusted release SHA-256 for --from")
	}
	if op == "uninstall" {
		cmd.Flags().BoolVar(&disconnect, "disconnect", false, "disconnect all registered agents before removal (fully quit managed Codex Desktop first)")
	}
	return cmd
}

func exists(path string) bool { _, e := os.Lstat(path); return !os.IsNotExist(e) }

func busyCheck(ctx context.Context, home string) error {
	root := filepath.Join(home, "agy")
	if exists(filepath.Join(root, "enabled")) && exists(filepath.Join(root, "bridge.sock")) {
		probe, cancel := context.WithTimeout(ctx, 2*time.Second)
		client, e := (&agy.Adapter{Home: home}).Open(probe)
		cancel()
		if e == nil {
			defer client.Close()
			if client.(*agy.Client).HookPending {
				return errors.New("finish pending AGY approvals before maintenance")
			}
		}
	}
	if exists(config.Path(home)) {
		cfg, e := config.Load(home)
		if e != nil {
			return e
		}
		if _, busy, ok := daemon.Probe(ctx, home, cfg.Daemon.Listen); ok && busy {
			return errors.New("finish Claude Code work or approval before maintenance")
		}
	}
	return nil
}

func managedChange(i *lifecycle.Install, path string) (lifecycle.Change, bool, error) {
	f, err := os.Lstat(filepath.Dir(path))
	if err != nil || !f.IsDir() || f.Mode().Perm()&0077 != 0 {
		return lifecycle.Change{}, false, lifecycle.ErrForeign
	}
	if err = lifecycle.Regular(path); err != nil {
		return lifecycle.Change{}, false, err
	}
	info, err := buildinfo.ReadFile(path)
	if err != nil || info.Path != "tapit/cmd/tapit" {
		return lifecycle.Change{}, false, lifecycle.ErrForeign
	}
	return i.CopyChange(path)
}

func updateManaged(ctx context.Context, i *lifecycle.Install, skipWorker, skipDaemon bool) ([]string, error) {
	changed := []string{}
	if err := release.CheckUpgrade(i.Existing.Version, i.Version); err != nil {
		return nil, err
	}
	if i.Existing.Hash != i.Hash {
		changed = append(changed, "cli")
	}
	var changes []lifecycle.Change
	var verify, rollback func() error
	var managed, workerChanged bool
	if !skipWorker && exists(filepath.Join(i.Home, "codex.json")) {
		path, active, e := codex.Worker(ctx, i.Home, false)
		if e != nil {
			return nil, e
		}
		if path != "" {
			c, diff, e := managedChange(i, path)
			if e != nil {
				return nil, e
			}
			managed, workerChanged = true, diff
			if active != "offline" {
				if e = release.CheckUpgrade(active, i.Version); e != nil {
					return nil, e
				}
			}
			if diff {
				changes = append(changes, c)
			}
		}
	}
	if !skipDaemon {
		status := platform.DaemonStatus(ctx, i.Home)
		if status == "loaded" || status == "unloaded" {
			c, diff, e := managedChange(i, filepath.Join(i.Home, "daemon-service", "tapit"))
			if e != nil {
				return nil, e
			}
			if diff {
				cfg, e := config.Load(i.Home)
				if e != nil {
					return nil, e
				}
				addr := cfg.Daemon.Listen
				if status == "loaded" {
					current, _, ok := daemon.Probe(ctx, i.Home, addr)
					if !ok {
						return nil, errors.New("managed daemon unavailable; repair the service before upgrade")
					}
					if current != "" {
						if e := release.CheckUpgrade(current, i.Version); e != nil {
							return nil, e
						}
					}
					verify = func() error {
						if e := platform.NewServiceManager().Restart(ctx, i.Home, addr); e != nil {
							return e
						}
						if v, _, ok := daemon.Probe(ctx, i.Home, addr); !ok || v != i.Version {
							return errors.New("new daemon failed version or profile check")
						}
						return nil
					}
					rollback = func() error {
						recovery, cancel := context.WithTimeout(context.Background(), 55*time.Second)
						defer cancel()
						return platform.NewServiceManager().Restart(recovery, i.Home, addr)
					}
				}
				changes = append(changes, c)
				changed = append(changed, "daemon")
			}
		} else if exists(filepath.Join(i.Home, "daemon-service")) {
			return nil, lifecycle.ErrForeign
		}
		if len(changes) > 0 {
			if e := busyCheck(ctx, i.Home); e != nil {
				return nil, e
			}
		}
	}
	if err := i.Update(changes, verify, rollback); err != nil {
		return nil, err
	}
	if managed {
		state, err := codex.StageWorker(i.Home, i.Hash, workerChanged)
		if err != nil {
			return nil, err
		}
		if workerChanged {
			name := "codex"
			if state != "" {
				name += " (" + state + ")"
			}
			changed = append(changed, name)
		}
	}
	return changed, nil
}

func removeManaged(ctx context.Context, i *lifecycle.Install, disconnect bool) error {
	var current []agents.Adapter
	for _, v := range []struct {
		path string
		a    agents.Adapter
	}{
		{"codex.json", &codex.Adapter{Home: i.Home}},
		{"agy", &agy.Adapter{Home: i.Home}},
		{"cc", &cc.Adapter{Home: i.Home}},
	} {
		if exists(filepath.Join(i.Home, v.path)) {
			current = append(current, v.a)
		}
	}
	if len(current) > 0 && !disconnect {
		return errors.New("agents still connected; disconnect individually or run tapit uninstall --disconnect when idle")
	}
	status := platform.DaemonStatus(ctx, i.Home)
	if status == "different-profile" && exists(filepath.Join(i.Home, "daemon-service")) {
		return lifecycle.ErrForeign
	}
	if e := busyCheck(ctx, i.Home); e != nil {
		return e
	}
	// Verify all registrations before disconnecting the first one. A CC
	// removal journal may be partially complete after an interrupted uninstall.
	for _, a := range current {
		switch x := a.(type) {
		case *agy.Adapter:
			if _, _, e := x.Plugin(ctx, false); e != nil {
				return e
			}
		case *cc.Adapter:
			if exists(filepath.Join(i.Home, "cc", "enabled")) {
				if _, _, e := x.Plugin(ctx, false); e != nil {
					return e
				}
			}
		}
	}
	for _, a := range current {
		if e := a.Uninstall(ctx); e != nil {
			return fmt.Errorf("disconnect %s: %w", a.Name(), e)
		}
	}
	if status == "loaded" || status == "unloaded" {
		if e := platform.NewServiceManager().Uninstall(ctx, i.Home); e != nil {
			return e
		}
	}
	return i.Remove()
}
