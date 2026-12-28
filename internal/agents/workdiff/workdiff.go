// Package workdiff returns bounded, read-only changes for a project that
// the adapter has already authorized and bound to the requested session.
package workdiff

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"tapit/internal/platform/fsutil"
	"tapit/protocol"
)

const (
	maxFiles   = 24
	maxDiff    = 16 << 10
	maxPage    = 128 << 10
	maxInput   = 1 << 20
	maxEntries = 16384
)

// Do not propagate Git diagnostics, filenames or host paths to the peer.
var errUnavailable = errors.New("changes unavailable")

type entry struct {
	file      protocol.ChangedFile
	identity  fsutil.FileIdentity
	untracked bool
}

// Read compares the current worktree to HEAD, or to a confirmed local
// merge base for branch requests. paths must be nil if the caller has no
// live observations for this turn. An observed write is a filter only:
// it cannot invent a change or supply a historical before-image.
func Read(ctx context.Context, root string, q protocol.ChangesRead, paths []string) (protocol.SessionChanges, error) {
	if !q.Valid() || q.Scope == "turn" && paths == nil {
		return protocol.SessionChanges{}, errUnavailable
	}
	if q.Scope == "" {
		q.Scope = "workspace"
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	p, err := openProject(ctx, root)
	if err != nil {
		return protocol.SessionChanges{}, err
	}
	defer p.dir.Close()
	var filter map[string]bool
	if q.Scope == "turn" {
		filter = make(map[string]bool)
		for _, path := range paths {
			if rel := p.relative(path); rel != "" {
				filter[rel] = true
			}
		}
	}
	repo, err := openRepo(ctx, p, q.Scope == "branch")
	if err != nil {
		return protocol.SessionChanges{}, err
	}
	defer repo.close()
	if q.Scope == "branch" && !repo.branchBase {
		if q.Cursor != "" {
			return protocol.SessionChanges{}, errUnavailable
		}
		q.Scope = "workspace"
	}
	entries, err := repo.list(filter)
	if err != nil {
		return protocol.SessionChanges{}, err
	}
	return p.page(ctx, q, repo.branch, repo.base, entries, repo.load)
}

// Native pages an authenticated host turn snapshot. Paths may be relative
// to root or absolute. Diff is a single file's unified diff, not raw file
// text. Missing content remains missing. A nil slice means no observation.
// This does not require Git or consult today's worktree for historical data.
func Native(ctx context.Context, root string, q protocol.ChangesRead, files []protocol.ChangedFile) (protocol.SessionChanges, error) {
	if !q.Valid() || q.Scope != "turn" || files == nil || len(files) > maxEntries {
		return protocol.SessionChanges{}, errUnavailable
	}
	p, err := openProject(ctx, root)
	if err != nil {
		return protocol.SessionChanges{}, err
	}
	defer p.dir.Close()
	entries := make([]entry, 0, len(files))
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return protocol.SessionChanges{}, err
		}
		f.Path = p.relative(f.Path)
		if f.Path == "" {
			continue
		}
		if _, ok := p.inspect(f.Path); !ok {
			continue
		}
		switch f.Kind {
		case "add", "update", "delete", "rename":
		default:
			return protocol.SessionChanges{}, errUnavailable
		}
		if f.Diff != nil {
			diff, truncated := *f.Diff, f.Truncated
			f.Diff, f.Truncated = nil, false
			setPatch(&f, diff, truncated)
		} else {
			f.Truncated = false
		}
		entries = append(entries, entry{file: f})
	}
	return p.page(ctx, q, "", "native", entries, nil)
}

type project struct {
	root string
	dir  *os.Root
	id   fsutil.FileIdentity
}

func openProject(ctx context.Context, root string) (*project, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root = fsutil.RegistrationPath(root)
	if !filepath.IsAbs(root) || filepath.Clean(root) != root || filepath.Dir(root) == root || strings.HasPrefix(root, `\\`) {
		return nil, errUnavailable
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil || resolved != root {
		return nil, errUnavailable
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil, errUnavailable
	}
	st, err := dir.Stat(".")
	if err == nil {
		if id, ok := fsutil.IdentityAt(root, st); ok {
			return &project{root: root, dir: dir, id: id}, nil
		}
	}
	dir.Close()
	return nil, errUnavailable
}

func (p *project) relative(name string) string {
	name = fsutil.RegistrationPath(name)
	if filepath.IsAbs(name) {
		if filepath.Clean(name) != name {
			return ""
		}
		var err error
		name, err = filepath.Rel(p.root, name)
		if err != nil {
			return ""
		}
	}
	name = filepath.ToSlash(name)
	if !SafePath(name) || !filepath.IsLocal(name) {
		return ""
	}
	return name
}

// Reject links at every level. A missing leaf is legitimate for deletions,
// including a repository in which the entire parent directory was removed.
func (p *project) inspect(name string) (fsutil.FileIdentity, bool) {
	var zero fsutil.FileIdentity
	path := ""
	for part := range strings.SplitSeq(name, "/") {
		path = filepath.Join(path, part)
		st, err := p.dir.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			return zero, true
		}
		if err != nil {
			return zero, false
		}
		if filepath.ToSlash(path) == name {
			if !st.Mode().IsRegular() {
				return zero, false
			}
			id, ok := fsutil.IdentityAt(filepath.Join(p.root, path), st)
			return id, ok && id.SingleLink()
		}
		if !st.IsDir() {
			return zero, false
		}
	}
	return zero, false
}

// The cursor identifies an ordered snapshot, never a client-provided path
// or a Git revision. Reject changed snapshots rather than splicing two lists.
func (p *project) page(ctx context.Context, q protocol.ChangesRead, branch, base string, entries []entry, load func(*entry) error) (protocol.SessionChanges, error) {
	var none protocol.SessionChanges
	out := protocol.SessionChanges{SessionID: q.SessionID, Scope: q.Scope, TurnID: q.TurnID, Branch: branch, Files: []protocol.ChangedFile{}}
	sort.Slice(entries, func(i, j int) bool { return entries[i].file.Path < entries[j].file.Path })
	digest := sha256.New()
	enc := json.NewEncoder(digest)
	_ = enc.Encode([]string{p.root, p.id.ID(), base, branch, q.Scope, q.SessionID, q.TurnID})
	for i, e := range entries {
		if i > 0 && entries[i-1].file.Path == e.file.Path {
			return none, errUnavailable
		}
		_ = enc.Encode(e.file)
		_ = enc.Encode(e.identity)
		_ = enc.Encode(e.untracked)
	}
	snapshot := digest.Sum(nil)
	cursor := func(offset int) string {
		sum := sha256.Sum256(strconv.AppendInt(snapshot, int64(offset), 10))
		return fmt.Sprintf("%x.%d", sum[:16], offset)
	}
	start := 0
	if q.Cursor != "" {
		_, tail, ok := strings.Cut(q.Cursor, ".")
		n, err := strconv.Atoi(tail)
		if !ok || err != nil || n <= 0 || n >= len(entries) || cursor(n) != q.Cursor {
			return none, errUnavailable
		}
		start = n
	}
	size := 0
	for i := start; i < len(entries); i++ {
		if err := ctx.Err(); err != nil {
			return none, err
		}
		if len(out.Files) == maxFiles {
			out.Next = cursor(i)
			break
		}
		e := &entries[i]
		if load != nil {
			if err := load(e); err != nil {
				return none, err
			}
		}
		buf, err := json.Marshal(e.file)
		if err != nil {
			return none, errUnavailable
		}
		if size+len(buf) > maxPage {
			out.Next = cursor(i)
			break
		}
		size += len(buf)
		out.Files = append(out.Files, e.file)
	}
	if err := ctx.Err(); err != nil {
		return none, err
	}
	st, err := os.Lstat(p.root)
	if err != nil || !st.IsDir() {
		return none, errUnavailable
	}
	id, ok := fsutil.IdentityAt(p.root, st)
	if !ok || id.ID() != p.id.ID() || !out.Valid() {
		return none, errUnavailable
	}
	return out, nil
}
