package daemon

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"tapit/internal/platform/fsutil"
	"tapit/protocol/attachment"
	"tapit/protocol/textsafe"
)

const uploadLifetime = 24 * time.Hour

// No agent session or device identifiers are used in the cache layout.
// Each file gets a private directory, including files with identical names.
type cachedUpload struct{ path, id string }

func safeUploadPath(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsAny(s, "\u2028\u2029") && !strings.ContainsFunc(s, textsafe.Unsafe)
}

func uploadCache(create bool) string {
	base, err := os.UserCacheDir()
	if err != nil || !filepath.IsAbs(base) || !safeUploadPath(base) {
		return ""
	}
	if create && os.MkdirAll(base, 0700) != nil {
		return ""
	}
	base, err = filepath.EvalSymlinks(base)
	if err != nil || !safeUploadPath(base) {
		return ""
	}
	for _, part := range []string{"Tapit", "uploads"} {
		base = filepath.Join(base, part)
		if create {
			if err := os.Mkdir(base, 0700); err != nil && !os.IsExist(err) {
				return ""
			}
		}
		info, err := os.Lstat(base)
		// A shared app cache may be listable. Only this user's account can
		// write into it, and uploads themselves always remain private.
		if err != nil || !info.IsDir() || runtime.GOOS != "windows" && (info.Mode().Perm()&0022 != 0 ||
			part == "uploads" && info.Mode().Perm()&0077 != 0) {
			return ""
		}
	}
	return base
}

func newUpload(name string) (cachedUpload, *os.File) {
	base := uploadCache(true)
	if base == "" || !filepath.IsLocal(name) || name != filepath.Base(name) || !safeUploadPath(name) {
		return cachedUpload{}, nil
	}
	var token [16]byte
	rand.Read(token[:])
	dir := filepath.Join(base, hex.EncodeToString(token[:]))
	if os.Mkdir(dir, 0700) != nil {
		return cachedUpload{}, nil
	}
	data := filepath.Join(dir, "data")
	if os.Mkdir(data, 0700) != nil {
		_ = os.Remove(dir)
		return cachedUpload{}, nil
	}
	path := filepath.Join(data, name)
	fd, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err == nil {
		id, ok := fsutil.IdentityFile(fd)
		c := cachedUpload{path: path, id: id.ID()}
		if ok && id.SingleLink() && newMarker(c.marker()+".pending", nil) {
			return c, fd
		}
		_ = fd.Close()
		_ = os.Remove(path)
	}
	_ = os.Remove(data)
	_ = os.Remove(dir)
	return cachedUpload{}, nil
}

func newMarker(path string, payload []byte) bool {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return false
	}
	_, err = f.Write(payload)
	if f.Close() != nil || err != nil {
		_ = os.Remove(path)
		return false
	}
	return true
}

// A marker is scoped to this random slot and the payload inode. It stores
// neither the original name nor paths to follow on a later daemon startup.
func (c cachedUpload) marker() string {
	dir := filepath.Dir(filepath.Dir(c.path))
	sum := sha256.Sum256([]byte(filepath.Base(dir) + " " + c.id))
	return filepath.Join(dir, ".tapit-"+hex.EncodeToString(sum[:]))
}

// Do not recursively remove user files if a directory was repurposed.
func (c cachedUpload) remove() {
	id, ok := fileIdentity(c.path)
	if !ok || id.ID() != c.id {
		return
	}
	data := filepath.Dir(c.path)
	dir := filepath.Dir(data)
	if os.Remove(c.path) == nil {
		_ = os.Remove(c.marker())
		_ = os.Remove(c.marker() + ".pending")
		_ = os.Remove(data)
		_ = os.Remove(dir)
	}
}

func cleanUploads(ctx context.Context, now time.Time) {
	base := uploadCache(false)
	if base == "" {
		return
	}
	dirs, err := os.ReadDir(base)
	if err != nil {
		return
	}
	for _, entry := range dirs {
		if ctx.Err() != nil {
			return
		}
		if !entry.IsDir() || !attachment.ID(entry.Name()) {
			continue
		}
		data := filepath.Join(base, entry.Name(), "data")
		info, err := os.Lstat(data)
		if err != nil || !info.IsDir() {
			continue
		}
		children, err := os.ReadDir(data)
		if err != nil || len(children) != 1 {
			continue
		}
		path := filepath.Join(data, children[0].Name())
		id, ok := fileIdentity(path)
		if !ok {
			continue
		}
		c := cachedUpload{path: path, id: id.ID()}
		marker, err := os.Lstat(c.marker())
		// A crashed process cannot run its normal disconnect cleanup.
		if os.IsNotExist(err) {
			marker, err = os.Lstat(c.marker() + ".pending")
		}
		if err == nil && marker.Mode().IsRegular() && (marker.Size() == 0 || marker.Size() == imageMarkerSize) && now.Sub(marker.ModTime()) >= uploadLifetime {
			c.remove()
		}
	}
}

func sweepUploadCache(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()
	for {
		cleanUploads(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
