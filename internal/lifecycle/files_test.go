package lifecycle

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func fixture(t *testing.T, dir, name, value string) (string, string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
	h, e := Digest(p)
	if e != nil {
		t.Fatal(e)
	}
	return p, h
}
func TestDeploymentChecksAndRollsBack(t *testing.T) {
	d := t.TempDir()
	p, a := fixture(t, d, "daemon", "old")
	q, b := fixture(t, d, "cli", "old-cli")
	src, h := fixture(t, d, "candidate", "new")
	changes := []Change{{Path: p, Before: a, Source: src, Digest: h}, {Path: q, Before: b, Source: src, Digest: h}}
	called := false
	health := errors.New("simulated launch failure")
	if e := Apply(changes, func() error {
		for _, path := range []string{p, q} {
			if x, e := Digest(path); e != nil || x != h {
				t.Fatal("not activated", path)
			}
		}
		return health
	}, func() error {
		called = true
		for path, want := range map[string]string{p: a, q: b} {
			if x, e := Digest(path); e != nil || x != want {
				t.Fatal("not restored", path)
			}
		}
		return nil
	}); !errors.Is(e, health) || !called {
		t.Fatal(e)
	}
	changes[1].Before = h
	if e := Apply(changes, nil, nil); !errors.Is(e, ErrForeign) {
		t.Fatal(e)
	}
	if got, _ := Digest(p); got != a {
		t.Fatal("preflight changed first file")
	}
	if rows, _ := os.ReadDir(d); len(rows) != 3 {
		t.Fatal("unexpected leftovers")
	}
}
func TestSourceVerification(t *testing.T) {
	p, d := fixture(t, t.TempDir(), "candidate", "test-artifact")
	check := func(_ context.Context, src string) error {
		if src == p {
			t.Fatal("reused original pathname")
		}
		got, err := Digest(src)
		if err != nil || got != d {
			t.Fatal("executed unverified file")
		}
		return nil
	}
	if err := VerifiedSource(t.Context(), p, strings.Repeat("0", 64), check); err == nil {
		t.Fatal("wrong hash")
	}
	if err := VerifiedSource(t.Context(), p, d, check); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if e := os.Symlink(p, p+".link"); e != nil {
			t.Fatal(e)
		}
		if err := VerifiedSource(t.Context(), p+".link", d, check); err == nil {
			t.Fatal("followed symlink")
		}
	}
}
func TestLock(t *testing.T) {
	p := t.TempDir()
	unlock, e := Lock(p)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = Lock(p); e == nil {
		t.Fatal("concurrent maintenance")
	}
	unlock()
	second, e := Lock(p)
	if e != nil {
		t.Fatal(e)
	}
	second()
}
