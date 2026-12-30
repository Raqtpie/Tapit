//go:build darwin && cgo

package codex

import (
	"path/filepath"
	"strings"
)

func bridgeConfig(value string) bool {
	name, _, ok := strings.Cut(value, "=")
	return ok && name != "" && !strings.HasPrefix(name, "-")
}

// Desktop may put global config overrides before the subcommand. Never scan
// the entire command for an "app-server" token (it could be a prompt).
func bridgeCommand(args []string) int {
	for i := 0; i < len(args); i++ {
		if args[i] == "app-server" {
			return i
		}
		key, value, inline := strings.Cut(args[i], "=")
		if key != "-c" && key != "--config" {
			return -1
		}
		if !inline {
			i++
			if i == len(args) {
				return -1
			}
			value = args[i]
		}
		if !bridgeConfig(value) {
			return -1
		}
	}
	return -1
}

type bridgeMode uint8

const (
	bridgePass bridgeMode = iota
	bridgeShare
	bridgeUnknownFlag
)

// Change only the transport of a normal interactive app-server invocation.
// Leave login, schema generation, startup config, proxy and other commands
// entirely with the bundled CLI. Never print any incoming argument.
func bridgeArgs(args []string, sock string) ([]string, bridgeMode) {
	verb := bridgeCommand(args)
	if verb < 0 || !filepath.IsAbs(sock) {
		return nil, bridgePass
	}
	out := append([]string(nil), args[:verb+1]...)
	seen := false
	for i := verb + 1; i < len(args); i++ {
		arg := args[i]
		key, value, inline := strings.Cut(arg, "=")
		switch key {
		case "--listen", "--stdio":
			if seen {
				return nil, bridgePass
			}
			seen = true
			if key == "--listen" {
				if !inline {
					i++
					if i >= len(args) {
						return nil, bridgePass
					}
					value = args[i]
				}
				if value != "stdio://" {
					return nil, bridgePass
				}
			} else if inline {
				return nil, bridgePass
			}
		case "--plugin-mcp-launch-cwd", "--mcp-launch-cwd":
			// These optional Desktop flags each have exactly three operands.
			// Preserve only what Desktop supplied, including repeated flags.
			if inline || i+3 >= len(args) || !filepath.IsAbs(args[i+3]) {
				return nil, bridgePass
			}
			for _, field := range args[i+1 : i+4] {
				if field == "" || strings.HasPrefix(field, "-") {
					return nil, bridgePass
				}
			}
			out = append(out, args[i:i+4]...)
			i += 3
		case "-c", "--config", "--enable", "--disable", "--log-dir", "--forced-login-method", "--startup-client-info", "--cloud-skills-snapshot", "--code-mode-host":
			out = append(out, arg)
			if !inline {
				i++
				if i >= len(args) {
					return nil, bridgePass
				}
				value = args[i]
				out = append(out, value)
			}
			if value == "" || strings.HasPrefix(value, "-") || ((key == "-c" || key == "--config") && !bridgeConfig(value)) {
				return nil, bridgePass
			}
		case "--analytics-default-enabled", "--strict-config":
			if inline {
				return nil, bridgePass
			}
			out = append(out, arg)
		case "--help", "-h", "--version", "-V", "--print-startup-config", "--startup-oauth", "--startup-sign-out":
			return nil, bridgePass
		default:
			if len(key) > 1 && strings.HasPrefix(key, "-") && key != "--" {
				return nil, bridgeUnknownFlag
			}
			return nil, bridgePass
		}
	}
	return append(out, "--listen", "unix://"+sock), bridgeShare
}
