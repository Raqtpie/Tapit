package agy

import (
	"database/sql"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/google/uuid"

	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

func TestSelectorAndInstallRollback(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS installer")
	}
	// Do not invoke an installed AGY. The stub only writes to its test HOME.
	root, err := os.MkdirTemp("/private/tmp", "tapit-adapter-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	t.Setenv("HOME", root)
	tools := filepath.Join(root, "bin")
	if err := os.Mkdir(tools, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", tools)
	base := filepath.Join(root, ".gemini")
	index := filepath.Join(base, "antigravity", "conversation_summaries.db")
	if err := os.MkdirAll(filepath.Dir(index), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", index)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec("CREATE TABLE conversation_summaries(conversation_id TEXT,title TEXT,nesting_depth INTEGER,source TEXT)")
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	for _, v := range []string{id, uuid.NewString()} {
		if _, err = db.Exec("INSERT INTO conversation_summaries VALUES(?, 'same',0,'')", v); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = selectChat(t.Context(), base, "same"); err == nil {
		t.Fatal("ambiguous title accepted")
	}
	a := &Adapter{Home: root, Session: id}
	stub := `#!/bin/sh
set -eu
test "$1" = plugin
plug="$HOME/.gemini/config/plugins/tapit-link"
case "$2" in
install)
 /bin/mkdir -p "$plug"
 /bin/cp "$3/tapit-owner" "$plug/tapit-owner"
 exit 3 ;;
disable) exit 0 ;;
uninstall)
 /bin/unlink "$plug/tapit-owner"
 /bin/rmdir "$plug"
 echo done >"$HOME/cleaned" ;;
*) exit 5 ;;
esac
`
	if err = os.WriteFile(filepath.Join(tools, "agy"), []byte(stub), 0700); err != nil {
		t.Fatal(err)
	}
	if err = a.Install(t.Context()); err == nil || !strings.Contains(err.Error(), "install") {
		t.Fatal("missing failure", err)
	}
	if _, err = os.Stat(filepath.Join(root, "cleaned")); err != nil {
		t.Fatal("installer left partial plugin", err)
	}
	if _, err = os.Stat(a.root()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("active binding left behind")
	}
	if err = os.MkdirAll(installedAt(base), 0700); err != nil {
		t.Fatal(err)
	}
	if a.Install(t.Context()) == nil || a.Uninstall(t.Context()) == nil {
		t.Fatal("unowned plugin not protected")
	}
}

func TestClientScope(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("macOS plugin socket")
	}
	dir, err := os.MkdirTemp("/tmp", "tapit-client-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	p := filepath.Join(dir, "test.sock")
	ln, err := net.Listen("unix", p)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	c := &Client{sessionID: "scope", socket: p}
	defer ln.Close()
	if err = c.Send(ctx, message.Send{SessionID: "foreign", Text: "x"}); !errors.Is(err, ErrUnavailable) {
		t.Fatal("wrong target accepted")
	}
	if err = c.Stop(ctx, session.Stop{Target: session.Target{SessionID: "other", TurnID: "this"}}); !errors.Is(err, ErrUnavailable) {
		t.Fatal("wrong stop")
	}
	if err = c.Decide(ctx, approval.Decision{Ref: approval.Ref{SessionID: "other"}}); !errors.Is(err, ErrUnavailable) {
		t.Fatal("wrong approval")
	}
}
