package lifecycle

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"tapit/internal/release"
)

// Only paths from the embedded package are inspected. Never recursively
// replace a user's marketplace or rewrite ownership / authorization data.
func File(root, name string) (string, error) {
	if !filepath.IsLocal(name) {
		return "", ErrForeign
	}
	path := filepath.Join(root, name)
	for p := filepath.Dir(path); ; p = filepath.Dir(p) {
		s, e := os.Lstat(p)
		if e != nil || !s.IsDir() || s.Mode().Perm()&0022 != 0 {
			return "", ErrForeign
		}
		if p == root {
			break
		}
		if filepath.Dir(p) == p {
			return "", ErrForeign
		}
	}
	if e := Regular(path); e != nil {
		return "", e
	}
	return path, nil
}
func PluginVersion(root, name, want string) (string, error) {
	f, e := File(root, name)
	if e != nil {
		return "", e
	}
	var info struct{ Name, Version string }
	b, e := os.ReadFile(f)
	if e != nil || json.Unmarshal(b, &info) != nil || info.Name != want || !release.Validate(info.Version) || strings.ContainsAny(info.Version, "/\\") {
		return "", ErrForeign
	}
	return info.Version, nil
}
func SameFiles(a, b string, names []string) error {
	for _, name := range names {
		fa, err := File(a, name)
		if err != nil {
			return err
		}
		fb, err := File(b, name)
		if err != nil {
			return err
		}
		x, err := Digest(fa)
		if err != nil {
			return err
		}
		y, err := Digest(fb)
		if err != nil || x != y {
			return ErrForeign
		}
	}
	return nil
}
func PluginFiles(dst, src string, names []string) ([]Change, error) {
	var changes []Change
	for _, name := range names {
		path, e := File(dst, name)
		if e != nil {
			return nil, e
		}
		source, e := File(src, name)
		if e != nil {
			return nil, e
		}
		before, e := Digest(path)
		if e != nil {
			return nil, e
		}
		after, e := Digest(source)
		if e != nil {
			return nil, e
		}
		if before != after {
			changes = append(changes, Change{Path: path, Before: before, Source: source, Digest: after, Mode: 0600})
		}
	}
	return changes, nil
}
