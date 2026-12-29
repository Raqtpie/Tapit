//go:build darwin && cgo

package codex

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// All launch service operations stay in memory, including conflict checks.
func TestDockEnvironmentBoundary(t *testing.T) {
	env := map[string]string{}
	writes := 0
	d := dock{dir: t.TempDir(), url: "ws+unix://localhost/tmp/synthetic.sock:/rpc"}
	d.control = func(args ...string) (string, error) {
		if len(args) < 2 || (args[1] != variable && args[1] != localFlag && args[1] != cliVariable) {
			t.Fatalf("unexpected launch variable %v", args)
		}
		switch args[0] {
		case "getenv":
			return env[args[1]], nil
		case "setenv":
			if !slices.Equal(args, []string{"setenv", cliVariable, d.file("codex")}) {
				t.Fatalf("unexpected publish %v", args)
			}
			env[cliVariable] = args[2]
		case "unsetenv":
			if args[1] != cliVariable || env[cliVariable] != d.file("codex") {
				t.Fatal("withdrew another endpoint")
			}
			delete(env, cliVariable)
		default:
			t.Fatal("unexpected launch service command")
		}
		writes++
		return "", nil
	}
	env[localFlag] = "1"
	if !errors.Is(d.publishBridge(), errConflict) || writes != 0 {
		t.Fatal("ignored other daemon")
	}
	delete(env, localFlag)
	env[variable] = "another"
	if !errors.Is(d.publishBridge(), errConflict) || d.unpublishBridge() != nil || writes != 0 {
		t.Fatal("changed other registration")
	}
	delete(env, variable)
	env[cliVariable] = "/tmp/foreign"
	if !errors.Is(d.publishBridge(), errConflict) || d.unpublishBridge() != nil || writes != 0 {
		t.Fatal("foreign CLI overwritten")
	}
	delete(env, cliVariable)
	if d.publishBridge() != nil || d.publishBridge() != nil || writes != 1 || env[cliVariable] != d.file("codex") {
		t.Fatal("expected exactly one publication")
	}
	if d.unpublishBridge() != nil || d.unpublishBridge() != nil || writes != 2 || len(env) != 0 {
		t.Fatal("expected exactly one withdrawal")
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
