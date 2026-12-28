package display

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"tapit/protocol/textsafe"
)

var (
	// Never try to recover a public excerpt from a private block, serialized
	// tool invocation or a credential whose value can span several lines.
	envelope = regexp.MustCompile(`(?i)(?:[<\[][/!|]?(?:think(?:ing)?|analysis|reasoning|tool(?:[_-]?(?:use|call|result))?|system|private|scratchpad|internal|user_input|user_request|additional_metadata|persisted-output)\b|` +
		`["']type["']\s*:\s*["'](?:thinking|redacted_thinking|analysis|reasoning|tool_use|tool_call|tool_result)["']|` +
		`\b(?:analysis|think(?:ing)?|reasoning(?:[_ -]?content)?|chain[_ -]?of[_ -]?thought|tool[_ -]?(?:input|call|use|result)s?|raw[_ -]?(?:args|arguments)|arguments(?:Json)?|input_schema|system[_-]?(?:prompt|message)|thinking[_-]?signature)["']?\s*[:=]|` +
		`["'](?:command(?:_?line)?|input|parameters|args|tool_name|tool_use_id|file_?path|targetFile|toolSummary|toolAction|preToolHookResults)["']\s*:|` +
		`-----BEGIN[ A-Z0-9_-]*(?:PRIVATE KEY|CERTIFICATE))`)
	assignment = regexp.MustCompile(`(?i)(?:authorization|token|api[-_ ]?key|password|passwd|passphrase|secret|credentials?|(?:access|private|session|signing)[-_ ]?key|cookie|signature|\b(?:pwd|pass|key))["']?[ \t]*(?::?=|:|[ \t]+["'])`)
	credential = regexp.MustCompile(`(?i)(?:\bbearer[ \t]+\S+|(?:^|[^a-z0-9])(?:gh[pousr]_|github_pat_|sk-(?:proj-)?|xox[baprs]-|AKIA|ASIA|AIza)[a-z0-9_-]{8,}|eyJ[a-z0-9_-]{8,}\.[a-z0-9_-]+\.[a-z0-9_-]+|[a-z]+://[^\s/]+@)`)
	// An account name is incidental to diagnostics. Keep the rest of the
	// path, including the source file and line number.
	homeDir     = regexp.MustCompile(`(?i)(^|[\s"'=([{<,:+→\x60-])(?:[a-z]:)?[/\\](?:users|home)[/\\][^/\\\s"'<>:]+`)
	privatePath = regexp.MustCompile(`(?i)(?:^|[^a-z0-9_.])(?:\.(?:env|ssh|aws|git|gnupg|npmrc|netrc|pypirc|docker|kube|azure|claude|codex|gemini|tapit)\b|id_(?:rsa|dsa|ecdsa|ed25519)\b)|` +
		`\.(?:pem|p12|pfx|key|crt|cer|kdbx|sqlite3?|db)\b|(?:^|[\s/\\])\.\.[/\\]|` +
		`(?:~|\$home)[/\\]|\\\\[^\\\s]+\\|file://|%2f(?:users|private|home|tmp|root|etc)%2f|\\u002[fF]|` +
		`(?:^|[ \t"'=([{<,:+→\x60-])/(?:private|etc|root|var|tmp|opt|mnt|proc)(?:/|$)`)
)

func maskHome(text string) string {
	if !strings.ContainsAny(text, `/\`) {
		return text
	}
	return homeDir.ReplaceAllString(text, "${1}[home]")
}

func invisible(r rune) bool {
	return unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) || r == utf8.RuneError
}

// Check individual values, not entire slash-separated paths, UUIDs or
// compound identifiers. A labelled secret is tested before this heuristic,
// even when its value looks exactly like a Git object ID.
func opaque(s string) bool {
	var n int
	var upper, lower, digit, nonhex bool
	for i := 0; i <= len(s); i++ {
		var b byte
		if i < len(s) {
			b = s[i]
		}
		switch {
		case 'A' <= b && b <= 'Z':
			upper = true
			nonhex = nonhex || b > 'F'
		case 'a' <= b && b <= 'z':
			lower = true
			nonhex = nonhex || b > 'f'
		case '0' <= b && b <= '9':
			digit = true
		default:
			if (n >= 32 && digit && (upper || lower) || n >= 48 && upper && lower) &&
				(nonhex || n != 40 && n != 64) {
				return true
			}
			n, upper, lower, digit, nonhex = 0, false, false, false, false
			continue
		}
		n++
	}
	return false
}

// A line-level replacement is only safe for a complete credential value.
// If the value starts on the next line or opens a block, omit the excerpt.
func multiline(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" || strings.ContainsAny(value[:1], "{[|>") || strings.HasSuffix(value, `\`) {
		return true
	}
	if q := value[0]; q == '"' || q == '\'' || q == '\x60' {
		return !strings.ContainsRune(value[1:], rune(q)) || strings.HasPrefix(value, strings.Repeat(value[:1], 3))
	}
	return false
}

const masked = "[redacted]"

// Output is for already-public text only. Scan before clipping. Leave a
// visible placeholder on each masked line without shifting source numbers.
func Output(text string) string {
	return clean(text, false)
}

// Patch preserves the structure of a validated unified diff, including the
// sign of every line. A hunk heading may contain arbitrary source text too.
func Patch(text string) string {
	return clean(text, true)
}

// SafeText reports whether the complete text can be displayed verbatim.
func SafeText(text string) bool {
	return Output(text) == text
}

func clean(text string, patch bool) string {
	if !utf8.ValidString(text) || strings.ContainsFunc(text, textsafe.UnsafeMultiline) || strings.ContainsFunc(text, invisible) ||
		strings.Contains(text, "\r") && strings.Contains(strings.ReplaceAll(text, "\r\n", ""), "\r") ||
		strings.ContainsAny(text, `<[:=-`) && envelope.MatchString(text) {
		return ""
	}
	var out strings.Builder
	var pos, start int
	var useful bool
	for raw := range strings.SplitAfterSeq(text, "\n") {
		line := strings.TrimSuffix(strings.TrimSuffix(raw, "\n"), "\r")
		end := pos + len(line)
		pos += len(raw)
		if patch {
			switch {
			case strings.HasPrefix(line, "@@ "):
				_, line, _ = strings.Cut(line[3:], " @@ ")
			case line == `\ No newline at end of file`:
				continue
			case len(line) > 0:
				line = line[1:]
			}
		}
		if line == "" {
			continue
		}
		replacement := line
		if strings.ContainsAny(line, `:="'`) {
			if loc := assignment.FindStringIndex(line); loc != nil {
				if multiline(line[loc[1]:]) {
					return ""
				}
				replacement = masked
			}
		}
		if len(line) >= 32 && opaque(line) || credential.MatchString(line) {
			replacement = masked
		} else if replacement != masked && strings.ContainsAny(line, `./\%`) {
			replacement = maskHome(line)
			if privatePath.MatchString(replacement) {
				replacement = masked
			}
		}
		if replacement != masked && strings.TrimSpace(replacement) != "" {
			useful = true
		}
		if replacement != line {
			out.WriteString(text[start : end-len(line)])
			out.WriteString(replacement)
			start = end
		}
	}
	if start == 0 {
		return text
	}
	if !useful {
		return ""
	}
	out.WriteString(text[start:])
	return out.String()
}
