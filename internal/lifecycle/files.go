// Package lifecycle manages only explicitly owned Tapit artifacts.
package lifecycle

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
)

var ErrForeign = errors.New("unrecognized, modified or unsafe Tapit installation; left unchanged")

func Regular(path string) error {
	s, e := os.Lstat(path)
	if e != nil {
		return e
	}
	if !s.Mode().IsRegular() || runtime.GOOS != "windows" && s.Mode().Perm()&0022 != 0 {
		return ErrForeign
	}
	return nil
}

func Digest(path string) (string, error) {
	if err := Regular(path); err != nil {
		return "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func Copy(dst, src, want string) error {
	if err := Regular(src); err != nil {
		return err
	}
	r, err := os.Open(src)
	if err != nil {
		return err
	}
	defer r.Close()
	w, err := os.OpenFile(dst, os.O_EXCL|os.O_WRONLY|os.O_CREATE, 0700)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(w, h), r)
	err = errors.Join(err, w.Sync(), w.Close())
	if err == nil && hex.EncodeToString(h.Sum(nil)) != want {
		err = errors.New("Tapit SHA-256 mismatch")
	}
	if err != nil {
		_ = os.Remove(dst)
	}
	return err
}

type Change struct {
	Mode os.FileMode
	Path string
	// Empty Before reserves a previously absent name. Empty Source removes it.
	Before string
	Source string
	Digest string
}

type prepared struct {
	Change
	dir string
}

func (p prepared) matches() bool {
	if p.Before == "" {
		_, e := os.Lstat(p.Path)
		return os.IsNotExist(e)
	}
	d, err := Digest(p.Path)
	return err == nil && p.Before == d
}

func (p prepared) install() error {
	if !p.matches() {
		return ErrForeign
	}
	if p.Source == "" {
		return os.Remove(p.Path)
	}
	if p.Before == "" {
		return os.Link(filepath.Join(p.dir, "new"), p.Path)
	}
	return os.Rename(filepath.Join(p.dir, "new"), p.Path)
}

func (p prepared) undo() error {
	if p.Source != "" {
		if d, e := Digest(p.Path); e != nil || d != p.Digest {
			return ErrForeign
		}
		if p.Before == "" {
			return os.Remove(p.Path)
		}
		return os.Rename(filepath.Join(p.dir, "old"), p.Path)
	}
	return os.Link(filepath.Join(p.dir, "old"), p.Path)
}

// Apply prepares every replacement next to its target before changing any
// live path. Each rename is atomic. A failed health check reverts in reverse
// order. If a rollback itself fails, keep the backups for manual recovery.
func Apply(changes []Change, check, afterUndo func() error) (err error) {
	var plan []prepared
	keep := false
	defer func() {
		for _, p := range plan {
			if keep {
				err = errors.Join(err, fmt.Errorf("retained backup at %s", p.dir))
				continue
			}
			_ = os.RemoveAll(p.dir)
		}
	}()
	seen := map[string]bool{}
	for _, c := range changes {
		if !filepath.IsAbs(c.Path) || seen[c.Path] || c.Before == "" && c.Source == "" {
			return ErrForeign
		}
		seen[c.Path] = true
		dir := filepath.Dir(c.Path)
		if f, e := os.Lstat(dir); e != nil || !f.IsDir() {
			return ErrForeign
		}
		tmp, e := os.MkdirTemp(dir, ".tapit-change-")
		if e != nil {
			return e
		}
		p := prepared{c, tmp}
		plan = append(plan, p)
		if !p.matches() {
			return ErrForeign
		}
		if c.Before != "" {
			if e = os.Link(c.Path, filepath.Join(tmp, "old")); e != nil {
				return e
			}
		}
		if c.Source != "" {
			fresh := filepath.Join(tmp, "new")
			if e = Copy(fresh, c.Source, c.Digest); e != nil {
				return e
			}
			if c.Mode != 0 {
				if e = os.Chmod(fresh, c.Mode); e != nil {
					return e
				}
			}
		}
	}
	applied := 0
	for _, p := range plan {
		if err = p.install(); err != nil {
			break
		}
		applied++
	}
	checked := err == nil && check != nil
	if checked {
		err = check()
	}
	if err == nil {
		return nil
	}
	var undo error
	for i := applied - 1; i >= 0; i-- {
		undo = errors.Join(undo, plan[i].undo())
	}
	if checked && afterUndo != nil {
		undo = errors.Join(undo, afterUndo())
	}
	if undo != nil {
		keep = true
		return errors.Join(err, fmt.Errorf("rollback incomplete: %w", undo))
	}
	return err
}
