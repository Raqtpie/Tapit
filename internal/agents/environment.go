package agents

import (
	"errors"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// LaunchEnv holds only explicitly supplied, non-secret settings for one
// managed agent. Never source a shell profile or inherit the CLI environment.
type LaunchEnv map[string]string

func ParseLaunchEnv(args []string) (LaunchEnv, error) {
	if len(args) == 0 {
		return nil, nil
	}
	env := make(LaunchEnv)
	for _, arg := range args {
		name, value, ok := strings.Cut(arg, "=")
		if !ok || name == "" || value == "" {
			return nil, errors.New("--env expects KEY=VALUE with a nonempty value")
		}
		if _, exists := env[name]; exists {
			return nil, errors.New("duplicate --env key")
		}
		env[name] = value
	}
	if err := env.Validate(); err != nil {
		return nil, err
	}
	return env, nil
}

// Validate is also called before using the saved plan at login. Keep
// diagnostics independent of the supplied strings, including parser errors.
func (env LaunchEnv) Validate() error {
	for name, value := range env {
		if value == "" || len(value) > 8192 || strings.IndexFunc(value, func(r rune) bool { return r < 0x20 || r > 0x7e }) >= 0 {
			return errors.New("invalid --env value")
		}
		switch name {
		case "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY":
			if !proxyEndpoint(value) {
				return errors.New("expected a proxy URL with a scheme and host, without credentials, path, query or fragment")
			}
		case "NO_PROXY":
			for item := range strings.SplitSeq(value, ",") {
				if !bypassRule(strings.TrimSpace(item)) {
					return errors.New("invalid NO_PROXY host, address or network list")
				}
			}
		case "TZ":
			if value == "Local" || strings.HasPrefix(value, "/") || strings.Contains(value, "..") || strings.ContainsAny(value, ":\\") {
				return errors.New("TZ expects UTC or an IANA time zone")
			}
			if _, err := time.LoadLocation(value); err != nil {
				return errors.New("TZ expects UTC or an IANA time zone")
			}
		default:
			return errors.New("--env allows only HTTP_PROXY, HTTPS_PROXY, ALL_PROXY, NO_PROXY and TZ")
		}
	}
	return nil
}

func proxyEndpoint(value string) bool {
	if strings.ContainsAny(value, "@?#%\\") {
		return false
	}
	u, err := url.Parse(value)
	if err != nil || u.User != nil || u.Host == "" || u.Opaque != "" || (u.Path != "" && u.Path != "/") {
		return false
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
		return validHostPort(u.Host)
	}
	return false
}

func bypassRule(item string) bool {
	if item == "*" {
		return true
	}
	if _, err := netip.ParsePrefix(item); err == nil {
		return true
	}
	if ip, err := netip.ParseAddr(item); err == nil {
		return ip.Zone() == ""
	}
	if strings.HasPrefix(item, "*.") {
		item = item[2:]
	} else {
		item = strings.TrimPrefix(item, ".")
	}
	return validHostPort(item)
}

var hostLabel = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

func validHostPort(s string) bool {
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		ip, err := netip.ParseAddr(s[1 : len(s)-1])
		return err == nil && ip.Is6() && ip.Zone() == ""
	}
	if strings.Contains(s, ":") {
		host, port, err := net.SplitHostPort(s)
		if err != nil {
			return false
		}
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return false
		}
		if strings.HasPrefix(s, "[") {
			ip, err := netip.ParseAddr(host)
			return err == nil && ip.Is6() && ip.Zone() == ""
		}
		s = host
	}
	name := strings.TrimSuffix(s, ".")
	if name == "" || len(name) > 253 {
		return false
	}
	for label := range strings.SplitSeq(name, ".") {
		if !hostLabel.MatchString(label) {
			return false
		}
	}
	return true
}
