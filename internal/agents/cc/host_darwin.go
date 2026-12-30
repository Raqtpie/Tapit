package cc

import (
	"context"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

const claudeDesktopBundle = "com.anthropic.claudefordesktop"

var desktopASN = regexp.MustCompile(`^ASN:0x[0-9a-fA-F]+[-:]0x[0-9a-fA-F]+(?:-"[^"\r\n]+")?:$`)

func checkDesktopHost() error { return nil }

// Desktop reports /tmp paths in both spellings. Discovery deliberately
// accepts only this alias; installation also permits the /var spelling.
func hostProjectPath(path string) string {
	if strings.HasPrefix(path, "/tmp/") {
		return "/private" + path
	}
	return path
}

func hostInstallPath(path string) string {
	if strings.HasPrefix(path, "/var/") {
		return "/private" + path
	}
	return hostProjectPath(path)
}

// Capture the LaunchServices identity only after Desktop has registered
// and entered its main run loop. An updater may have started a new process
// before it can receive session links.
func desktopInstance(ctx context.Context) string {
	check, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	cmd := exec.CommandContext(check, "/usr/bin/lsappinfo", "find", "bundleid="+claudeDesktopBundle, "isregistered=true", "isready=true")
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	raw, err := cmd.Output()
	asn := strings.TrimSpace(string(raw))
	if err != nil || !desktopASN.MatchString(asn) {
		return ""
	}
	return asn
}

func openDesktopURL(ctx context.Context, link string) error {
	launch, cancel := context.WithTimeout(ctx, 1800*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(launch, "/usr/bin/open", "-g", "-b", claudeDesktopBundle, link)
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	return cmd.Run()
}
