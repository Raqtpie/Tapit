package cc

import (
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var domainLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

// ValidModelOrigin accepts an explicit origin, never a complete API URL.
// The Mod compares this exact value with its own gateway before a GET.
func ValidModelOrigin(origin string) bool {
	if len(origin) == 0 || len(origin) > 270 || strings.ContainsAny(origin, "?#%@\\") {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.Scheme+"://"+u.Host != origin || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
			return false
		}
	}
	host := u.Hostname()
	if strings.ContainsAny(u.Host, "[]") && (!strings.Contains(host, ":") || net.ParseIP(host) == nil) {
		return false
	}
	if u.Scheme == "http" {
		return host == "127.0.0.1" || host == "::1" || host == "localhost"
	}
	if u.Scheme != "https" || len(host) > 253 || host == "api.anthropic.com" {
		return false
	}
	if net.ParseIP(host) != nil {
		return true
	}
	for _, part := range strings.Split(host, ".") {
		if !domainLabel.MatchString(part) {
			return false
		}
	}
	return true
}
