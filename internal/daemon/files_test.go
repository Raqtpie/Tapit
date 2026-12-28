package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"tapit/protocol/session"
)

type fixtureRead struct{ path string }

func (a *fixtureRead) MayReadFile(_ context.Context, sid, path string) bool {
	return sid == "s" && a.path == path
}

func TestReplyFileIsBoundAndRevisionChecked(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "程序.bin")
	data := make([]byte, session.BlockSize+2)
	data[len(data)-1] = 71
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	var table fileTable
	p := session.Page{SessionID: "s", Entries: []session.Entry{
		{Step: 1, Role: "user", Text: "[me](" + path + ")"},
		{Step: 2, Role: "assistant", Text: "[file](file://" + path + "#L2-L4) [web](https://example.invalid) [bad](file://share/test)"},
	}}
	table.register("cc", &p)
	if len(p.Entries[0].Files) != 0 || len(p.Entries[1].Files) != 1 {
		t.Fatal("invalid candidate")
	}
	a := &fixtureRead{path}
	q := session.FileRead{SessionID: "s", Ref: p.Entries[1].Files[0].ID}
	read := func(table *fileTable, name string, req session.FileRead, want bool) session.FileBlock {
		t.Helper()
		r, ok := table.read(t.Context(), name, a, req)
		if ok != want || ok && !req.Matches(r) {
			t.Fatalf("unexpected read %v", ok)
		}
		return r
	}
	read(&fileTable{}, "cc", q, false)
	read(&table, "codex", q, false)
	bad := q
	bad.SessionID = "b"
	read(&table, "cc", bad, false)
	r := read(&table, "cc", q, true)
	if len(r.Data) != session.BlockSize {
		t.Fatal("bad block")
	}
	q.Version = r.Version
	q.Offset = session.BlockSize
	a.path = ""
	read(&table, "cc", q, false)
	a.path = path
	bad = q
	bad.Version = "invalid"
	read(&table, "cc", bad, false)
	last := read(&table, "cc", q, true)
	if len(last.Data) != 2 || last.Data[1] != 71 {
		t.Fatal("bad last block")
	}
	read(&table, "cc", q, false)
	first := q
	first.Version = ""
	first.Offset = 0
	r = read(&table, "cc", first, true)
	q.Version = r.Version
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	read(&table, "cc", q, false)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path+".old", path); err != nil {
		t.Skip(err)
	}
	read(&table, "cc", first, false)
}

func TestOnlyRenderedLocalFilesObtainReferences(t *testing.T) {
	var table fileTable
	visual := "\ue200visualize\ue202{\"path\":\"/project/stats.html\"}\ue201"
	p := session.Page{SessionID: "s", Entries: []session.Entry{{Step: 1, Role: "assistant", Text: "~~~md\n[example](/demo/a)\n" + visual + "\n~~~\n\n" +
		"`[label](/tmp/c)` [outside](//not-local) [private](/Users/demo/.ssh/key)\n\n" +
		"![Photo](/project/a.png) [open][ref]\n\n[ref]: /project/guide.md\n\n" + visual}}}
	table.register("codex", &p)
	if len(p.Entries[0].Files) != 3 {
		t.Fatalf("unexpected refs %+v", p.Entries[0].Files)
	}
	table.register("agy", &p)
	if len(p.Entries[0].Files) != 2 {
		t.Fatal("foreign directive interpreted")
	}
}

func TestReplyPathPreservesDownloadPolicy(t *testing.T) {
	for _, name := range []string{"/work/src/auth/token.go", "/work/config/token.json", "/work/report.db", "/work/.codex/visualizations/task/a.html", "/work/.gemini/antigravity/brain/task/a.png"} {
		if got := replyPath(name, false); got != name {
			t.Errorf("lost original download path %q", name)
		}
	}
	for _, name := range []string{"/work/.env.prod", "/work/a/%2essh/config", "/work/.docker/a", "/work/key.pem", "/work/.codex/config.toml", "/work/.gemini/token", "/work/.codex/visualizations/.git/config"} {
		if replyPath(name, false) != "" || replyPath("C:"+name, true) != "" {
			t.Errorf("sensitive path accepted %q", name)
		}
	}
}
