package workdiff

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"tapit/internal/platform/fsutil"
)

type repo struct {
	*project
	ctx                context.Context
	env                []string
	temp, branch, base string
	branchBase         bool
}

type output struct {
	bytes.Buffer
	limit int
}

func (b *output) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.Len() {
		return 0, errUnavailable
	}
	return b.Buffer.Write(p)
}

func (r *repo) git(limit int, args ...string) (string, error) {
	params := []string{"--no-pager", "--no-optional-locks", "--literal-pathspecs", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=" + os.DevNull}
	cmd := exec.CommandContext(r.ctx, "git", append(params, args...)...)
	cmd.Dir = r.root
	cmd.Env = r.env
	cmd.WaitDelay = time.Second
	buf := &output{limit: limit}
	// Avoid exposing bytes.Buffer.ReadFrom, which would bypass Write's cap.
	cmd.Stdout = struct{ io.Writer }{buf}
	if err := cmd.Run(); err != nil {
		if err := r.ctx.Err(); err != nil {
			return "", err
		}
		if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == 1 {
			return "", os.ErrNotExist
		}
		return "", errUnavailable
	}
	return buf.String(), nil
}

func (r *repo) line(args ...string) string {
	v, err := r.git(8192, args...)
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(v, "\n")
}

func (r *repo) close() {
	if r.temp != "" {
		_ = os.RemoveAll(r.temp)
	}
}

var objectName = regexp.MustCompile(`^(?:[a-f0-9]{40}|[a-f0-9]{64})$`)

// Query only repository/ref metadata in the real Git directory. Even
// --no-ext-diff and --no-textconv do not disable .gitattributes clean
// filters. Use a private, empty Git directory for all worktree operations,
// with only the repository's object store and index mounted by path.
func openRepo(ctx context.Context, p *project, wantBranch bool) (*repo, error) {
	r := &repo{project: p, ctx: ctx, env: []string{
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_ATTR_NOSYSTEM=1",
		"GIT_NO_REPLACE_OBJECTS=1", "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0",
		"GIT_ALLOW_PROTOCOL=", "GIT_NO_LAZY_FETCH=1", "LC_ALL=C",
	}}
	discovery, err := r.git(32768, "rev-parse", "--show-toplevel", "--absolute-git-dir", "--path-format=absolute", "--git-common-dir", "--show-object-format")
	if err != nil {
		return nil, errUnavailable
	}
	fields := strings.Split(strings.TrimSuffix(discovery, "\n"), "\n")
	if len(fields) != 4 {
		return nil, errUnavailable
	}
	top, gitdir, common := canonical(fields[0]), canonical(fields[1]), canonical(fields[2])
	if !p.bound(top, gitdir, common) {
		return nil, errUnavailable
	}
	head, err := r.git(256, "rev-parse", "--verify", "--quiet", "HEAD")
	head = strings.TrimSuffix(head, "\n")
	ref := r.line("symbolic-ref", "-q", "HEAD")
	branch, hasBranch := strings.CutPrefix(ref, "refs/heads/")
	if hasBranch && len(branch) <= 256 && SafePath(branch) {
		r.branch = branch
	}
	unborn := err == os.ErrNotExist && hasBranch
	if !unborn && (err != nil || !objectName.MatchString(head)) {
		return nil, errUnavailable
	}
	target := ""
	if wantBranch && !unborn && r.branch != "" {
		target = r.defaultTip()
	}
	if err := r.isolate(top, gitdir, common, fields[3]); err != nil {
		r.close()
		return nil, errUnavailable
	}
	r.base = head
	if unborn {
		r.base = r.line("hash-object", "-t", "tree", "--stdin")
		if !objectName.MatchString(r.base) {
			r.close()
			return nil, errUnavailable
		}
	} else if objectName.MatchString(target) {
		// Criss-cross histories can have several equally valid merge bases.
		// An ambiguous, missing or inaccessible tip narrows to the workspace.
		base := r.line("merge-base", "--all", head, target)
		if objectName.MatchString(base) {
			r.branchBase = true
			r.base = base
		}
	}
	return r, nil
}

func canonical(path string) string {
	path = fsutil.RegistrationPath(path)
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(path); err != nil || path != resolved {
		return ""
	}
	return path
}

// Refuse redirected GIT_DIR/core.worktree and arbitrary gitfiles. A linked
// worktree must have the reciprocal gitdir marker in its own metadata.
func (p *project) bound(top, gitdir, common string) bool {
	if top == "" || gitdir == "" || common == "" {
		return false
	}
	rel, err := filepath.Rel(top, p.root)
	if err != nil || !filepath.IsLocal(rel) {
		return false
	}
	marker := filepath.Join(top, ".git")
	if gitdir == common {
		return gitdir == marker
	}
	if filepath.Dir(gitdir) != filepath.Join(common, "worktrees") {
		return false
	}
	st, err := os.Lstat(marker)
	if err != nil || !st.Mode().IsRegular() {
		return false
	}
	back := filepath.Join(gitdir, "gitdir")
	st, err = os.Lstat(back)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 8192 {
		return false
	}
	data, err := os.ReadFile(back)
	return err == nil && canonical(strings.TrimSuffix(string(data), "\n")) == marker
}

func (r *repo) isolate(top, gitdir, common, format string) error {
	objects := filepath.Join(common, "objects")
	index := filepath.Join(gitdir, "index")
	if canonical(objects) == "" {
		return errUnavailable
	}
	if st, err := os.Lstat(index); err == nil {
		if !st.Mode().IsRegular() {
			return errUnavailable
		}
	} else if !os.IsNotExist(err) {
		return errUnavailable
	}
	var err error
	r.temp, err = os.MkdirTemp("", "tapit-workdiff-")
	if err != nil {
		return err
	}
	if err = os.Mkdir(filepath.Join(r.temp, "refs"), 0700); err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(r.temp, "HEAD"), []byte("ref: refs/heads/unused\n"), 0600); err != nil {
		return err
	}
	switch format {
	case "sha1":
	case "sha256":
		if err = os.WriteFile(filepath.Join(r.temp, "config"), []byte("[core]\nrepositoryformatversion = 1\n[extensions]\nobjectformat = sha256\n"), 0600); err != nil {
			return err
		}
	default:
		return errUnavailable
	}
	r.env = append(r.env, "GIT_DIR="+r.temp, "GIT_WORK_TREE="+top, "GIT_OBJECT_DIRECTORY="+objects, "GIT_INDEX_FILE="+index)
	if exclude := canonical(filepath.Join(common, "info", "exclude")); exclude != "" {
		r.env = append(r.env, "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=core.excludesFile", "GIT_CONFIG_VALUE_0="+exclude)
	}
	return nil
}

// Never use the current branch's upstream as a surrogate default. It often
// points to the feature branch itself. No remote lookup or fetch is needed.
func (r *repo) defaultTip() string {
	if ref := r.line("symbolic-ref", "-q", "refs/remotes/origin/HEAD"); ref != "" {
		name, ok := strings.CutPrefix(ref, "refs/remotes/origin/")
		if !ok || name == r.branch {
			return ""
		}
		return r.line("rev-parse", "--verify", "--quiet", "refs/remotes/origin/HEAD")
	}
	main := r.line("rev-parse", "--verify", "--quiet", "refs/heads/main")
	master := r.line("rev-parse", "--verify", "--quiet", "refs/heads/master")
	if main != "" && master == "" && r.branch != "main" {
		return main
	}
	if master != "" && main == "" && r.branch != "master" {
		return master
	}
	return ""
}
