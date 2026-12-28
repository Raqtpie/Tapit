package permission_test

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"tapit/protocol"
	"tapit/protocol/permission"
)

func TestPlanExitWire(t *testing.T) {
	const id = "local_1"
	roundtrip := func(body protocol.Payload, want protocol.Payload) {
		t.Helper()
		b, err := (protocol.Frame{ID: "frame", Body: body}).Encode()
		if err != nil || bytes.Contains(b, []byte("reader")) || bytes.Contains(b, []byte("private-phone")) {
			t.Fatalf("failed to encode a device-independent payload: %v, %s", err, b)
		}
		q, err := protocol.Decode(b)
		if err != nil || !reflect.DeepEqual(q.Body, want) {
			t.Fatalf("bad round trip %v, %#v", err, q.Body)
		}
	}
	q := protocol.PermissionRead{SessionID: id}
	roundtrip(q, &q)
	for _, action := range []string{"", "request", "confirm", "cancel"} {
		set := protocol.PermissionSet{SessionID: id, Mode: "plan", Revision: "r", PlanExit: action}
		roundtrip(set, &set)
	}
	for _, state := range []string{"request", "waiting", "confirm", "desktop"} {
		s := permission.Snapshot{SessionID: id, Mode: "plan", Revision: "r", Choices: []string{}, PlanExit: state}
		roundtrip(s, &s)
	}
	// The transport must reject attempts to inject a different phone identity.
	for _, kind := range []string{"permission.read", "permission.set"} {
		body := `{"session_id":"local_1","reader":"other"`
		if kind == "permission.set" {
			body += `,"mode":"plan","revision":"r","plan_exit":"confirm"`
		}
		if _, err := protocol.Decode([]byte(`{"v":1,"id":"f","type":"` + kind + `","body":` + body + `}}`)); err == nil {
			t.Fatal("accepted wire reader for", kind)
		}
	}
}

func TestPlanExitRequiresExplicitDecision(t *testing.T) {
	set := permission.Set{SessionID: "local_1", Mode: "plan", IncludePlanExit: true, PlanExit: "confirm", Revision: "r"}
	for _, change := range []func(*permission.Set){
		func(v *permission.Set) { v.IncludePlanExit = false },
		func(v *permission.Set) { v.Mode = "default" },
		func(v *permission.Set) { v.Mode = "bypassPermissions" },
		func(v *permission.Set) { v.PlanExit = "waiting" },
		func(v *permission.Set) { v.PlanExit = "desktop" },
		func(v *permission.Set) { v.IncludeOrigin = true },
		func(v *permission.Set) { v.ResetToDefault = true },
		func(v *permission.Set) { v.Revision = "" },
		func(v *permission.Set) { v.Revision = strings.Repeat("x", 161) },
	} {
		q := set
		change(&q)
		if q.Valid() {
			t.Fatal("accepted malformed exit", q)
		}
	}
	for _, pair := range [][2]string{{"plan", "cancel"}, {"plan", "other"}, {"default", "confirm"}, {"full-access", "request"}} {
		s := permission.Snapshot{SessionID: set.SessionID, Revision: "r", Mode: pair[0], PlanExit: pair[1], Choices: []string{}}
		if s.Valid() {
			t.Fatal("unexpected snapshot accepted", s)
		}
	}
}
