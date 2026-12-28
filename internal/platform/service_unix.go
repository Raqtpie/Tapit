//go:build darwin || linux

package platform

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

func validListener(listen string) bool {
	ip, err := netip.ParseAddrPort(listen)
	return err == nil && ip.Addr().IsLoopback() && ip.Port() != 0
}

func private(path string, dir bool) bool {
	s, err := os.Lstat(path)
	if err != nil || s.Mode().Perm()&0077 != 0 {
		return false
	}
	info, ok := s.Sys().(*syscall.Stat_t)
	return ok && int(info.Uid) == os.Geteuid() && (dir && s.IsDir() || !dir && s.Mode().IsRegular() && info.Nlink == 1)
}

func writeNew(path string, mode os.FileMode, src io.Reader) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, src)
	err = errors.Join(err, f.Close())
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}

// Keep the deployed binary independent from the invoking CLI. The manifest
// is published last and no existing file may be overwritten during setup.
func stageService(home, dir, exe, manifestPath string, manifest []byte) error {
	if len(manifest) == 0 {
		return errForeign
	}
	if !private(home, true) {
		return errors.New("use a private Tapit home (0700)")
	}
	if err := os.MkdirAll(filepath.Dir(manifestPath), 0700); err != nil {
		return err
	}
	src, err := os.Executable()
	if err != nil {
		return err
	}
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	if err = os.Mkdir(dir, 0700); err != nil {
		return err
	}
	if err = writeNew(exe, 0700, f); err != nil {
		_ = os.Remove(dir)
		return err
	}
	if err = writeNew(manifestPath, 0600, bytes.NewReader(manifest)); err != nil {
		_ = os.Remove(exe)
		_ = os.Remove(dir)
	}
	return err
}

func removeService(manifestPath, exe, dir string) error {
	if _, err := os.Lstat(exe); !os.IsNotExist(err) && !private(exe, false) {
		return errForeign
	}
	if err := os.Remove(manifestPath); err != nil {
		return err
	}
	if err := os.Remove(exe); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.Remove(dir)
}

// No shell and no pager. Only an explicit Logs call provides an output writer.
func serviceCommand(parent context.Context, out io.Writer, path string, args ...string) error {
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Stdout = out
	err := cmd.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}
