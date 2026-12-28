package permission_test

import (
	"reflect"
	"tapit/protocol"
	"tapit/protocol/permission"
	"testing"
)

func TestPermissionWire(t *testing.T) {
	const id = "codex:example"
	for _, p := range []protocol.Payload{
		&protocol.PermissionRead{SessionID: id},
		&protocol.PermissionRead{SessionID: "agy"},
		&protocol.PermissionSet{SessionID: "agy", Mode: "turbo", Revision: "3", ResetToDefault: true},
		&permission.Snapshot{SessionID: "agy", Mode: "review", Revision: "4", Origin: "conversation", DefaultMode: "auto", Choices: []string{"review", "auto", "turbo"}},
		&protocol.PermissionSet{SessionID: id, Revision: "12", Mode: "on-request"},
		&permission.Snapshot{SessionID: id, Revision: "11", Mode: "approve-for-me", Sandbox: "workspaceWrite", Choices: []string{"on-request", "approve-for-me"}},
		&permission.Snapshot{SessionID: id, Revision: "11", Mode: "custom", Profile: "audit", Sandbox: "readOnly", Choices: []string{}},
		&permission.Snapshot{SessionID: "local_test", Revision: "1", Mode: "plan", Choices: []string{}},
	} {
		data, e := (protocol.Frame{ID: "frame", Body: p}).Encode()
		if e != nil {
			t.Fatal(e)
		}
		f, e := protocol.Decode(data)
		if e != nil || !reflect.DeepEqual(f.Body, p) {
			t.Fatalf("invalid round trip for %s %v", p.Kind(), e)
		}
	}
	for _, p := range []protocol.Payload{
		permission.Read{}, permission.Set{SessionID: id, Mode: "default"},
		permission.Set{SessionID: "agy", Mode: "turbo", ResetToDefault: true, Revision: "r"},
		permission.Snapshot{SessionID: "agy", Mode: "review", Revision: "4", Origin: "global", DefaultMode: "turbo", Choices: []string{}},
		permission.Set{SessionID: id, Mode: "custom", Revision: "A"},
		permission.Snapshot{SessionID: id, Mode: "default", Revision: "1"},
		permission.Snapshot{SessionID: id, Mode: "default", Revision: "1", Choices: []string{"plan", "plan"}},
		permission.Snapshot{SessionID: id, Mode: "full-access", Revision: "1", Sandbox: "test", Choices: []string{}},
	} {
		if p.Valid() {
			t.Fatal("accepted malformed permission message")
		}
	}
	if _, err := protocol.Decode([]byte(`{"v":1,"id":"1","type":"permission.set","body":{"session_id":"test","revision":"v","mode":"on-request","sandbox":"workspaceWrite"}}`)); err == nil {
		t.Fatal("accepted extra sandbox control")
	}
}
