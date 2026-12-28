//go:build darwin && cgo

package codex

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"tapit/internal/agents"
)

// All launch service operations stay in memory, including conflict checks.
func TestDockEnvironmentBoundary(t *testing.T) {
	env := map[string]string{}
	writes := 0
	d := dock{url: "ws+unix://localhost/tmp/synthetic.sock:/rpc"}
	d.control = func(args ...string) (string, error) {
		if len(args) < 2 || (args[1] != variable && args[1] != localFlag) {
			t.Fatalf("unexpected launch variable %v", args)
		}
		switch args[0] {
		case "getenv":
			return env[args[1]], nil
		case "setenv":
			if !slices.Equal(args, []string{"setenv", variable, d.url}) {
				t.Fatalf("unexpected publish %v", args)
			}
			env[variable] = args[2]
		case "unsetenv":
			if args[1] != variable || env[variable] != d.url {
				t.Fatal("withdrew another endpoint")
			}
			delete(env, variable)
		default:
			t.Fatal("unexpected launch service command")
		}
		writes++
		return "", nil
	}
	env[localFlag] = "1"
	if !errors.Is(d.publish(), errConflict) || writes != 0 {
		t.Fatal("ignored other daemon")
	}
	delete(env, localFlag)
	env[variable] = "another"
	if !errors.Is(d.publish(), errConflict) || d.withdraw() != nil || writes != 0 {
		t.Fatal("changed other registration")
	}
	delete(env, variable)
	if d.publish() != nil || d.publish() != nil || writes != 1 || env[variable] != d.url {
		t.Fatal("expected exactly one publication")
	}
	if d.withdraw() != nil || d.withdraw() != nil || writes != 2 || len(env) != 0 {
		t.Fatal("expected exactly one withdrawal")
	}
}

func TestAppServerOnlyInheritsLocalLaunchValues(t *testing.T) {
	t.Setenv(variable, "another")
	t.Setenv("HTTP_PROXY", "http://ambient.invalid")
	p := dockPlan{settings: settings{Socket: DefaultSocket(t.TempDir())}, Env: agents.LaunchEnv{"TZ": "Asia/Shanghai"}}
	cmd := p.serverCommand(t.TempDir())
	if !slices.Equal(cmd.Args, []string{bundle + "/Resources/codex-cli/bin/codex", "app-server", "--listen", "unix://" + p.Socket}) {
		t.Fatal("unexpected App Server arguments")
	}
	if !slices.Contains(cmd.Env, "TZ=Asia/Shanghai") {
		t.Fatal("lost explicit launch value")
	}
	for _, str := range cmd.Env {
		if strings.HasPrefix(str, variable+"=") || strings.HasPrefix(str, "HTTP_PROXY=") {
			t.Fatal("ambient GUI or proxy setting inherited")
		}
	}
}

func TestLaunchReplyHandoff(t *testing.T) {
	for _, mode := range []string{"-fno-objc-arc", "-fobjc-arc"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			dir := t.TempDir()
			env := []string{"HOME=" + dir, "TMPDIR=" + dir + "/", "PATH=/usr/bin:/bin"}
			exe := filepath.Join(dir, "handoff")
			build := exec.CommandContext(ctx, "/usr/bin/clang", "-fblocks", mode, "-Wall", "-Werror",
				"-framework", "Foundation", "testdata/native_reply.m", "-o", exe)
			build.Env = env
			if data, err := build.CombinedOutput(); err != nil {
				t.Fatalf("compile fixture: %v %s", err, data)
			}
			cmd := exec.CommandContext(ctx, exe)
			cmd.Env = env
			if data, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("run fixture: %v %s", err, data)
			}
		})
	}
}
