//go:build !windows

package cc

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"tapit/internal/lifecycle"
	"tapit/internal/release"
)

func TestDesktopHookStage(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name                         string
		user, modes, launched, hooks bool
	}{
		{"project", false, false, false, false},
		{"project-modes", false, true, false, false},
		{"user", true, false, false, false},
		{"user-modes", true, true, false, true},
		{"inline-cli", false, false, true, false},
		{"inline-cli-with-flags", true, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			cfg := settings{Socket: "/tmp/Tapit 测试 ' $ &/cc/probe.sock", UserPlugin: tc.user, DesktopModes: tc.modes}
			if tc.launched {
				cfg.Launch = &launchSpec{Probe: true}
			}
			if err := stage(dir, cfg, project{Market: "tapit-cc-012345abcdef"}); err != nil {
				t.Fatal(err)
			}
			mod := filepath.Join(dir, "tapit-cc")
			manifestData, err := os.ReadFile(filepath.Join(mod, pluginManifest))
			if err != nil {
				t.Fatal(err)
			}
			var plugin struct{ Types string }
			if json.Unmarshal(manifestData, &plugin) != nil || plugin.Types != "./types/index.d.ts" {
				t.Fatal("missing Mod state contract")
			}
			types, err := os.ReadFile(filepath.Join(mod, plugin.Types))
			if err != nil || !bytes.Equal(types, stateContract) || !bytes.Contains(types, []byte("nativeReviewIDs")) {
				t.Fatal("invalid state declaration", err)
			}
			if tc.launched {
				if _, e := os.Lstat(filepath.Join(mod, "skills")); !os.IsNotExist(e) {
					t.Fatal("inline CLI received Desktop skills")
				}
			} else {
				for _, file := range turnSkillFiles() {
					if _, e := lifecycle.File(mod, file); e != nil {
						t.Fatal(e)
					}
				}
			}
			raw, err := os.ReadFile(filepath.Join(mod, "hooks", "hooks.json"))
			if err != nil {
				t.Fatal(err)
			}
			var manifest struct {
				Modules []string
				Hooks   map[string][]struct {
					Matcher string
					Hooks   []struct {
						Type, Command, OnFailure string
						Args                     []string
						Timeout                  int
					}
				}
			}
			d := json.NewDecoder(bytes.NewReader(raw))
			d.DisallowUnknownFields()
			if err := d.Decode(&manifest); err != nil || !slices.Equal(manifest.Modules, []string{"./register.js"}) {
				t.Fatal("unexpected Mod registration", err)
			}
			if !tc.hooks {
				if manifest.Hooks != nil {
					t.Fatal("unexpected plan hooks")
				}
				return
			}
			if len(manifest.Hooks) != 2 {
				t.Fatal("expected exactly two events")
			}
			for name, timeout := range map[string]int{"PreToolUse": 5, "PermissionRequest": 7215} {
				rules := manifest.Hooks[name]
				if len(rules) != 1 || rules[0].Matcher != "ExitPlanMode" || len(rules[0].Hooks) != 1 {
					t.Fatal("unexpected scope", name)
				}
				h := rules[0].Hooks[0]
				if h.Type != "command" || h.Command != exe || !slices.Equal(h.Args, []string{"cc-plan-hook", "--socket", cfg.Socket}) ||
					h.Timeout != timeout || h.OnFailure != "continue" {
					t.Fatal("unexpected hook command", name, h)
				}
			}
		})
	}
}

func TestDesktopHookLiteralPaths(t *testing.T) {
	const exe, socket = "/Applications/Tapit's 测试/tapit", "/tmp/private/cc/t.sock"
	if _, err := planCommands(exe, socket); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"tapit", "/dir/../tapit", "/bad\npath", "/invalid\xff", "/x/${CLAUDE_PLUGIN_ROOT}", "/x/${user_config.x}"} {
		if _, err := planCommands(bad, socket); err == nil {
			t.Fatal("accepted executable", bad)
		}
		if _, err := planCommands(exe, bad); err == nil {
			t.Fatal("accepted socket", bad)
		}
	}
}

func TestDesktopPluginCacheIntegrity(t *testing.T) {
	version := release.CC
	for _, changed := range []string{"hooks/hooks.json", "hooks/register.js", "skills/effort-high/SKILL.md", "types/index.d.ts"} {
		t.Run(changed, func(t *testing.T) {
			user := t.TempDir()
			t.Setenv("HOME", user)
			t.Setenv("PATH", "")
			a := &Adapter{Home: filepath.Join(user, "test-profile")}
			p := project{Market: "tapit-cc-012345abcdef", Registered: true, Installed: true}
			cfg := settings{Socket: filepath.Join(a.root(), "test.sock"), Registration: &p, DiscoverProjects: true, UserPlugin: true, DesktopModes: true}
			want := 0
			src := filepath.Join(a.root(), p.Market)
			mod := filepath.Join(src, "tapit-cc")
			if err := stage(src, cfg, p); err != nil {
				t.Fatal(err)
			}
			cache := filepath.Join(user, ".claude", "plugins", "cache", p.Market, "tapit-cc", version)
			if err := os.CopyFS(cache, os.DirFS(mod)); err != nil {
				t.Fatal(err)
			}
			for _, file := range []string{"enabled", "install.json"} {
				if err := save(filepath.Join(a.root(), file), cfg); err != nil {
					t.Fatal(err)
				}
			}
			if v, n, err := a.Plugin(t.Context(), false); err != nil || v != version || n != want {
				t.Fatal("unrecognized Desktop layout", v, n, err)
			}
			if err := os.WriteFile(filepath.Join(cache, changed), []byte("modified"), 0600); err != nil {
				t.Fatal(err)
			}
			if _, _, err := a.Plugin(t.Context(), true); !errors.Is(err, lifecycle.ErrForeign) {
				t.Fatal("did not reject changed cache before native update", err)
			}
		})
	}
}
