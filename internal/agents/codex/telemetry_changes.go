package codex

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"tapit/internal/agents"
	"tapit/internal/agents/workdiff"
	"tapit/protocol"
)

var _ agents.ChangesReader = (*client)(nil)

const maxTurnPatchBytes = 1 << 20

// Keep only the current turn's authenticated fileChange completions. Pending
// approvals, command text, and preliminary patches are never observations.
type turnChanges struct {
	files           map[string]turnFile
	known, overflow bool
	bytes           int
}
type turnFile struct {
	key, path, kind string
	raw             *string
}

func (p project) changeName(name string) string {
	if p.general() || p.detached || p.Dir == "" || name == "" || filepath.Clean(name) != name {
		return ""
	}
	if filepath.IsAbs(name) {
		var err error
		name, err = filepath.Rel(p.Dir, name)
		if err != nil {
			return ""
		}
	}
	name = filepath.ToSlash(name)
	if !filepath.IsLocal(name) || !workdiff.SafePath(name) {
		return ""
	}
	return name
}

func (v *turnChanges) applied(p project, key string, changes []fileChange) {
	if v.overflow {
		return
	}
	v.known = true
	if v.files == nil {
		v.files = make(map[string]turnFile)
	}
	for _, x := range changes {
		name := p.changeName(x.Path)
		if name == "" {
			continue
		}
		f := turnFile{key: key, path: name, kind: x.Kind.Type}
		modifiedBeforeMove := false
		move := x.Kind.MovePath
		if move == nil {
			move = x.Kind.MovePathCamel
		}
		switch f.kind {
		case "update":
			if move != nil {
				to := p.changeName(*move)
				if to == "" || x.Kind.MovePath != nil && x.Kind.MovePathCamel != nil && *x.Kind.MovePath != *x.Kind.MovePathCamel {
					continue
				}
				f.kind, f.path = "rename", to
				if from, ok := v.files[name]; ok {
					modifiedBeforeMove = true
					if from.kind == "add" {
						f.kind = "add"
					}
					delete(v.files, name)
				}
			}
		case "add", "delete":
			if move != nil {
				continue
			}
		default:
			continue
		}
		if prior, exists := v.files[f.path]; exists {
			if prior.key == key {
				continue
			}
			// Per-operation hunks have different bases. Never concatenate
			// them or substitute today's working tree for the original.
			switch {
			case prior.kind == "add" && f.kind == "delete":
				delete(v.files, f.path)
				continue
			case prior.kind == "delete" && f.kind == "add":
				f.kind = "update"
			case f.kind == "update":
				f.kind = prior.kind
			}
		} else if len(v.files) >= 16384 {
			v.files = nil
			v.overflow = true
			return
		} else if !modifiedBeforeMove && len(x.Diff) > 0 && v.bytes+len(x.Diff) <= maxTurnPatchBytes {
			raw := x.Diff
			f.raw = &raw
			v.bytes += len(raw)
		}
		v.files[f.path] = f
	}
}

// Some servers also publish a cumulative turn/diff/updated. Use a
// canonical Git section only to fill a missing net update for a path already
// confirmed by fileChange. Unmatched headers cannot introduce a new file.
// The shared native reader still validates every hunk and display line.
func (v *turnChanges) aggregate(diff string) {
	const header = "diff --git "
	if len(v.files) == 0 || len(diff) > maxTurnPatchBytes || !strings.HasPrefix(diff, header) {
		return
	}
	for section := range strings.SplitSeq(diff[len(header):], "\n"+header) {
		line, body, ok := strings.Cut(section, "\n")
		if !ok || !strings.HasPrefix(line, "a/") {
			continue
		}
		name, to, ok := strings.Cut(line[2:], " b/")
		if !ok || name != to {
			continue
		}
		f, ok := v.files[name]
		if !ok || f.raw != nil || f.kind != "update" {
			continue
		}
		start := strings.Index(body, "\n@@ ")
		if start < 0 || !strings.HasSuffix(body[:start], "--- a/"+name+"\n+++ b/"+name) {
			continue
		}
		hunks := body[start+1:]
		if v.bytes+len(hunks) > maxTurnPatchBytes {
			continue
		}
		patch := strings.Clone(hunks)
		f.raw = &patch
		v.bytes += len(patch)
		v.files[name] = f
	}
}

// Codex supplies complete text for add/delete and unified hunks for update.
// Conversion and workdiff's path, content and size checks run outside c.mu.
func (f turnFile) native() protocol.ChangedFile {
	out := protocol.ChangedFile{Path: f.path, Kind: f.kind, Diff: f.raw}
	if f.raw == nil || f.kind != "add" && f.kind != "delete" {
		return out
	}
	text := *f.raw
	n := strings.Count(strings.TrimSuffix(text, "\n"), "\n") + 1
	var b strings.Builder
	sign := "+"
	if f.kind == "add" {
		fmt.Fprintf(&b, "@@ -0,0 +1,%d @@\n", n)
	} else {
		sign = "-"
		fmt.Fprintf(&b, "@@ -1,%d +0,0 @@\n", n)
	}
	for line := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
		b.WriteString(sign)
		b.WriteString(line)
		b.WriteByte('\n')
	}
	if !strings.HasSuffix(text, "\n") {
		b.WriteString("\\ No newline at end of file\n")
	}
	diff := b.String()
	out.Diff = &diff
	return out
}

func (c *client) Changes(ctx context.Context, q protocol.ChangesRead) (protocol.SessionChanges, error) {
	var none protocol.SessionChanges
	id := nativeID(q.SessionID)
	if id == "" || !q.Valid() {
		return none, errUnavailable
	}
	if q.Scope != "turn" {
		// Listing a workspace need not resume a dormant thread.
		p, err := c.validate(ctx, id)
		if err != nil || p.detached || p.general() || !p.valid() {
			return none, errUnavailable
		}
		return workdiff.Read(ctx, p.Dir, q, nil)
	}
	s, files, err := c.turnFiles(ctx, id, q.TurnID)
	if err != nil {
		return none, err
	}
	native := make([]protocol.ChangedFile, 0, len(files))
	for _, f := range files {
		native = append(native, f.native())
	}
	out, err := workdiff.Native(ctx, s.project.Dir, q, native)
	if err != nil {
		return none, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.states[id] != s || s.turnID != q.TurnID {
		return none, errUnavailable
	}
	return out, nil
}

func (c *client) turnFiles(ctx context.Context, id, turnID string) (*state, []turnFile, error) {
	unlock, err := c.sessions.acquire(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	defer unlock()
	s, err := c.attach(ctx, id)
	if err != nil || s.project.detached || s.project.general() || !s.project.valid() {
		return nil, nil, errUnavailable
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	v := &s.telemetry.changes
	if c.states[id] != s || s.turnID != turnID || !v.known || v.overflow {
		return nil, nil, errUnavailable
	}
	files := make([]turnFile, 0, len(v.files))
	for _, f := range v.files {
		files = append(files, f)
	}
	return s, files, nil
}
