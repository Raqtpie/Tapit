package cc

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"tapit/internal/agents"
	"tapit/protocol/session"
)

func editRootID(root, home string) string {
	dir, err := existingDir(root)
	if err != nil || dir != root || strings.Contains(root, "/.") || agents.ValidateGeneralDir(root, home) != nil {
		return ""
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() {
		return ""
	}
	return fileID(info)
}

var sourceLeaf = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}\\.(c|cc|cpp|h|hpp|go|rs|py|rb|java|kt|kts|swift|m|mm|js|jsx|mjs|cjs|ts|tsx|vue|svelte|dart|scala|cs|php|lua|html|css|scss|less|sql|proto|graphql)$")
var sensitiveSource = regexp.MustCompile("(?i)(private[-_ ]?key|api[-_ ]?key|secret|password|passwd|token|credentials?|access[-_ ]?key|id_rsa|id_ed25519)")
var sensitiveName = regexp.MustCompile(`(?i)(^|[-_])(auth|config|settings|env|key|keys|wallet|private|identity|cert|ssh|session)([-_.]|$)`)

func visibleSource(text string) bool {
	return utf8.ValidString(text) && strings.IndexFunc(text, func(r rune) bool {
		return r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) || r == utf8.RuneError)
	}) < 0
}

func sameSource(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Mode() == b.Mode() && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) && singleLink(a) && singleLink(b)
}

func (b *bridge) reviewEdit(projectID, path, old, replacement string) reviewTarget {
	var none reviewTarget
	root := b.cfg.EditRoot
	p, ok := b.project(projectID)
	if !ok || projectID == session.GeneralProject || p.Path != root {
		return none
	}
	return reviewEditAt(root, b.cfg.EditIdentity, path, old, replacement, false)
}

func reviewEditAt(root, identity, path, old, replacement string, plain bool) reviewTarget {
	var none reviewTarget
	name := filepath.Base(path)
	if root == "" || identity == "" || (!sourceLeaf.MatchString(name) && !(plain && scopeLeaf(path))) || sensitiveSource.MatchString(name) || sensitiveName.MatchString(name) || old == "" || old == replacement ||
		!visibleSource(old) || !visibleSource(replacement) {
		return none
	}
	full := filepath.Join(root, name)
	if path != full && !(strings.HasPrefix(root, "/private/tmp/") && path == strings.TrimPrefix(full, "/private")) {
		return none
	}
	dir, err := os.Lstat(root)
	if err != nil || !dir.IsDir() || fileID(dir) != identity {
		return none
	}
	real, err := existingDir(root)
	if err != nil || real != root {
		return none
	}
	base, err := os.OpenRoot(root)
	if err != nil {
		return none
	}
	defer base.Close()
	opened, err := base.Stat(".")
	if err != nil || !os.SameFile(dir, opened) {
		return none
	}
	const limit = 256 << 10
	st, err := base.Lstat(name)
	if err != nil || !st.Mode().IsRegular() || !singleLink(st) || st.Mode().Perm()&0111 != 0 || st.Size() > limit {
		return none
	}
	fd, err := openSource(base, name)
	if err != nil {
		return none
	}
	defer fd.Close()
	actual, err := fd.Stat()
	if err != nil || !sameSource(actual, st) {
		return none
	}
	data, err := io.ReadAll(io.LimitReader(fd, limit+1))
	if err != nil || int64(len(data)) != st.Size() {
		return none
	}
	after, err := os.Lstat(full)
	if err != nil || !sameSource(after, st) {
		return none
	}
	parent, err := os.Lstat(root)
	if err != nil || !os.SameFile(dir, parent) {
		return none
	}
	text := string(data)
	i := strings.Index(text, old)
	if i < 0 || strings.Contains(text[i+1:], old) || !visibleSource(text) {
		return none
	}
	diff := unifiedEdit(name, text, text[:i]+replacement+text[i+len(old):])
	if len(diff) > 16384 || sensitiveSource.MatchString(diff) {
		return none
	}
	return reviewTarget{op: "replace", dir: dir, file: st, digest: sha256.Sum256(data), diff: diff}
}

// An Edit replaces one contiguous literal exactly once. A single hunk with
// three lines of context suffices, including insertions and a missing EOF LF.
func unifiedEdit(name, before, after string) string {
	lines := func(text string) []string {
		parts := strings.SplitAfter(text, "\n")
		if parts[len(parts)-1] == "" {
			parts = parts[:len(parts)-1]
		}
		return parts
	}
	a, b := lines(before), lines(after)
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	left, right := len(a), len(b)
	for left > prefix && right > prefix && a[left-1] == b[right-1] {
		left--
		right--
	}
	start, tail := max(0, prefix-3), min(3, len(a)-left)
	var out strings.Builder
	rangeText := func(n int) string {
		line := start + 1
		if n == 0 {
			line--
		}
		return fmt.Sprintf("%d,%d", line, n)
	}
	fmt.Fprintf(&out, "--- a/%s\n+++ b/%s\n@@ -%s +%s @@\n", name, name, rangeText(left-start+tail), rangeText(right-start+tail))
	write := func(mark byte, lines []string) {
		for _, line := range lines {
			out.WriteByte(mark)
			out.WriteString(line)
			if !strings.HasSuffix(line, "\n") {
				out.WriteString("\n\\ No newline at end of file\n")
			}
		}
	}
	write(' ', a[start:prefix])
	write('-', a[prefix:left])
	write('+', b[prefix:right])
	write(' ', a[left:left+tail])
	return out.String()
}
