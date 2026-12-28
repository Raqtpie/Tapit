package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"tapit/internal/release"
)

const receiptName = ".tapit-install.json"

type Receipt struct {
	Kind    string `json:"kind"`
	Version string `json:"version"`
	Hash    string `json:"sha256"`
	Profile string `json:"profile"`
}
type Install struct {
	Home, Dir, Path, Source, Version, Hash string
	Existing                               *Receipt
	priorReceipt                           string
}

func Resolve(home, dir, version string, create bool) (*Install, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if dir == "" {
		user, e := os.UserHomeDir()
		if e != nil {
			return nil, e
		}
		dir = filepath.Join(user, ".local", "bin")
		if _, e = os.Lstat(filepath.Join(filepath.Dir(exe), receiptName)); e == nil {
			dir = filepath.Dir(exe)
		}
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if create {
		if err = os.MkdirAll(dir, 0755); err != nil {
			return nil, err
		}
	}
	stat, e := os.Lstat(dir)
	if e != nil || !stat.IsDir() || runtime.GOOS != "windows" && stat.Mode().Perm()&0022 != 0 {
		return nil, ErrForeign
	}
	name := "tapit"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	i := &Install{Home: home, Dir: dir, Path: filepath.Join(dir, name), Source: exe, Version: version}
	i.Hash, err = Digest(exe)
	if err != nil {
		return nil, err
	}
	if !release.Validate(version) {
		return nil, errors.New("invalid CLI release version")
	}
	file := filepath.Join(dir, receiptName)
	hash, err := Digest(file)
	if os.IsNotExist(err) {
		if _, e = os.Lstat(i.Path); !os.IsNotExist(e) {
			return nil, ErrForeign
		}
		if !create {
			return nil, errors.New("no managed installation in the selected directory; use tapit install first")
		}
		return i, nil
	}
	if err != nil {
		return nil, err
	}
	var v Receipt
	raw, err := os.ReadFile(file)
	if err != nil || json.Unmarshal(raw, &v) != nil || v.Kind != "tapit/cli/1" || v.Profile != home || !release.Validate(v.Version) {
		return nil, ErrForeign
	}
	sum, err := Digest(i.Path)
	if err != nil || v.Hash != sum {
		return nil, ErrForeign
	}
	i.Existing = &v
	i.priorReceipt = hash
	return i, nil
}

func (i *Install) Remove() error {
	if i.Existing == nil {
		return ErrForeign
	}
	return Apply([]Change{{Path: i.Path, Before: i.Existing.Hash}, {Path: filepath.Join(i.Dir, receiptName), Before: i.priorReceipt}}, nil, nil)
}

func (i *Install) Update(other []Change, check, afterUndo func() error) error {
	if i.Existing != nil {
		if e := release.CheckUpgrade(i.Existing.Version, i.Version); e != nil {
			return e
		}
	}
	if i.Existing == nil || i.Hash != i.Existing.Hash {
		old := ""
		if i.Existing != nil {
			old = i.Existing.Hash
		}
		b, err := json.Marshal(Receipt{Kind: "tapit/cli/1", Profile: i.Home, Version: i.Version, Hash: i.Hash})
		if err != nil {
			return err
		}
		f, e := os.CreateTemp(i.Dir, ".tapit-receipt-")
		if e != nil {
			return e
		}
		defer os.Remove(f.Name())
		_, e = f.Write(b)
		if e = errors.Join(e, f.Close()); e != nil {
			return e
		}
		hash, e := Digest(f.Name())
		if e != nil {
			return e
		}
		other = append(other, Change{Path: i.Path, Before: old, Source: i.Source, Digest: i.Hash}, Change{Path: filepath.Join(i.Dir, receiptName), Before: i.priorReceipt, Source: f.Name(), Digest: hash, Mode: 0600})
	}
	return Apply(other, check, afterUndo)
}

func (i *Install) CopyChange(path string) (Change, bool, error) {
	h, e := Digest(path)
	if e != nil {
		return Change{}, false, e
	}
	return Change{Path: path, Before: h, Source: i.Source, Digest: i.Hash}, h != i.Hash, nil
}

// VerifiedSource executes only a private staged copy of a caller-supplied
// local release whose digest has already been checked.
func VerifiedSource(ctx context.Context, src, hash string, run func(context.Context, string) error) error {
	if len(hash) != 64 || strings.TrimSpace(src) == "" {
		return errors.New("use --from FILE with --sha256 DIGEST from a trusted release")
	}
	dir, e := os.MkdirTemp("", "tapit-release-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(dir)
	dest := filepath.Join(dir, "tapit")
	if runtime.GOOS == "windows" {
		dest += ".exe"
	}
	if e = Copy(dest, src, strings.ToLower(hash)); e != nil {
		return e
	}
	return run(ctx, dest)
}
