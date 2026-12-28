package display

import (
	"regexp"
	"strings"
)

var (
	sensitiveCommand = regexp.MustCompile(`(?i)(?:^|[\s;&|('"])(?:[^\s;&|'"]*[/\\])?(?:env|printenv|set|export|declare|history|security|keychain|keytool|ssh|ssh-add|gpg|openssl|pass|vault|op|aws|gcloud|az|kubectl|sudo|su|xargs|eval|source|base64|xxd|od|hexdump|strings)(?:\.exe)?(?:$|[\s;&|)'"])`)
	privateFlag      = regexp.MustCompile(`(?i)(?:^|\s)(?:--(?:user|auth|key|token|header|cookie|data|config|proxy-user|netrc|cert|identity|password|passphrase)(?:$|[\s=])|(?:[^\s;&|'"]*[/\\])?(?:curl|wget|mysql|psql|docker\s+login|git\s+(?:config|credential))(?:$|\s))`)
)

// Command checks the complete projected display line before any truncation.
// A host account name can be masked. A private file or credential invalidates
// the command together with its output.
func Command(raw string) string {
	c := maskHome(raw)
	if strings.TrimSpace(c) == "" || !SafeText(c) || strings.ContainsAny(c, "$\x60") || sensitiveCommand.MatchString(c) || privateFlag.MatchString(c) {
		return ""
	}
	if t := strings.TrimSpace(c); strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") || strings.HasPrefix(t, "<") {
		return ""
	}
	// Normalize separators for inspection only. A command is an observation,
	// never a file handle. Normal absolute operands need no download authority.
	check := strings.ReplaceAll(c, `\`, "/")
	for _, arg := range strings.FieldsFunc(check, func(r rune) bool { return strings.ContainsRune(" \t\r\n'\"&|;:()<>={},", r) }) {
		arg = strings.TrimPrefix(arg, "/")
		arg = strings.TrimSuffix(strings.TrimPrefix(arg, "./"), "/")
		if arg == "" || arg == "." {
			continue
		}
		if len(arg) > maxPathBytes && !strings.ContainsAny(arg, "./") {
			continue
		}
		if !SafePath(arg) || binaryName.MatchString(arg) {
			return ""
		}
	}
	return c
}
