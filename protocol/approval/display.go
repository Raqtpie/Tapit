package approval

import (
	"path"
	"strings"
	"unicode/utf8"

	"tapit/protocol/textsafe"
)

// Change is one member of one indivisible host request. Paths are relative
// to the authorized project. The phone cannot supply paths to execute.
type Change struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
	Diff string `json:"diff"`
}

func (ch Change) Valid() bool {
	if ch.Kind != "add" && ch.Kind != "update" || ch.Kind == "update" && ch.Diff == "" {
		return false
	}
	if len(ch.Path) > 768 || ch.Path == "" || !utf8.ValidString(ch.Path) || strings.ContainsAny(ch.Path, "\\:") ||
		strings.IndexFunc(ch.Path, textsafe.Unsafe) >= 0 || path.Clean(ch.Path) != ch.Path {
		return false
	}
	for _, part := range strings.Split(ch.Path, "/") {
		if part == "" || strings.TrimSpace(part) != part || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".") {
			return false
		}
	}
	return visibleText(ch.Diff)
}

func visibleText(s string) bool {
	if !utf8.ValidString(s) || len(s) > 32768 {
		return false
	}
	return !strings.ContainsFunc(s, textsafe.UnsafeMultiline)
}

func (d Details) patchValid() bool {
	if d.Operation != "patch" || d.TargetKind != "changes" || d.Content != "" || d.Target != "" ||
		len(d.Changes) == 0 || len(d.Changes) > 16 || d.AllowSession || d.Negative != "decline" && d.Negative != "cancel" {
		return false
	}
	seen := make(map[string]bool)
	total := 0
	for _, ch := range d.Changes {
		key := strings.ToLower(ch.Path)
		total += len(ch.Diff) + len(ch.Path)
		if !ch.Valid() || seen[key] || total > 32768 {
			return false
		}
		seen[key] = true
	}
	return true
}

// ValidSessionDirectory describes the exact macOS root to display. A
// decision never carries that path back as an execution parameter.
func ValidSessionDirectory(s string) bool {
	if !utf8.ValidString(s) || !path.IsAbs(s) || path.Clean(s) != s || strings.ContainsAny(s, "\\:") ||
		len(s) > 1024 || strings.IndexFunc(s, textsafe.Unsafe) >= 0 {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(s, "/"), "/")
	if len(parts) < 2 {
		return false
	}
	for _, p := range parts {
		if p == "" || strings.TrimSpace(p) != p || strings.HasPrefix(p, ".") || strings.HasSuffix(p, ".") {
			return false
		}
	}
	return true
}
