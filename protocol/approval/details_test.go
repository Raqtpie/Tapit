package approval

import (
	"strings"
	"testing"
)

func TestApprovalDetailsRequired(t *testing.T) {
	r := Request{Ref: Ref{"a", "s", "i", "t", "c"}, HostManaged: true}
	if r.Valid() {
		t.Fatal("missing structured details accepted")
	}
	for _, details := range []Details{
		{Operation: "create", TargetKind: "file", Target: "a.md", Negative: "decline"},
		{Operation: "overwrite", TargetKind: "file", Target: "笔记.txt", Content: "一行\n二行", Negative: "decline"},
		{Operation: "command", TargetKind: "project", Target: "Project", Content: "echo READY", Negative: "cancel"},
	} {
		r.Details = &details
		if !r.Valid() {
			t.Fatal("valid structured card rejected", details)
		}
	}
	for _, details := range []Details{
		{Operation: "remove", TargetKind: "file", Target: "a", Negative: "decline"},
		{Operation: "create", TargetKind: "file", Target: "/private/path", Negative: "decline"},
		{Operation: "create", TargetKind: "file", Target: "a\u202E", Negative: "decline"},
		{Operation: "create", TargetKind: "file", Target: "a.txt", SessionDirectory: "/tmp/project", Negative: "decline"},
		{Operation: "command", TargetKind: "project", Target: "a", Content: " ", Negative: "decline"},
	} {
		r.Details = &details
		if r.Valid() {
			t.Fatal("invalid structured details accepted", details)
		}
	}
}

func TestCommandFileWriteDetails(t *testing.T) {
	d := Details{Operation: "command_file_write", TargetKind: "file", Target: "note-1.md", Content: "printf ok > note-1.md", Negative: "cancel"}
	if !d.Valid() {
		t.Fatal("missing command file approval")
	}
	for _, bad := range []string{"", "a", "../a.md", ".a.md", "a:b.txt", "a.b.txt", "a\n.txt", "a.sh", strings.Repeat("a", 82) + ".txt"} {
		test := d
		test.Target = bad
		if test.Valid() {
			t.Fatalf("unapproved target %q", bad)
		}
	}
	for _, change := range []func(*Details){
		func(d *Details) { d.AllowSession = true },
		func(d *Details) { d.TargetKind = "project" },
		func(d *Details) { d.NetworkProtocol = "http" },
		func(d *Details) { d.Changes = []Change{{Path: "a.md", Kind: "add"}} },
		func(d *Details) { d.Content = "   " },
		func(d *Details) { d.Content = strings.Repeat("界", 1667) },
		func(d *Details) { d.Negative = "allow" },
	} {
		test := d
		change(&test)
		if test.Valid() {
			t.Fatal("malformed command file approval")
		}
	}
}
