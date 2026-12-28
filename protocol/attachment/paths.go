package attachment

import (
	"path"
	"strings"
	"unicode/utf8"

	"tapit/protocol/textsafe"
)

const Heading = "\n\n[Tapit attachments]\n"

func ValidName(name string) bool {
	return InputName(name) && !strings.ContainsAny(name, "*?\"<>|") && !strings.HasSuffix(name, ".")
}

// ParsePaths recognizes the exact trailer generated for a user message.
// Returned strings are untrusted input. Matching this format never grants
// access to local files. The host must verify ownership independently.
func ParsePaths(text string) (prefix string, paths []string) {
	i := strings.LastIndex(text, Heading)
	if i < 1 || strings.TrimSpace(text[:i]) == "" {
		return text, nil
	}
	for raw := range strings.SplitSeq(text[i+len(Heading):], "\n") {
		if len(paths) == MaxAttachments || !cachePath(raw) {
			return text, nil
		}
		paths = append(paths, raw)
	}
	return text[:i], paths
}

func cachePath(raw string) bool {
	dir, name := path.Split(absolutePath(raw))
	root, ok := strings.CutSuffix(dir, "/data/")
	return ok && ValidName(name) && ID(path.Base(root)) && strings.HasSuffix(path.Dir(root), "/Tapit/uploads")
}

// Return a slash-separated path for lexical checks on either host platform.
func absolutePath(raw string) string {
	if !utf8.ValidString(raw) || strings.ContainsFunc(raw, textsafe.Unsafe) || strings.ContainsAny(raw, "\u2028\u2029") {
		return ""
	}
	file := raw
	if len(file) >= 3 && file[1] == ':' && (file[0] >= 'a' && file[0] <= 'z' || file[0] >= 'A' && file[0] <= 'Z') {
		file = strings.ReplaceAll(file[2:], `\`, "/")
	}
	if !path.IsAbs(file) || path.Clean(file) != file || strings.ContainsAny(file, `\:`) {
		return ""
	}
	return file
}
