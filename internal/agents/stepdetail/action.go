package stepdetail

import (
	"regexp"
	"strings"
)

// Return only a fixed operation name for common environment setup wrappers.
// Never send assignments, their values, command operands, or associated output.
var setup = regexp.MustCompile(`^(?:/bin/(?:ba|z)?sh -l?c ['"])?(?:umask [0-7]{2,4};[ \t]*)?(?:export [A-Za-z_][A-Za-z_0-9]*=(?:[^;\r\n'"\\]|"[^";\r\n]*"|'[^';\r\n]*')*;[ \t]*)+`)

func SetupAction(raw string) string {
	if len(raw) > 32768 {
		return ""
	}
	end := setup.FindStringIndex(strings.TrimSpace(raw))
	if end == nil {
		return ""
	}
	command := strings.TrimSpace(raw)[end[1]:]
	for _, action := range []string{"git status", "git diff", "git log", "go test", "go build", "go vet", "npm run", "npm test", "node", "python3", "rg", "grep", "sed", "ls", "cat", "gofmt", "adb", "bash", "pwd", "find", "head", "tail", "wc", "date"} {
		if rest, ok := strings.CutPrefix(command, action); ok && (rest == "" || strings.ContainsRune(" \t\n;|&", rune(rest[0]))) {
			return action
		}
	}
	return ""
}
