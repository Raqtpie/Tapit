package localipc

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestDriveLocal(t *testing.T) {
	for _, s := range []string{`\\host\share\ipc`, `\\.\pipe\name`, `C:relative`, `/rooted`, `\\?\UNC\server\share\ipc`} {
		if driveLocal(s) {
			t.Fatalf("accepted nonlocal path %q", s)
		}
	}
	if !driveLocal(`d:\tmp\service.sock`) {
		t.Fatal("rejected absolute drive path")
	}
}

func TestPrivateSocketDACL(t *testing.T) {
	sid, err := windows.StringToSid("S-1-5-21-1-2-3-1234")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		sddl string
		ok   bool
	}{
		{"O:S-1-5-21-1-2-3-1234D:P(A;;FA;;;S-1-5-21-1-2-3-1234)", true},
		{"O:S-1-5-21-1-2-3-1234D:P(A;;FA;;;WD)", false},
		{"O:S-1-5-21-1-2-3-1234D:P", false},
		{"O:S-1-5-21-1-2-3-1234", false},
		{"O:SYD:P(A;;FA;;;S-1-5-21-1-2-3-1234)", false},
	} {
		sd, e := windows.SecurityDescriptorFromString(tc.sddl)
		if e != nil {
			t.Fatal(e)
		}
		if privateDACL(sd, sid) != tc.ok {
			t.Fatalf("unexpected decision for %s", tc.sddl)
		}
	}
}
