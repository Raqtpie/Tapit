//go:build !windows

package cc

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"tapit/internal/lifecycle"
)

func TestTurnSkillFiles(t *testing.T) {
	root := t.TempDir()
	if err := stageTurnSkills(root); err != nil {
		t.Fatal(err)
	}
	want := []string{"skills/effort-medium/SKILL.md", "skills/effort-high/SKILL.md"}
	if !slices.Equal(turnSkillFiles(), want) {
		t.Fatal("expected exactly two fixed skill paths")
	}
	for i, level := range []string{"medium", "high"} {
		file := filepath.Join(root, want[i])
		for name, mode := range map[string]os.FileMode{
			file:                          0600,
			filepath.Dir(file):            0700,
			filepath.Join(root, "skills"): 0700,
		} {
			st, err := os.Lstat(name)
			if err != nil || st.Mode().Perm() != mode || st.Mode()&os.ModeSymlink != 0 {
				t.Fatalf("unexpected permissions on %s: %v", name, err)
			}
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		expected := "---\ndescription: Apply the selected " + level + " effort to one Tapit message.\n" +
			"disable-model-invocation: true\neffort: " + level + "\n---\n$ARGUMENTS[0]\n"
		if string(raw) != expected {
			t.Fatalf("unexpected skill body for %s", level)
		}
	}
}

func TestTurnSkillsCheckBothCachedFiles(t *testing.T) {
	src, cached := t.TempDir(), t.TempDir()
	if err := stageTurnSkills(src); err != nil {
		t.Fatal(err)
	}
	for _, file := range turnSkillFiles() {
		cache := filepath.Join(cached, filepath.Base(filepath.Dir(file)))
		if err := os.CopyFS(cache, os.DirFS(src)); err != nil {
			t.Fatal(err)
		}
		if err := lifecycle.SameFiles(src, cache, turnSkillFiles()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cache, file), []byte("modified"), 0600); err != nil {
			t.Fatal(err)
		}
		if !errors.Is(lifecycle.SameFiles(src, cache, turnSkillFiles()), lifecycle.ErrForeign) {
			t.Fatal("accepted a changed effort skill", file)
		}
	}
}

func TestTurnSkillsRejectExistingTree(t *testing.T) {
	mod, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(mod, "skills")); err != nil {
		t.Fatal(err)
	}
	if err := stageTurnSkills(mod); err == nil {
		t.Fatal("accepted a pre-existing skills path")
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatal("wrote outside the staging tree", err)
	}
}
