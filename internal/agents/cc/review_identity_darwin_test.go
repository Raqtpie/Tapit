package cc

import (
	"os"
	"syscall"
	"testing"
)

func TestReviewIdentityStableOnRead(t *testing.T) {
	f := newNativeFixture(t, "Write")
	if err := os.WriteFile(f.request.File, []byte("base"), 0600); err != nil {
		t.Fatal(err)
	}
	target := f.b.review(f.mod.Project, f.mod.Path, f.mod.Content, false)
	v := f.mod
	v.Review = &reviewReport{}
	initial, err := f.b.prepareGuard(v, target)
	if err != nil {
		t.Fatal(err)
	}
	v.Review.Token = initial.token
	// Changing this stat snapshot, rather than calling Chtimes, models
	// an atime-only update without changing the real file's ctime.
	st := target.file.Sys().(*syscall.Stat_t)
	st.Atimespec.Sec++
	a := &challenge{path: v.Path, content: v.Content, target: target}
	if !f.b.unchanged(a, v.Project) {
		t.Fatal("read invalidated a live review")
	}
	if _, err := f.b.prepareGuard(v, target); err != nil {
		t.Fatal("read invalidated a recovered review", err)
	}
	for name, change := range map[string]func(){
		"device": func() { st.Dev++ }, "inode": func() { st.Ino++ }, "mode": func() { st.Mode++ },
		"links": func() { st.Nlink++ }, "size": func() { st.Size++ },
		"mtime": func() { st.Mtimespec.Nsec++ }, "ctime": func() { st.Ctimespec.Nsec++ },
	} {
		base := *st
		change()
		if f.b.unchanged(a, v.Project) {
			t.Fatal("accepted change to", name)
		}
		*st = base
	}
	st.Ctimespec.Nsec++
	if _, err := f.b.prepareGuard(v, target); err == nil {
		t.Fatal("recovered marker accepted a changed revision")
	}
}
