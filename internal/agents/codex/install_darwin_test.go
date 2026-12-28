//go:build darwin && cgo

package codex

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestDockOwnership(t *testing.T) {
	dir := t.TempDir()
	d := dock{binary: filepath.Join(dir, "A & B", "tapit"), home: filepath.Join(dir, "A & B"), plist: filepath.Join(dir, "fixture.plist")}
	var spec struct {
		Arguments []string `xml:"dict>array>string"`
	}
	if err := xml.Unmarshal(d.manifest(), &spec); err != nil || !reflect.DeepEqual(spec.Arguments, []string{d.binary, "--home", d.home, "__codex-dock"}) {
		t.Fatal("invalid job arguments", err)
	}
	if err := os.WriteFile(d.plist, d.manifest(), 0600); err != nil || !d.owns() {
		t.Fatal("missing ownership", err)
	}
	if err := os.WriteFile(d.plist, []byte("<plist/>"), 0600); err != nil || d.owns() {
		t.Fatal("accepted foreign plist", err)
	}
	if err := os.Symlink(d.plist, d.plist+".link"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d.plist, d.manifest(), 0600); err != nil {
		t.Fatal(err)
	}
	d.plist += ".link"
	if d.owns() {
		t.Fatal("followed a symbolic link")
	}
}
