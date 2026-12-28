package codex

import (
	"encoding/json"
	"testing"
)

// A method name alone must not make a live approval or even start a turn.
// In particular item metadata and approval-shaped notifications have no
// RPC to answer, irrespective of local approval flags.
func TestApprovalRequiresNativeRPC(t *testing.T) {
	c, s := example(t)
	params, _ := json.Marshal(object{"threadId": tid, "turnId": "active", "itemId": "tool", "command": "echo test", "cwd": s.project.Dir})
	for _, method := range []string{"item/fileChange/requestApproval", "item/commandExecution/requestApproval", "item/permissions/requestApproval"} {
		for _, env := range []packet{
			{}, {ID: json.RawMessage("null")}, {ID: json.RawMessage(`""`)},
			{ID: json.RawMessage("false")}, {ID: json.RawMessage("1.5")}, {ID: json.RawMessage("{}")}, {ID: json.RawMessage("[]")},
			{ID: json.RawMessage("5"), Result: json.RawMessage("{}")}, {ID: json.RawMessage("5"), Error: json.RawMessage("{}")},
		} {
			env.Method, env.Params = method, params
			if work := c.event(env); work != nil || s.turnID != "" || len(s.pending) != 0 {
				t.Fatal("invalid approval envelope changed the session", method)
			}
		}
	}
	s.syncTurn(turn{ID: "active", Status: "inProgress"})
	for _, method := range []string{"item/started", "item/completed", "item/fileChange/patchUpdated"} {
		sendEvent(c, method, object{"threadId": tid, "turnId": "active", "itemId": "tool", "item": object{"type": "commandExecution", "id": "tool", "command": "echo test", "status": "completed"}}, "")
	}
	if len(s.pending) != 0 {
		t.Fatal("tool lifecycle events created a new approval")
	}
	for i, id := range []string{"0", `"native-id"`} {
		env := packet{Method: "item/commandExecution/requestApproval", ID: json.RawMessage(id), Params: params}
		c.event(env)
		c.event(env)
		if len(s.pending) != i+1 || string(s.pending[i].id) != id || !s.pending[i].msg.HostManaged {
			t.Fatal("each distinct callback needs one live card")
		}
	}
}
