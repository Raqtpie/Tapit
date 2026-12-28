package agents_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"tapit/internal/agents"
	"tapit/internal/agents/agy"
	"tapit/internal/agents/cc"
	"tapit/internal/agents/codex"
)

func TestScanIsReadOnly(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	exe := "claude"
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	if err := os.WriteFile(filepath.Join(dir, exe), []byte("not an executable format"), 0700); err != nil {
		t.Fatal(err)
	}
	reg := agents.Registry{agy.New(), cc.New(), codex.New()}
	res := reg.Scan()
	if len(res) != 3 || res[0].Found || !res[1].Found || res[2].Found || !res[1].Implemented || !res[2].Implemented {
		t.Fatalf("%+v", res)
	}
	for _, a := range reg {
		if !errors.Is(a.Install(t.Context()), agents.ErrNotImplemented) {
			t.Fatal("unexpected install")
		}
		if !errors.Is(a.Uninstall(t.Context()), agents.ErrNotImplemented) {
			t.Fatal("unexpected uninstall")
		}
		if v, err := a.Open(t.Context()); v != nil || !errors.Is(err, agents.ErrNotImplemented) {
			t.Fatal("unexpected open")
		}
	}
}
