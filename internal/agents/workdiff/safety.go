package workdiff

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"tapit/internal/display"
	"tapit/protocol"
)

var hunk = regexp.MustCompile(`^@@ -[0-9]+(?:,([0-9]+))? \+[0-9]+(?:,([0-9]+))? @@(?: .*)?$`)

// SafePath checks a workspace-relative display name. Project binding and
// filesystem identity are verified independently by the caller.
func SafePath(name string) bool { return display.SafePath(name) }

// Host headers can contain absolute paths, arbitrary labels and raw options.
// Only retain one file's unified hunks. Scan context and deleted lines too,
// before any display truncation. For ambiguous content retain metadata only.
func setPatch(f *protocol.ChangedFile, raw string, partial bool) {
	if len(raw) > maxInput {
		return
	}
	if raw == "" && !partial {
		f.Diff = &raw
		return
	}
	if !strings.HasPrefix(raw, "@@ ") {
		offset := strings.Index(raw, "\n@@ ")
		if offset < 0 {
			return
		}
		raw = raw[offset+1:]
	}
	add, del, ok := countLines(raw, partial)
	if !ok {
		return
	}
	raw = display.Patch(raw)
	if raw == "" {
		return
	}
	if !partial {
		f.Add, f.Del = &add, &del
	}
	if len(raw) > maxDiff {
		raw = raw[:maxDiff]
		if n := strings.LastIndexByte(raw, '\n'); n >= maxDiff/2 {
			raw = raw[:n+1]
		} else {
			for !utf8.ValidString(raw) {
				raw = raw[:len(raw)-1]
			}
		}
		partial = true
	}
	diff := strings.Clone(raw)
	f.Diff, f.Truncated = &diff, partial
}

func hunkLength(s string) int {
	if s == "" {
		return 1
	}
	count, err := strconv.Atoi(s)
	if err != nil || count > maxInput {
		return -1
	}
	return count
}

// A source line starting with ++ or -- is still a line of code. Trust the
// hunk ranges, not prefix-based guesses about where file headers end.
func countLines(raw string, partial bool) (int, int, bool) {
	var before, after, add, del int
	for line := range strings.SplitSeq(strings.TrimSuffix(raw, "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "@@ "):
			if before != 0 || after != 0 {
				return 0, 0, false
			}
			m := hunk.FindStringSubmatch(line)
			if m == nil {
				return 0, 0, false
			}
			before, after = hunkLength(m[1]), hunkLength(m[2])
		case strings.HasPrefix(line, "+"):
			after--
			add++
		case strings.HasPrefix(line, "-"):
			before--
			del++
		case strings.HasPrefix(line, " "):
			before--
			after--
		case line == `\ No newline at end of file`:
		default:
			return 0, 0, false
		}
		if before < 0 || after < 0 {
			return 0, 0, false
		}
	}
	return add, del, partial || before == 0 && after == 0
}
