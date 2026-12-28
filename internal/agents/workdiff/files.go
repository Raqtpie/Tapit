package workdiff

import (
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"

	"tapit/internal/display"
	"tapit/internal/platform/fsutil"
	"tapit/protocol"
)

func (r *repo) diff(limit int, path string, flags ...string) (string, error) {
	args := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--ignore-submodules=all", "--relative", "--no-color", "-z"}
	args = append(args, flags...)
	return r.git(limit, append(args, r.base, "--", path)...)
}

func regular(mode string) bool {
	return mode == "100644" || mode == "100755" || mode == "000000"
}

// Keep only metadata until the requested page. NUL-delimited Git records
// avoid shell, pathspec, quoting and whitespace ambiguities. Renames appear
// as delete/add so one side can never reveal a filtered source/destination.
func (r *repo) list(filter map[string]bool) ([]entry, error) {
	if filter != nil && len(filter) == 0 {
		return []entry{}, nil
	}
	tracked, err := r.diff(8<<20, ".", "--raw", "--no-abbrev")
	if err != nil {
		return nil, err
	}
	others, err := r.git(4<<20, "ls-files", "-z", "--others", "--exclude-standard", "--", ".")
	if err != nil {
		return nil, err
	}
	entries := make(map[string]entry)
	deleted := make(map[string]string)
	keep := func(name, kind string, untracked bool) {
		if filter != nil && !filter[name] || !SafePath(name) || !filepath.IsLocal(name) {
			return
		}
		id, ok := r.inspect(name)
		if !ok || (kind == "delete") != (id == fsutil.FileIdentity{}) {
			return
		}
		// A staged removal can reappear as an untracked file at the
		// same path. Never claim its entire contents are new. Report
		// metadata only when its bytes actually differ from the base.
		if old, ok := deleted[name]; untracked && ok {
			hash := r.line("hash-object", "--no-filters", "--", name)
			if !objectName.MatchString(hash) || hash == old {
				return
			}
			kind = "update"
		}
		entries[name] = entry{file: protocol.ChangedFile{Path: name, Kind: kind}, identity: id, untracked: untracked}
	}
	for tracked != "" {
		header, rest, ok := strings.Cut(tracked, "\x00")
		if !ok || !strings.HasPrefix(header, ":") {
			return nil, errUnavailable
		}
		name, rest, ok := strings.Cut(rest, "\x00")
		if !ok {
			return nil, errUnavailable
		}
		tracked = rest
		fields := strings.Fields(header[1:])
		if len(fields) != 5 || !regular(fields[0]) || !regular(fields[1]) {
			continue
		}
		switch fields[4] {
		case "A":
			keep(name, "add", false)
		case "D":
			deleted[name] = fields[2]
			keep(name, "delete", false)
		case "M":
			keep(name, "update", false)
		}
	}
	for name := range strings.SplitSeq(others, "\x00") {
		if name != "" {
			keep(name, "add", true)
		}
	}
	if len(entries) > maxEntries {
		return nil, errUnavailable
	}
	out := make([]entry, 0, len(entries))
	for _, e := range entries {
		out = append(out, e)
	}
	return out, nil
}

func (r *repo) load(e *entry) error {
	name := e.file.Path
	id, ok := r.inspect(name)
	if !ok || id != e.identity {
		return errUnavailable
	}
	if id.Size <= maxInput {
		var err error
		switch {
		case !e.untracked:
			err = r.tracked(e)
		case e.file.Kind == "add":
			err = r.added(e)
		}
		if err != nil {
			return err
		}
	}
	if err := r.ctx.Err(); err != nil {
		return err
	}
	id, ok = r.inspect(name)
	if !ok || id != e.identity {
		return errUnavailable
	}
	return nil
}

func (r *repo) tracked(e *entry) error {
	result, err := r.diff(maxInput, e.file.Path, "--numstat", "--patch")
	if err != nil {
		// Large or unavailable patches need not invalidate the file list.
		return r.ctx.Err()
	}
	stats, patch, ok := strings.Cut(result, "\x00")
	counts := strings.SplitN(stats, "\t", 3)
	if !ok || len(counts) != 3 || counts[2] != e.file.Path {
		return errUnavailable
	}
	add, err1 := strconv.Atoi(counts[0])
	del, err2 := strconv.Atoi(counts[1])
	if err1 != nil || err2 != nil || add < 0 || del < 0 {
		return nil // binary
	}
	e.file.Add, e.file.Del = &add, &del
	setPatch(&e.file, strings.TrimPrefix(patch, "\x00"), false)
	return nil
}

// Git omits untracked files from diff. Read a bounded regular file through
// the authorized root and pin its identity before and after the read.
func (r *repo) added(e *entry) error {
	f, err := r.dir.Open(filepath.FromSlash(e.file.Path))
	if err != nil {
		return errUnavailable
	}
	defer f.Close()
	if id, ok := fsutil.IdentityFile(f); !ok || id != e.identity {
		return errUnavailable
	}
	b, err := io.ReadAll(io.LimitReader(f, maxInput+1))
	if err != nil || int64(len(b)) != e.identity.Size {
		return errUnavailable
	}
	if id, ok := fsutil.IdentityFile(f); !ok || id != e.identity {
		return errUnavailable
	}
	text := display.Output(string(b))
	if len(b) != 0 && text == "" {
		return nil
	}
	lines := strings.Count(text, "\n")
	if text != "" && !strings.HasSuffix(text, "\n") {
		lines++
	}
	zero := 0
	e.file.Add, e.file.Del = &lines, &zero
	if lines == 0 {
		e.file.Diff = &text
		return nil
	}
	var patch strings.Builder
	fmt.Fprintf(&patch, "@@ -0,0 +1,%d @@\n", lines)
	for line := range strings.SplitAfterSeq(text, "\n") {
		if line == "" {
			continue
		}
		patch.WriteByte('+')
		patch.WriteString(line)
		if !strings.HasSuffix(line, "\n") {
			patch.WriteString("\n\\ No newline at end of file\n")
		}
		if patch.Len() > maxDiff {
			break
		}
	}
	setPatch(&e.file, patch.String(), patch.Len() > maxDiff)
	return nil
}
