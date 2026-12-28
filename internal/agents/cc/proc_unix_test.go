//go:build darwin || linux

package cc

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestCLIToolPath(t *testing.T) {
	home := t.TempDir()
	dev := filepath.Join(home, "tool chain", "bin")
	t.Setenv("PATH", strings.Join([]string{"", ".", "relative/tools", dev, dev, "/usr/bin"}, ":"))
	t.Setenv("TAPIT_TEST_UNRELATED", "synthetic")
	shim := filepath.Join(home, ".volta/bin/volta-shim")
	if cmd := cliCommand(t.Context(), shim, "--print"); cmd.Path != shim || !slices.Equal(cmd.Args, []string{"claude", "--print"}) {
		t.Fatal("lost the Volta command name or the pinned executable")
	}
	for _, prefix := range []string{
		".nvm/versions/node/v22.0.0", ".local/share/fnm/node-versions/v22.0.0/installation", ".npm-global",
	} {
		t.Run(prefix, func(t *testing.T) {
			root := filepath.Join(home, prefix)
			bin := filepath.Join(root, "bin")
			script := filepath.Join(root, "lib/node_modules/@anthropic-ai/claude-code/cli.js")
			for _, dir := range []string{bin, filepath.Dir(script)} {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			// A local stand-in for npm's node shebang. No Node installation,
			// provider, shell profile or developer environment is required.
			if err := os.Symlink("/bin/sh", filepath.Join(bin, "node")); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(script, []byte("#!/usr/bin/env node\nprintf 'synthetic'\n"), 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.SplitList(cliToolPath(home, script))
			if !slices.Equal(path[:2], []string{bin, dev}) || !slices.Contains(path, "/opt/homebrew/bin") ||
				!slices.Contains(path, filepath.Join(home, ".volta/bin")) {
				t.Fatal("missing managed toolchain", path)
			}
			for i, dir := range path {
				if !filepath.IsAbs(dir) || slices.Contains(path[:i], dir) {
					t.Fatal("relative, empty or duplicate lookup directory", path)
				}
			}
			cmd := cliCommand(t.Context(), script)
			cmd.Dir, cmd.Env = home, cliEnvironment(home, script)
			for _, item := range cmd.Env {
				key, _, _ := strings.Cut(item, "=")
				switch key {
				case "HOME", "PATH", "TMPDIR", "LANG", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "DISABLE_AUTOUPDATER":
				default:
					t.Fatal("unexpected inherited environment variable", key)
				}
			}
			if out, err := cmd.Output(); err != nil || string(out) != "synthetic" {
				t.Fatal("worker did not resolve the matching interpreter", err)
			}
		})
	}
}

func TestCLIProcessGroupLifecycle(t *testing.T) {
	for _, cause := range []string{"cancel", "leader-exited"} {
		t.Run(cause, func(t *testing.T) {
			home := t.TempDir()
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			reader, writer, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			defer writer.Close()
			// The descendant holds the pipe even if its leader exits. EOF
			// therefore checks process cleanup independently of Cmd.Wait.
			script := "/bin/sleep 12 & printf '%s\\n' \"$!\""
			if cause == "cancel" {
				script += "; wait"
			}
			cmd := exec.CommandContext(ctx, "/bin/sh", "-c", script)
			cmd.Dir, cmd.Env, cmd.Stdout = home, []string{"HOME=" + home, "PATH=/bin:/usr/bin"}, writer
			stop, err := startCLIProcess(cmd)
			if err != nil {
				t.Fatal(err)
			}
			defer stop()
			_ = writer.Close()
			if err := reader.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
				t.Fatal(err)
			}
			pipe := bufio.NewReader(reader)
			line, err := pipe.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			child, err := strconv.Atoi(strings.TrimSpace(line))
			if err != nil || child <= 0 {
				t.Fatal("no child process")
			}
			if cause == "cancel" {
				group, err := syscall.Getpgid(child)
				if err != nil || group != cmd.Process.Pid || group == syscall.Getpgrp() {
					t.Fatal("descendant not in the owned group", err)
				}
				cancel()
			}
			if err := cmd.Wait(); (err != nil) != (cause == "cancel") {
				t.Fatal("unexpected worker exit", err)
			}
			stop()
			if _, err := pipe.ReadByte(); !errors.Is(err, io.EOF) {
				t.Fatal("descendant still holds the pipe", err)
			}
		})
	}
}
