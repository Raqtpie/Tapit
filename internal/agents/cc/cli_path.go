package cc

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func cliCommand(ctx context.Context, path string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path, args...)
	// Volta dispatches on argv[0]. Keep executing the same verified binary
	// after symlink resolution, but retain the original command name.
	switch filepath.Base(path) {
	case "volta-shim", "volta-shim.exe":
		cmd.Args[0] = "claude"
	}
	return cmd
}

func cliEnvironment(home, cli string) []string {
	return []string{"HOME=" + home, "PATH=" + cliToolPath(home, cli), "TMPDIR=" + os.TempDir(),
		"LANG=en_US.UTF-8", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1"}
}

// A daemon may have a different PATH from the shell that selected claude.
// Prefer its matching Node prefix when the executable is npm's resolved
// script. Do not import the parent's environment or run a shell profile.
func cliToolPath(home, cli string) string {
	var dirs []string
	seen := make(map[string]bool)
	add := func(dir string) {
		if !filepath.IsAbs(dir) || strings.ContainsAny(dir, "\x00\r\n"+string(os.PathListSeparator)) {
			return
		}
		dir = filepath.Clean(dir)
		if !seen[dir] {
			dirs = append(dirs, dir)
			seen[dir] = true
		}
	}
	if filepath.IsAbs(cli) {
		dir := filepath.Dir(cli)
		if filepath.Base(dir) == "bin" || filepath.Base(dir) == "shims" {
			add(dir)
		}
		for ; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
			if filepath.Base(dir) == "node_modules" && filepath.Base(filepath.Dir(dir)) == "lib" {
				add(filepath.Join(dir, "..", "..", "bin"))
				break
			}
		}
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		add(dir)
	}
	for _, dir := range []string{".local/bin", ".npm-global/bin", ".volta/bin", ".nvm/current/bin",
		".local/share/fnm/aliases/default/bin", "Library/Application Support/fnm/aliases/default/bin"} {
		add(filepath.Join(home, dir))
	}
	for _, dir := range []string{"/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin", "/usr/sbin", "/sbin"} {
		add(dir)
	}
	return strings.Join(dirs, string(os.PathListSeparator))
}
