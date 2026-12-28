package approval

import (
	"testing"
	"time"
)

func TestHostLifetime(t *testing.T) {
	start := time.Unix(1800000000, 0)
	r := Request{Ref: Ref{"a", "s", "i", "t", "c"}, Details: &Details{Operation: "command", TargetKind: "project", Target: "Lab", Content: "echo ok", Negative: "decline", AllowSession: true}}
	if r.Valid() || r.ActiveAt(start.UnixMilli()) {
		t.Fatal("zero timestamp without a live host")
	}
	r.HostManaged = true
	if !r.Valid() || !r.ActiveAt(start.Add(7*24*time.Hour).UnixMilli()) {
		t.Fatal("local timeout")
	}
	r.ExpiresAtMS = start.UnixMilli()
	if r.Valid() {
		t.Fatal("ambiguous clock")
	}
	r.HostManaged = false
	if r.ActiveAt(start.UnixMilli()) {
		t.Fatal("expired deadline")
	}
}

func TestChangesRequireAllFiles(t *testing.T) {
	a := Request{Ref: Ref{"a", "s", "i", "t", "c"}, HostManaged: true, Details: &Details{Operation: "patch", TargetKind: "changes", Negative: "decline",
		Changes: []Change{{"src/main.go", "update", "@@ -1 +1 @@\n-old\n+new\n"}, {"readme.md", "add", "Hello"}}}}
	if !a.Valid() {
		t.Fatal("missing patch")
	}
	for _, name := range []string{"src/main.go", "src/Main.Go", "a/../b", "/hidden/file", "a\\b", "src//b", "a/.env", "a/\u202ehi"} {
		a.Details.Changes[1].Path = name
		if a.Valid() {
			t.Fatalf("unsafe or duplicate path %q", name)
		}
	}
}
