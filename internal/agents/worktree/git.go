// Package worktree verifies host-selected local Git checkouts. Only adapters
// resolve a project to a path. A phone supplies a local branch and its last
// observed full object ID, never a directory or a Git revision expression.
package worktree

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"tapit/internal/platform/fsutil"
	"tapit/protocol/session"
)

var errUnavailable = errors.New("local worktree unavailable")

func canonical(path string) string {
	path = fsutil.RegistrationPath(path)
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || filepath.Dir(path) == path || strings.ContainsAny(path, "\r\n\x00") {
		return ""
	}
	resolved, e := filepath.EvalSymlinks(path)
	if e != nil || resolved != path {
		return ""
	}
	return path
}

type buffer struct{ b bytes.Buffer }

func (w *buffer) Write(p []byte) (int, error) {
	if w.b.Len()+len(p) > 128<<10 {
		return 0, errUnavailable
	}
	return w.b.Write(p)
}

// Never inherit a parent process' project, hooks, credential helpers or
// alternate index. Do not fetch a partial clone's missing objects.
func git(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	base := []string{"--no-pager", "--no-optional-locks", "--literal-pathspecs", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=" + os.DevNull, "-c", "submodule.recurse=false"}
	cmd := exec.CommandContext(ctx, "git", append(base, args...)...)
	cmd.Dir = dir
	cmd.Env = append([]string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_ATTR_NOSYSTEM=1", "GIT_NO_REPLACE_OBJECTS=1", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=", "GIT_NO_LAZY_FETCH=1", "LC_ALL=C"}, env...)
	cmd.WaitDelay = time.Second
	out := new(buffer)
	cmd.Stdout = out
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errUnavailable
	}
	return strings.TrimSuffix(out.b.String(), "\n"), nil
}

func primary(ctx context.Context, root string) (string, error) {
	root = canonical(root)
	if root == "" {
		return "", errUnavailable
	}
	marker := filepath.Join(root, ".git")
	if st, err := os.Lstat(marker); err != nil || !st.IsDir() {
		return "", errUnavailable
	}
	paths, err := git(ctx, root, nil, "rev-parse", "--show-toplevel", "--absolute-git-dir", "--path-format=absolute", "--git-common-dir")
	rows := strings.Split(paths, "\n")
	if err != nil || len(rows) != 3 || canonical(rows[0]) != root || canonical(rows[1]) != marker || canonical(rows[2]) != marker {
		return "", errUnavailable
	}
	return root, nil
}

// Inspect lists local heads only. Always put the active branch first, even
// when a large repository has more heads than fit in the mobile picker.
func Inspect(ctx context.Context, root string) (string, []session.Branch, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	root, err := primary(ctx, root)
	if err != nil {
		return "", nil, err
	}
	s, err := git(ctx, root, nil, "for-each-ref", "--count=128", "--sort=refname", "--sort=-HEAD", "--format=%(HEAD)%09%(refname:strip=2)%09%(objectname)%09%(objecttype)%09%(symref)", "refs/heads/")
	if err != nil {
		return "", nil, err
	}
	var current string
	var branches []session.Branch
	for _, line := range strings.Split(s, "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) != 5 || fields[3] != "commit" || fields[4] != "" {
			continue
		}
		b := session.Branch{Name: fields[1], Revision: fields[2]}
		if !b.Valid() {
			continue
		}
		if fields[0] == "*" {
			current = b.Name
		}
		branches = append(branches, b)
	}
	if len(branches) == 0 {
		return "", nil, errUnavailable
	}
	return current, branches, nil
}

// Check re-enumerates the same picker just before dispatch. This also rejects
// expired options, symbolic and remote refs, and branch names with Git magic.
func Check(ctx context.Context, root string, w session.Worktree) error {
	if !w.Valid() {
		return errUnavailable
	}
	_, all, e := Inspect(ctx, root)
	if e != nil {
		return e
	}
	for _, b := range all {
		if b.Name == w.Base && b.Revision == w.Revision {
			return nil
		}
	}
	return errUnavailable
}

func record(dir, name string) string {
	r, e := os.OpenRoot(dir)
	if e != nil {
		return ""
	}
	defer r.Close()
	st, e := r.Lstat(name)
	if e != nil || !st.Mode().IsRegular() || st.Size() > 8192 {
		return ""
	}
	f, e := r.Open(name)
	if e != nil {
		return ""
	}
	defer f.Close()
	now, e := f.Stat()
	if e != nil || !os.SameFile(st, now) || !now.Mode().IsRegular() {
		return ""
	}
	b, e := io.ReadAll(io.LimitReader(f, 8193))
	if e != nil || int64(len(b)) != st.Size() {
		return ""
	}
	return strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r")
}
func resolve(dir, entry string) string {
	if entry == "" {
		return ""
	}
	entry = filepath.FromSlash(entry)
	if !filepath.IsAbs(entry) {
		entry = filepath.Join(dir, entry)
	}
	return canonical(entry)
}

// Check both directions of the Git registration on later reads, when the
// user may already have committed, changed branch, or removed the checkout.
func linkedDir(ctx context.Context, root, child string) (string, error) {
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	root, child = canonical(root), canonical(child)
	if root == "" || child == "" || root == child {
		return "", errUnavailable
	}
	common := filepath.Join(root, ".git")
	marker, ok := strings.CutPrefix(record(child, ".git"), "gitdir: ")
	if !ok {
		return "", errUnavailable
	}
	admin := resolve(child, marker)
	if admin == "" || filepath.Dir(admin) != filepath.Join(common, "worktrees") ||
		resolve(admin, record(admin, "commondir")) != common ||
		resolve(admin, record(admin, "gitdir")) != filepath.Join(child, ".git") {
		return "", errUnavailable
	}
	return admin, nil
}
func Linked(ctx context.Context, root, child string) error {
	_, e := linkedDir(ctx, root, child)
	return e
}

// Verify is for a newly created checkout, before the first message. Distinct
// directory, reciprocal metadata, correct top-level and pinned HEAD must agree.
func Verify(ctx context.Context, root, child string, w session.Worktree) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := Check(ctx, root, w); err != nil {
		return err
	}
	admin, err := linkedDir(ctx, root, child)
	if err != nil {
		return err
	}
	result, e := git(ctx, child, nil, "rev-parse", "--show-toplevel", "--absolute-git-dir", "--path-format=absolute", "--git-common-dir", "--verify", "HEAD")
	rows := strings.Split(result, "\n")
	if e != nil || len(rows) != 4 || canonical(rows[0]) != canonical(child) || canonical(rows[1]) != admin ||
		canonical(rows[2]) != filepath.Join(canonical(root), ".git") || rows[3] != w.Revision {
		return errUnavailable
	}
	return nil
}

// VerifyDetached additionally prevents a host from switching an isolated
// checkout to a local branch between creation and first message dispatch.
func VerifyDetached(ctx context.Context, root, child string, w session.Worktree) error {
	if err := Verify(ctx, root, child, w); err != nil {
		return err
	}
	admin, err := linkedDir(ctx, root, child)
	if err != nil || record(admin, "HEAD") != w.Revision {
		return errUnavailable
	}
	return nil
}

// Create is used only for a host that can bind an existing directory but
// cannot itself create a checkout. Never check out over an existing folder.
// Populate files with a clean repository config so local filter commands and
// project setup scripts cannot run as a side effect of choosing a branch.
func Create(ctx context.Context, root string, w session.Worktree) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := Check(ctx, root, w); err != nil {
		return "", err
	}
	root = canonical(root)
	if root == "" {
		return "", errUnavailable
	}
	var suffix [6]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", err
	}
	child := root + "-tapit-" + hex.EncodeToString(suffix[:])
	if err := os.Mkdir(child, 0700); err != nil {
		return "", errUnavailable
	}
	// Only remove an empty, unregistered directory. A partially initialized
	// checkout is retained for inspection, never recursively removed.
	if _, e := git(ctx, root, nil, "worktree", "add", "--no-checkout", "--detach", "--", child, w.Revision); e != nil {
		_ = os.Remove(child)
		return "", e
	}
	admin, err := linkedDir(ctx, root, child)
	if err != nil {
		return "", err
	}
	objects := filepath.Join(root, ".git", "objects")
	if canonical(objects) != objects {
		return "", errUnavailable
	}
	empty, err := os.MkdirTemp("", "tapit-checkout-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(empty)
	format := "sha1"
	if len(w.Revision) == 64 {
		format = "sha256"
	}
	if _, err = git(ctx, empty, nil, "init", "--quiet", "--template=", "--object-format="+format); err != nil {
		return "", err
	}
	env := []string{"GIT_DIR=" + filepath.Join(empty, ".git"), "GIT_WORK_TREE=" + child, "GIT_INDEX_FILE=" + filepath.Join(admin, "index"), "GIT_OBJECT_DIRECTORY=" + objects}
	if _, err = git(ctx, child, env, "read-tree", w.Revision); err != nil {
		return "", err
	}
	if _, err = git(ctx, child, env, "checkout-index", "--all"); err != nil {
		return "", err
	}
	if err = VerifyDetached(ctx, root, child, w); err != nil {
		return "", err
	}
	return child, nil
}
