package cc

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"tapit/protocol/session"
)

const cliProjectPrefix = "cli-"
const cliStateDir = "cli-sessions"

func isCLI(id string) bool {
	s, ok := strings.CutPrefix(id, "cli_")
	u, err := uuid.Parse(s)
	return ok && err == nil && u.Version() == 4 && u.String() == s
}

func configureCLI(cfg *settings, home string) error {
	name, err := exec.LookPath("claude")
	if err != nil || !filepath.IsAbs(name) {
		return errors.New("CC CLI requires an installed claude executable")
	}
	path, err := filepath.EvalSymlinks(name)
	if err != nil {
		return errInactive
	}
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0111 == 0 || fileID(st) == "" {
		return errInactive
	}
	cfg.CLIBinaryID = fileID(st)
	found := false
	for i, p := range cfg.Projects {
		if p.ID == session.GeneralProject {
			continue
		}
		if strings.HasPrefix(path, p.Path+string(os.PathSeparator)) {
			return errors.New("choose a trusted Claude Code installation outside project directories")
		}
		identity := editRootID(p.Path, home)
		if identity == "" {
			return errors.New("--cli-create requires a dedicated local --project outside Tapit data")
		}
		cfg.Projects[i].CLIIdentity = identity
		found = true
	}
	if !found {
		return errors.New("--cli-create requires an explicit --project")
	}
	cfg.CLIPath = path
	return nil
}

func (b *bridge) cliProject(id string) (project, bool) {
	name, ok := strings.CutPrefix(id, cliProjectPrefix)
	p, found := b.project(name)
	if !ok || !found || name == session.GeneralProject || b.cfg.CLIPath == "" || p.CLIIdentity == "" || !filepath.IsAbs(b.cfg.CLIPath) {
		return project{}, false
	}
	p.ID = id
	return p, true
}
func (b *bridge) cliValid(p project) bool {
	root := filepath.Dir(b.cfg.Socket)
	st, err := os.Lstat(filepath.Join(root, "enabled"))
	if err != nil || !st.Mode().IsRegular() || p.CLIIdentity == "" || editRootID(p.Path, filepath.Dir(root)) != p.CLIIdentity {
		return false
	}
	file, err := os.Lstat(b.cfg.CLIPath)
	return err == nil && file.Mode().IsRegular() && file.Mode().Perm()&0111 != 0 && b.cfg.CLIBinaryID != "" && fileID(file) == b.cfg.CLIBinaryID && b.cli.registration != nil && os.SameFile(st, b.cli.registration)
}

// The directory contains only IDs minted for this connection. Titles and
// transcript contents are never persisted by Tapit, including on a restart.
func (b *bridge) readIndex() {
	if b.cfg.CLIPath == "" {
		return
	}
	b.cli = cliPool{saved: map[string]session.Info{}, running: map[string]*cliRun{}, offers: map[string]*picker{}}
	b.cli.registration, _ = os.Lstat(filepath.Join(filepath.Dir(b.cfg.Socket), "enabled"))
	root := filepath.Join(filepath.Dir(b.cfg.Socket), cliStateDir)
	d, err := os.Lstat(root)
	if err != nil || !d.IsDir() || d.Mode().Perm()&0077 != 0 {
		return
	}
	files, _ := os.ReadDir(root)
	for _, f := range files {
		id := f.Name()
		if !isCLI(id) {
			continue
		}
		st, err := f.Info()
		if err != nil || !st.Mode().IsRegular() || !singleLink(st) || st.Size() > 96 || st.Mode().Perm()&0077 != 0 {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(root, id))
		p, ok := b.cliProject(string(raw))
		if err != nil || !ok {
			continue
		}
		info := session.Info{ID: id, Project: p.ID, Title: "Claude Code CLI · " + id[len(id)-6:]}
		b.cli.saved[id] = info
		b.created[id] = p.ID
		b.insert(info)
	}
}
func removeIndex(root string) error {
	root = filepath.Join(root, cliStateDir)
	d, err := os.Lstat(root)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil || !d.IsDir() {
		return errInactive
	}
	files, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, f := range files {
		if !isCLI(strings.TrimSuffix(f.Name(), waitingSuffix)) || !f.Type().IsRegular() {
			return errInactive
		}
		if strings.HasSuffix(f.Name(), waitingSuffix) {
			st, err := f.Info()
			if err != nil || !markerFile(st) {
				return errInactive
			}
		}
		if err = os.Remove(filepath.Join(root, f.Name())); err != nil {
			return err
		}
	}
	return os.Remove(root)
}
func (b *bridge) remember(info session.Info) error {
	root := filepath.Join(filepath.Dir(b.cfg.Socket), cliStateDir)
	if err := os.Mkdir(root, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	st, err := os.Lstat(root)
	if err != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return errInactive
	}
	f, err := os.OpenFile(filepath.Join(root, info.ID), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = io.WriteString(f, info.Project)
	return errors.Join(err, f.Close())
}

// A zero-length marker outlives a worker that disappears while waiting.
// It contains no input, approval ID or decision and cannot grant anything.
// The next --resume can only offer a fresh user-initiated continuation.
const waitingSuffix = ".waiting"

func (b *bridge) cliMarker(id string, create bool) (os.FileInfo, error) {
	if !isCLI(id) {
		return nil, errInactive
	}
	var current os.FileInfo
	err := withPendingDir(filepath.Join(filepath.Dir(b.cfg.Socket), cliStateDir), func(root *os.Root, _ *os.File) error {
		name := id + waitingSuffix
		if create {
			f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				return err
			}
			current, err = f.Stat()
			if err = errors.Join(err, f.Close()); err != nil {
				return err
			}
		}
		st, err := root.Lstat(name)
		if !create && os.IsNotExist(err) {
			return nil
		}
		if err != nil || !markerFile(st) || current != nil && !os.SameFile(st, current) {
			return errInactive
		}
		current = st
		return nil
	})
	return current, err
}

// Call outside the bridge lock after reserving the exact binding. The
// captured marker must still refer to the same private inode.
func (b *bridge) removeCLIMarker(id string, held os.FileInfo) bool {
	if !isCLI(id) || held == nil {
		return false
	}
	err := withPendingDir(filepath.Join(filepath.Dir(b.cfg.Socket), cliStateDir), func(root *os.Root, _ *os.File) error {
		name := id + waitingSuffix
		st, err := root.Lstat(name)
		if err != nil || !markerFile(st) || !os.SameFile(held, st) {
			return errInactive
		}
		return root.Remove(name)
	})
	return err == nil
}
