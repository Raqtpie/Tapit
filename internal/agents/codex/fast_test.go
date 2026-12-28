package codex

import (
	"encoding/json"
	"testing"

	"tapit/protocol/model"
)

func TestFastUsesNativeServiceTierIDsOnly(t *testing.T) {
	var rows []nativeModel
	if err := json.Unmarshal([]byte(`[
		{"model":"new-model","serviceTiers":[{"id":"priority","name":"Localized name"}]},
		{"model":"gpt-example","defaultServiceTier":"priority","additionalSpeedTiers":["fast"]},
		{"model":"gpt-test","serviceTiers":[{"id":"other","name":"Fast"}]},
		{"model":"hidden","hidden":true,"serviceTiers":[{"id":"priority"}]}
	]`), &rows); err != nil {
		t.Fatal(err)
	}
	for i, m := range rows {
		if fastModel(rows, m.Model) != (i == 0) || m.supportsFast() != (i == 0) {
			t.Fatal("guessed tier from model name, legacy defaults or hidden item", m.Model)
		}
	}
	if fastModel(append(rows, rows[0]), "new-model") {
		t.Fatal("ambiguous model was authorized")
	}
	for _, tc := range []struct {
		raw            string
		known, enabled bool
	}{
		{`"priority"`, true, true}, {`"default"`, true, false}, {"null", true, false},
		{"", false, false}, {`"other"`, false, false}, {`"fast"`, false, false},
	} {
		got := nativeFast(tc.raw)
		if (got != nil) != tc.known || got != nil && *got != tc.enabled {
			t.Fatalf("wrong response for %q", tc.raw)
		}
	}
	if v := catalogSnapshot(model.Snapshot{SessionID: "s", Model: "gpt-example", Fast: nativeFast(`"priority"`)}, rows); v.Fast != nil {
		t.Fatal("unsupported fast active")
	}
}

func TestFastRevisionInvalidatesOnOtherClientChanges(t *testing.T) {
	c, s := example(t)
	event := func(tier any) {
		sendEvent(c, "thread/settings/updated", object{"threadId": tid, "threadSettings": object{
			"cwd": s.project.Dir, "model": "m", "effort": "high", "modelProvider": "test", "serviceTier": tier,
			"approvalPolicy": "on-request", "approvalsReviewer": "user", "sandboxPolicy": object{"type": "readOnly"},
			"activePermissionProfile": object{"id": readOnlyProfile},
		}}, "")
	}
	event(nil)
	original := s.policy.revision
	event("priority")
	changed := s.policy.revision
	event("priority")
	if original == "" || changed == original || s.policy.revision != changed {
		t.Fatal("missed or duplicate speed change")
	}
	event(nil)
	if s.policy.revision == changed || s.policy.revision == original {
		t.Fatal("stale ABA revision after peer changed Fast")
	}
}
