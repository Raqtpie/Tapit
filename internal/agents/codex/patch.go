package codex

import (
	"bytes"
	"crypto/sha256"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"tapit/internal/platform/fsutil"
	"tapit/protocol/approval"
)

// Only explicitly delegated source edits are forwarded. No recursive
// directory grants, deletes, moves or invisible files are implicit.
var sourceFile = regexp.MustCompile(`(?i)\.(c|cc|cpp|h|hpp|go|rs|py|rb|java|kt|kts|swift|m|mm|js|jsx|mjs|cjs|ts|tsx|vue|svelte|dart|scala|cs|php|lua|html|css|scss|less|sql|proto|graphql|md|txt)$`)
var hunk = regexp.MustCompile(`^@@ -([0-9]+)(?:,([0-9]+))? \+([0-9]+)(?:,([0-9]+))? @@(?: .*)?$`)

type checkedFile struct {
	dir      string
	name     string
	parents  []os.FileInfo
	file     os.FileInfo
	contents [32]byte
}

func inspectFile(dir, name string, add bool) (checkedFile, []byte, bool) {
	var none checkedFile
	c := checkedFile{dir: dir, name: name}
	root, err := os.Lstat(dir)
	if err != nil || !root.IsDir() {
		return none, nil, false
	}
	c.parents = append(c.parents, root)
	base, err := os.OpenRoot(dir)
	if err != nil {
		return none, nil, false
	}
	defer base.Close()
	pieces := strings.Split(name, "/")
	prefix := ""
	for _, piece := range pieces[:len(pieces)-1] {
		prefix = filepath.Join(prefix, piece)
		st, e := base.Lstat(prefix)
		if e != nil || !st.IsDir() {
			return none, nil, false
		}
		c.parents = append(c.parents, st)
	}
	path := filepath.FromSlash(name)
	f, err := base.Lstat(path)
	if add {
		return c, nil, os.IsNotExist(err)
	}
	const limit = 1 << 20
	if err != nil || !f.Mode().IsRegular() || f.Size() > limit {
		return none, nil, false
	}
	initial, ok := fsutil.IdentityAt(filepath.Join(dir, path), f)
	if !ok || !initial.SingleLink() {
		return none, nil, false
	}
	fd, err := base.Open(path)
	if err != nil {
		return none, nil, false
	}
	defer fd.Close()
	actual, err := fd.Stat()
	if err != nil || !os.SameFile(f, actual) {
		return none, nil, false
	}
	current, ok := fsutil.IdentityFile(fd)
	if !ok || current != initial {
		return none, nil, false
	}
	b, err := io.ReadAll(io.LimitReader(fd, limit+1))
	if err != nil || int64(len(b)) != f.Size() || !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		return none, nil, false
	}
	after, ok := fsutil.IdentityFile(fd)
	if !ok || after != initial {
		return none, nil, false
	}
	c.file = f
	c.contents = sha256.Sum256(b)
	return c, b, true
}

func (orig checkedFile) unchanged() bool {
	now, _, ok := inspectFile(orig.dir, orig.name, orig.file == nil)
	if !ok || len(now.parents) != len(orig.parents) {
		return false
	}
	for i, st := range orig.parents {
		if !os.SameFile(st, now.parents[i]) {
			return false
		}
	}
	return orig.file == nil || (os.SameFile(orig.file, now.file) && orig.file.Mode() == now.file.Mode() &&
		orig.file.ModTime().Equal(now.file.ModTime()) && orig.contents == now.contents)
}

func countLines(text string) (int, bool) {
	if text == "" {
		return 1, true
	}
	n, err := strconv.ParseUint(text, 10, 30)
	return int(n), err == nil
}

// Compare all old-side lines to the authorized snapshot. Tapit never
// applies a diff itself. A mismatch leaves this decision on the desktop.
func matchesDiff(content []byte, diff string) bool {
	lines := strings.Split(strings.TrimSuffix(strings.ReplaceAll(string(content), "\r\n", "\n"), "\n"), "\n")
	if len(content) == 0 {
		lines = nil
	}
	changes := strings.Split(strings.TrimSuffix(strings.ReplaceAll(diff, "\r\n", "\n"), "\n"), "\n")
	pos, delta, edits := 0, 0, 0
	for k := 0; k < len(changes); {
		m := hunk.FindStringSubmatch(changes[k])
		if m == nil {
			return false
		}
		k++
		old, ok1 := countLines(m[1])
		a, ok2 := countLines(m[2])
		next, ok3 := countLines(m[3])
		b, ok4 := countLines(m[4])
		if a > 0 {
			old--
		}
		if b > 0 {
			next--
		}
		if !ok1 || !ok2 || !ok3 || !ok4 || old < pos || old > len(lines) || next != old+delta || a+b == 0 {
			return false
		}
		pos = old
		delta += b - a
		for k < len(changes) && !strings.HasPrefix(changes[k], "@@ ") {
			row := changes[k]
			k++
			if row == "" {
				return false
			}
			switch row[0] {
			case ' ', '-':
				if pos >= len(lines) || lines[pos] != row[1:] {
					return false
				}
				a--
				pos++
				if row[0] == ' ' {
					b--
				} else {
					edits++
				}
			case '+':
				b--
				edits++
			default:
				return false
			}
			if a < 0 || b < 0 {
				return false
			}
		}
		if a != 0 || b != 0 {
			return false
		}
	}
	return edits > 0
}

func patchReview(dir string, it item) (*approval.Details, []checkedFile) {
	if it.Type != "fileChange" || len(it.Changes) == 0 || len(it.Changes) > 16 {
		return nil, nil
	}
	d := &approval.Details{Operation: "patch", TargetKind: "changes", Negative: "decline"}
	var files []checkedFile
	for _, x := range it.Changes {
		name := x.Path
		if filepath.IsAbs(name) {
			relative, e := filepath.Rel(dir, name)
			if e != nil || filepath.Join(dir, relative) != name {
				return nil, nil
			}
			name = filepath.ToSlash(relative)
		}
		if x.Kind.MovePath != nil || x.Kind.MovePathCamel != nil || !sourceFile.MatchString(name) {
			return nil, nil
		}
		entry := approval.Change{Path: name, Kind: x.Kind.Type, Diff: x.Diff}
		if !entry.Valid() {
			return nil, nil
		}
		d.Changes = append(d.Changes, entry)
	}
	if !d.Valid() {
		return nil, nil
	}
	for _, change := range d.Changes {
		snapshot, b, ok := inspectFile(dir, change.Path, change.Kind == "add")
		if !ok || change.Kind == "update" && !matchesDiff(b, change.Diff) {
			return nil, nil
		}
		files = append(files, snapshot)
	}
	return d, files
}

// An approval is for one exact change set. If the host revises the preview
// while waiting, issue a different phone reference bound to that same RPC.
// An update without a pending approval never creates one.
func (c *client) changePreview(s *state, thread string, next item) {
	if next.ID == "" {
		return
	}
	prior := s.items[next.ID]
	s.items[next.ID] = next
	if prior.Type != "fileChange" || reflect.DeepEqual(prior.Changes, next.Changes) {
		return
	}
	var refresh []*request
	s.pending = slices.DeleteFunc(s.pending, func(r *request) bool {
		if r.msg.CallID != next.ID || !r.fileChange {
			return false
		}
		if !r.used {
			refresh = append(refresh, r)
		}
		return true
	})
	for _, p := range refresh {
		v := notification{ThreadID: thread, TurnID: s.turnID, ItemID: next.ID}
		if p.loading != nil {
			c.enqueueApproval(s, p.loading.packet, p.loading.event)
		} else {
			c.enqueueApproval(s, packet{ID: p.id, Method: "item/fileChange/requestApproval"}, v)
		}
	}
}
