package cc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"tapit/internal/lifecycle"
	"tapit/internal/release"
)

const pluginManifest = ".claude-plugin/plugin.json"

// Only Desktop registrations have a persistent plugin cache. Verify the
// installed layout before upgrading and the new layout after native update.
func pluginFiles() []string {
	return append([]string{pluginManifest, "hooks/hooks.json", "hooks/register.js", "types/index.d.ts"}, turnSkillFiles()...)
}

// A user-level registration itself is not a project. Report the same
// verified directories the daemon can restore, even if Desktop is closed.
func installedProjectCount(cfg settings) int {
	if !discoveryEnabled(cfg) {
		return len(cfg.Projects)
	}
	b := &bridge{cfg: cfg}
	b.restoreDesktopProjects()
	return len(b.discovered.projects(cfg))
}

func (a *Adapter) Plugin(ctx context.Context, upgrade bool) (string, int, error) {
	if _, e := os.Lstat(a.root()); os.IsNotExist(e) {
		return "", 0, nil
	}
	for _, name := range []string{"enabled", "install.json"} {
		if _, err := lifecycle.File(a.root(), name); err != nil {
			return "", 0, err
		}
	}
	enabled, err := lifecycle.Digest(filepath.Join(a.root(), "enabled"))
	if err != nil {
		return "", 0, err
	}
	if journal, e := lifecycle.Digest(filepath.Join(a.root(), "install.json")); e != nil || enabled != journal {
		return "", 0, lifecycle.ErrForeign
	}
	cfg, e := a.readConfig("enabled")
	if e != nil {
		return "", 0, e
	}
	dir, e := os.UserHomeDir()
	if e != nil {
		return "", 0, e
	}
	var versions []string
	type target struct {
		p          project
		src, cache string
	}
	var targets []target
	for _, reg := range cfg.installations() {
		p := *reg
		if !p.Registered || !p.Installed {
			return "", 0, lifecycle.ErrForeign
		}
		src := filepath.Join(a.root(), p.Market)
		mod := filepath.Join(src, "tapit-cc")
		if _, e = lifecycle.File(src, ".claude-plugin/marketplace.json"); e != nil {
			return "", 0, e
		}
		v, e := lifecycle.PluginVersion(mod, pluginManifest, "tapit-cc")
		if e != nil {
			return "", 0, e
		}
		cache := filepath.Join(dir, ".claude", "plugins", "cache", p.Market, "tapit-cc")
		if e = lifecycle.SameFiles(mod, filepath.Join(cache, v), pluginFiles()); e != nil {
			return "", 0, e
		}
		if upgrade {
			if e = release.CheckUpgrade(v, release.CC); e != nil {
				return "", 0, e
			}
			if v != release.CC {
				targets = append(targets, target{p, src, cache})
			}
		}
		if !slices.Contains(versions, v) {
			versions = append(versions, v)
		}
	}
	for n, t := range targets {
		if e = a.replacePlugin(ctx, cfg, t.p, t.src, t.cache); e != nil {
			return "", 0, fmt.Errorf("CC project %d of %d, previous projects kept; retry to resume: %w", n+1, len(targets), e)
		}
	}
	if len(targets) > 0 {
		return release.CC, installedProjectCount(cfg), nil
	}
	return strings.Join(versions, ","), installedProjectCount(cfg), nil
}

func (a *Adapter) replacePlugin(ctx context.Context, cfg settings, p project, src, cache string) error {
	work, e := os.MkdirTemp(a.root(), ".upgrade-")
	if e != nil {
		return e
	}
	fresh, old := filepath.Join(work, "new"), filepath.Join(work, "old")
	retain := false
	defer func() {
		if !retain {
			_ = os.RemoveAll(work)
		}
	}()
	if e = stage(fresh, cfg, p); e != nil {
		return e
	}
	if e = os.Rename(src, old); e != nil {
		return e
	}
	if e = os.Rename(fresh, src); e != nil {
		back := os.Rename(old, src)
		retain = back != nil
		return errors.Join(e, back)
	}
	// Ask the native local project manager to refresh the installed copy. A
	// successful exit alone is not evidence that the cache actually changed.
	apply := func(ctx context.Context) error {
		return a.plugin(ctx, p, cfg.UserPlugin, "update", "tapit-cc@"+p.Market)
	}
	e = apply(ctx)
	if e == nil {
		e = lifecycle.SameFiles(filepath.Join(src, "tapit-cc"), filepath.Join(cache, release.CC), pluginFiles())
	}
	if e == nil {
		return nil
	}
	retain = true
	if move := os.Rename(src, fresh); move != nil {
		return errors.Join(e, move)
	}
	if move := os.Rename(old, src); move != nil {
		return errors.Join(e, move)
	}
	recovery, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	back := apply(recovery)
	retain = back != nil
	return errors.Join(e, back)
}
