package approval

import (
	"strings"
	"testing"
)

func TestDirectoryDecisionLevels(t *testing.T) {
	for _, choice := range []string{"deny", "once", "session", "directory_session", "persistent"} {
		d := Decision{Ref: Ref{"a", "s", "i", "t", "c"}, Choice: choice}
		if !d.Valid() {
			t.Fatal("lost supported choice", choice)
		}
		d.DirectoryLevels = 1
		if d.Valid() != (choice == "directory_session") {
			t.Fatal("misapplied directory choice", choice)
		}
	}
}

func TestCommandArguments(t *testing.T) {
	d := Details{Operation: "command", Target: "Work", TargetKind: "project", Content: "echo test", Negative: "decline", PersistentScope: "user", PersistentArgv: []string{"echo", "test"}}
	if !d.Valid() || !d.Scoped() {
		t.Fatal("lost structured prefix")
	}
	for _, argv := range [][]string{nil, {}, {""}, {"echo", ""}, {"echo", " x"}, {"x\u202e"}, {"x\n"}, {strings.Repeat("a", 1024), "x"}, make([]string, 65)} {
		invalid := d
		invalid.PersistentArgv = argv
		if invalid.Valid() {
			t.Fatal("invalid command prefix accepted", argv)
		}
	}
	for _, change := range []func(*Details){
		func(v *Details) { v.PersistentRule = "other" },
		func(v *Details) { v.PersistentScope = "project" },
		func(v *Details) { v.SessionRule = "other"; v.AllowSession = true },
		func(v *Details) { v.Operation = "create"; v.TargetKind = "file" },
	} {
		invalid := d
		change(&invalid)
		if invalid.Valid() {
			t.Fatal("accepted mixed rule forms")
		}
	}
}
