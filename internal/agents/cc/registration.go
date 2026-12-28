package cc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func (a *Adapter) plugin(ctx context.Context, p project, userScope bool, args ...string) error {
	scope := "local"
	if userScope {
		scope = "user"
		// Keep the official plugin manager away from any project-specific
		// configuration when operating on an explicit user-level installation.
		p.Path = a.root()
		p.ID = "" // This is only the plugin manager working directory.
	}
	if p.checkDir(a.Home) != nil || !marketName.MatchString(p.Market) {
		return errInactive
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	cli, err := exec.LookPath("claude")
	if err != nil {
		return errors.New("Claude Code CLI not found")
	}
	launcher := cli
	cli, err = filepath.EvalSymlinks(launcher)
	if err != nil {
		return err
	}
	scratch, err := os.MkdirTemp(a.root(), "registration-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	dir, err := filepath.EvalSymlinks(scratch)
	if err != nil {
		return err
	}
	source, err := filepath.EvalSymlinks(filepath.Join(a.root(), p.Market))
	if err != nil {
		return err
	}
	cfg := filepath.Join(home, ".claude")
	local := filepath.Join(p.Path, ".claude")
	if userScope {
		local = cfg
	}
	base := filepath.Join(cfg, "plugins")
	// The manager owns the registry and edits settings itself. It also
	// writes startup state below CLAUDE_CONFIG_DIR. Never point that
	// directory at the user's account or copy their configuration.
	isolated, err := pluginWorkspace(dir, cfg, userScope)
	if err != nil {
		return err
	}
	policy, err := registrationPolicy(base, local)
	if err != nil {
		return err
	}
	if userScope {
		// Only the sandboxed native manager can update this settings file.
		// Tapit itself never opens it. All account/keychain access stays denied.
		policy = strings.ReplaceAll(policy, "settings[.]local[.]json", "settings[.]json")
	}
	params := map[string]string{"CLI": cli, "TMP": dir, "SOURCE": source, "PROJECT": p.Path, "USER": home,
		"CONFIG": cfg, "PLUGINS": base, "LOCAL": local, "CACHE": filepath.Join(base, "cache"),
		"MARKETS": filepath.Join(base, "marketplaces"), "DATA": filepath.Join(base, "data"),
		"OWN_CACHE": filepath.Join(base, "cache", p.Market), "OWN_MARKET": filepath.Join(base, "marketplaces", p.Market),
		"OWN_DATA": filepath.Join(base, "data", "tapit-cc-"+p.Market)}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	search := cliToolPath(home, cli)
	c, err := pluginCommand(ctx, launcher, scope, args, search, policy, params)
	if err != nil {
		return err
	}
	c.Dir = p.Path
	c.Env = append(c.Env, "HOME="+dir, "TMPDIR="+dir+"/", "USER=tapit", "SHELL=/bin/sh",
		"LANG=en_US.UTF-8", "CLAUDE_CONFIG_DIR="+isolated, "CLAUDE_CODE_PLUGIN_CACHE_DIR="+base, "CLAUDE_CODE_TMPDIR="+dir, "DISABLE_AUTOUPDATER=1",
		"DISABLE_TELEMETRY=1", "DISABLE_ERROR_REPORTING=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1")
	var diag registrationDiagnostic
	c.Stdout, c.Stderr = &diag, &diag
	if err := c.Run(); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return fmt.Errorf("isolated claude plugin %s (%s) failed%s: %w", strings.Join(args[:len(args)-1], " "), scope, diag.hint(), err)
	}
	if userScope {
		// Never report success if a different manager replaced the private
		// link instead of updating the intended user-level file.
		if target, e := os.Readlink(filepath.Join(isolated, "settings.json")); e != nil || target != filepath.Join(cfg, "settings.json") {
			return errors.New("Claude plugin manager did not preserve the user settings destination")
		}
	}
	return nil
}

func pluginWorkspace(dir, cfg string, userScope bool) (string, error) {
	isolated := filepath.Join(dir, "config")
	if err := os.Mkdir(isolated, 0700); err != nil {
		return "", err
	}
	// On a clean installation the plugin registry may not exist yet.
	// Allow only this directory to be created, not arbitrary files in cfg.
	for _, path := range []string{cfg, filepath.Join(cfg, "plugins")} {
		st, err := os.Lstat(path)
		if os.IsNotExist(err) {
			if err = os.Mkdir(path, 0700); err != nil && !os.IsExist(err) {
				return "", err
			}
			st, err = os.Lstat(path)
		}
		if err != nil || !st.IsDir() {
			return "", errors.New("Claude plugin directory unavailable")
		}
	}
	if userScope {
		target := filepath.Join(cfg, "settings.json")
		if st, err := os.Lstat(target); err == nil && !st.Mode().IsRegular() || err != nil && !os.IsNotExist(err) {
			return "", errors.New("Claude user settings are not a regular file")
		}
		if err := os.Symlink(target, filepath.Join(isolated, "settings.json")); err != nil {
			return "", err
		}
	}
	return isolated, nil
}

// Never surface arbitrary manager output. It can include values from settings.
type registrationDiagnostic struct{ permissions, settings, registry, syntax bool }

func (d *registrationDiagnostic) Write(p []byte) (int, error) {
	d.permissions = d.permissions || bytes.Contains(p, []byte("EPERM")) || bytes.Contains(p, []byte("EACCES"))
	d.settings = d.settings || bytes.Contains(p, []byte("settings.json")) || bytes.Contains(p, []byte("settings.local.json"))
	d.registry = d.registry || bytes.Contains(p, []byte("installed_plugins")) || bytes.Contains(p, []byte("known_marketplaces"))
	d.syntax = d.syntax || bytes.Contains(p, []byte("Invalid JSON"))
	return len(p), nil
}
func (d registrationDiagnostic) hint() string {
	switch {
	case d.syntax && d.settings:
		return " (invalid settings JSON)"
	case d.permissions && d.settings:
		return " (settings permission denied)"
	case d.permissions && d.registry:
		return " (registry permission denied)"
	case d.permissions:
		return " (permission denied)"
	}
	return ""
}
