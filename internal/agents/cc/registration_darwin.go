package cc

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func pluginCommand(ctx context.Context, launcher, scope string, args []string, search, policy string, params map[string]string) (*exec.Cmd, error) {
	cli := params["CLI"]
	execPath := cli
	var env []string
	// npm uses an env shebang. Expose the chosen runtime and the installed
	// package itself, never a recursive grant on the user's tools directory.
	if pkg := claudePackage(cli); pkg != "" {
		params["PACKAGE"] = pkg
		policy += "(allow file-read* (subpath (param \"PACKAGE\")))\n"
		for _, dir := range filepath.SplitList(search) {
			if !filepath.IsAbs(dir) {
				continue
			}
			path := filepath.Join(dir, "node")
			if st, e := os.Stat(path); e == nil && st.Mode().IsRegular() && st.Mode()&0111 != 0 {
				real, e := filepath.EvalSymlinks(path)
				if e != nil {
					return nil, e
				}
				params["NODE"] = real
				policy += "(allow file-read* (literal (param \"NODE\")))\n"
				search = filepath.Dir(real) + string(os.PathListSeparator) + search
				break
			}
		}
	}
	// A Volta shim selects the tool from argv[0]. Keep the original
	// invocation name, with a private HOME and read-only toolchain roots.
	if filepath.Base(cli) == "volta-shim" && filepath.Base(launcher) == "claude" {
		execPath = launcher
		volta := filepath.Dir(filepath.Dir(launcher))
		params["VOLTA_IMAGE"] = filepath.Join(volta, "tools", "image")
		params["VOLTA_USER"] = filepath.Join(volta, "tools", "user")
		params["VOLTA_MANIFEST"] = filepath.Join(volta, "tools", "inventory")
		params["VOLTA_CLI"] = launcher
		policy += "(allow file-read* (literal (param \"VOLTA_CLI\")) (subpath (param \"VOLTA_IMAGE\")) (subpath (param \"VOLTA_USER\")) (subpath (param \"VOLTA_MANIFEST\")))\n"
		env = append(env, "VOLTA_HOME="+volta)
	}
	// Claude checks every parent of a local marketplace for network mounts.
	for _, root := range []string{params["SOURCE"], params["PROJECT"], params["PLUGINS"], cli} {
		for parent := filepath.Dir(root); parent != filepath.Dir(parent); parent = filepath.Dir(parent) {
			key := fmt.Sprintf("PARENT%d", len(params))
			params[key] = parent
			policy += fmt.Sprintf("(allow file-read-metadata (literal (param %q)))\n", key)
		}
	}
	var cmd []string
	for k, v := range params {
		cmd = append(cmd, "-D", k+"="+v)
	}
	cmd = append(cmd, "-p", policy, execPath, "plugin")
	cmd = append(cmd, args...)
	cmd = append(cmd, "--scope", scope)
	c := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", cmd...)
	c.Env = append(env, "PATH="+search)
	return c, nil
}
func claudePackage(cli string) string {
	for dir := filepath.Dir(cli); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if strings.HasSuffix(dir, "/node_modules/@anthropic-ai/claude-code") {
			return dir
		}
	}
	return ""
}
