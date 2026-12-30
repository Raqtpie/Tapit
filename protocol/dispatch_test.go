package protocol

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"tapit/protocol/approval"
	"tapit/protocol/device"
	"tapit/protocol/message"
	"tapit/protocol/model"
	"tapit/protocol/permission"
	"tapit/protocol/question"
	"tapit/protocol/session"
)

func roundTrip(t *testing.T, p Payload) Payload {
	t.Helper()
	return roundTripAgent(t, "", p)
}

func roundTripAgent(t *testing.T, agent string, p Payload) Payload {
	t.Helper()
	f := Frame{ID: "synthetic", Agent: agent, Body: p}
	b, err := f.Encode()
	if err != nil {
		t.Fatalf("encode %T: %v", p, err)
	}
	r, err := Decode(b)
	if err != nil || r.ID != f.ID || r.Agent != agent || !reflect.DeepEqual(pointer(p), r.Body) {
		t.Fatalf("round-trip %T: %v", p, err)
	}
	return r.Body
}

func TestGroupIntersectionAndAgentCapabilities(t *testing.T) {
	local := ClientOffer()
	if !local.Has("push", "fcm") || !local.Has("push", "apns") {
		t.Fatal("device support missing")
	}
	local.Push = Group{} // Agent capability projections exclude device-only features.
	caps := local.Capabilities()
	if len(caps) != 67 || !local.Has("telemetry", "steer-position") || !local.Has("telemetry", "reply-key") || !local.Has("recovery", "session.delete-pending") || !local.Has("controls", "session.commands.side") ||
		!local.Has("telemetry", "usage") ||
		!local.Has("telemetry", "process") || !local.Has("telemetry", "replies") || !local.Has("attachments", "steer") ||
		!reflect.DeepEqual(HostOffer(append(caps, "unknown.future", caps[0])), local) {
		t.Fatalf("host mapping lost capabilities: %d", len(caps))
	}
	peer := Offer{Controls: Group{Version: 4, Features: []string{"session.read", "experimental", "session.list"}},
		Push: Group{Version: 1, Features: []string{"apns"}}}
	want := HostOffer([]string{"session.list", "session.read"})
	got := Negotiate(local, peer)
	if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(got, Negotiate(peer, local)) {
		t.Fatal("not a symmetric intersection")
	}
	peer.Controls.Features[0] = "message.send"
	if !got.Has("controls", "session.read") || got.Has("controls", "message.send") {
		t.Fatal("alias to original offer")
	}
	for _, bad := range []Group{{0, []string{"send"}}, {1, nil}, {1, []string{"repeated", "repeated"}}, {1, []string{"bad\n"}}} {
		if bad.Valid() || !Negotiate(local, Offer{Controls: bad}).Empty() {
			t.Fatal("invalid offer accepted")
		}
	}
	if local.Has("approvals", "not-declared") || local.Push.Version != 0 {
		t.Fatal("reserved services advertised")
	}
	if !local.Has("attachments", "chunks") || !local.Has("controls", "message.steer") || !local.Has("telemetry", "step") ||
		!local.Has("telemetry", "changes") || !local.Has("telemetry", "context") {
		t.Fatal("missing live services")
	}
}

func TestHandshakeIsPerAgent(t *testing.T) {
	caps := []string{"agent.route", "session.read", "approval.decision", "approval.details"}
	s := device.Snapshot{Agents: []device.Agent{
		{Name: "one", Available: true, Capabilities: caps},
		{Name: "two", Available: true, Capabilities: []string{"session.list"}},
		{Name: "offline", Available: false, Capabilities: caps},
	}}
	offer := ClientOffer()
	hello := device.Hello{DeviceID: "handset", After: 13}
	q := roundTrip(t, DeviceHello{DeviceID: hello.DeviceID, After: hello.After, Offer: offer})
	p, ok := HostRequest(q, offer)
	if !ok || !reflect.DeepEqual(p, &hello) {
		t.Fatal("hello mapping")
	}
	ack, ok := HostReply(p, s, offer)
	if !ok {
		t.Fatal("snapshot")
	}
	snap := roundTrip(t, ack).(*DeviceSnapshot)
	if !snap.Agents[0].Offer.Has("approvals", "decision") || snap.Agents[1].Offer.Has("approvals", "decision") ||
		!snap.Agents[2].Offer.Empty() {
		t.Fatal("offer leaked to another agent")
	}
	back, ok := ClientReply(hello, snap, offer)
	if !ok || len(back.(*device.Snapshot).Agents[2].Capabilities) > 0 {
		t.Fatal("stale offline offer")
	}
	s.Agents[1].Name = "one"
	if _, ok := HostSnapshot(s, offer); ok {
		t.Fatal("ambiguous agent")
	}
}

func TestTypedReadAndReplies(t *testing.T) {
	o := ClientOffer()
	q := SessionRead{SessionID: "thread", TurnID: "turn", Step: -1, Offset: 2}
	raw, err := json.Marshal(q)
	if err != nil || bytes.Contains(raw, []byte("include_")) {
		t.Fatal("internal flag leaked")
	}
	v, ok := q.HostRequest(o)
	if !ok || !v.IncludeApprovalDetails || !v.IncludeNetwork || !v.IncludeCommandFile || !v.IncludeHostLifetime ||
		!v.IncludeSessionChoice || !v.IncludeChanges || !v.IncludeQuestion ||
		!v.IncludeApprovalExpiry || !v.IncludeContinuationState || !v.IncludeDesktopApproval || !v.IncludeApprovalScopes {
		t.Fatal("read projection incomplete")
	}
	limited := HostOffer([]string{"session.read", "approval.network", "approval.scopes", "approval.expiry"})
	x, ok := q.HostRequest(limited)
	if !ok || x.IncludeNetwork || x.IncludeApprovalScopes || x.IncludeApprovalExpiry {
		t.Fatal("missing prerequisites")
	}
	req, ok := HostRequest(roundTrip(t, q), o)
	if !ok || !reflect.DeepEqual(req, &v) {
		t.Fatal("request")
	}
	d := message.Delta{SessionID: "thread", TurnID: "turn", State: "completed", Final: true, ApprovalExpired: true}
	ask := question.Request{Ref: question.Ref{SessionID: "thread", TurnID: "turn", QuestionID: "q", CallID: "c", InstanceID: "i"},
		Questions: []question.Question{{ID: "first", Question: "Choose", Options: []question.Option{{Label: "First"}}}}}
	for _, p := range []Payload{d, &ask, session.Result{Code: "not_available"}} {
		r, ok := HostReply(req, p, o)
		if !ok {
			t.Fatalf("convert %T", p)
		}
		back, ok := ClientReply(v, roundTrip(t, r), o)
		if !ok || !reflect.DeepEqual(back, pointer(p)) {
			t.Fatalf("reply %T", p)
		}
	}
	if (ReadResult{Delta: &d, Question: &ask}).Valid() || (ReadResult{}).Valid() {
		t.Fatal("ambiguous union")
	}
	if _, ok := HostReply(x, d, limited); ok {
		t.Fatal("undeclared expiry")
	}
	d.SessionID = "different"
	if _, ok := HostReadResult(q.SessionID, d); ok {
		t.Fatal("wrong thread")
	}
}

func TestCommandTranslation(t *testing.T) {
	o := HostOffer([]string{"session.start", "message.send", "model.read", "model.set", "session.list", "session.history",
		"permission.read", "permission.set", "permission.origin", "session.timing", "session.activity", "message.start-default",
		"session.stop", "session.stop.preview", "session.stop.all", "session.continue", "message.model", "message.effort"})
	for _, tc := range []struct{ body, host Payload }{
		{SessionList{Agent: "demo"}, session.List{Agent: "demo", IncludeActivity: true, IncludeStartDefault: true}},
		{SessionHistory{SessionID: "s", Wake: true}, session.History{SessionID: "s", Wake: true, IncludeTiming: true}},
		{PermissionRead{SessionID: "s"}, permission.Read{SessionID: "s", IncludeOrigin: true}},
		{PermissionSet{SessionID: "s", Mode: "auto", Revision: "v", ResetToDefault: true}, permission.Set{SessionID: "s", Mode: "auto", Revision: "v", IncludeOrigin: true, ResetToDefault: true}},
	} {
		q, ok := HostRequest(roundTrip(t, tc.body), o)
		if !ok || !reflect.DeepEqual(q, pointer(tc.host)) {
			t.Fatalf("changed %T", tc.body)
		}
	}
	for _, in := range []Payload{
		session.Start{Agent: "demo", Project: "p", Text: "new", Model: "m", Effort: "high"},
		message.Send{SessionID: "s", Text: "hello", Model: "m", Effort: "high"},
		model.Read{SessionID: "s"}, model.Set{SessionID: "s", Model: "m", Revision: "revision"},
		session.Stop{Target: session.Target{SessionID: "s", TurnID: "t"}, All: true},
		session.PreviewStop{SessionID: "s"}, session.Continue{Target: session.Target{SessionID: "s", TurnID: "t"}},
	} {
		q, ok := HostRequest(roundTrip(t, in), o)
		if !ok || !reflect.DeepEqual(q, pointer(in)) {
			t.Fatalf("changed %T", in)
		}
	}
	insufficient := HostOffer([]string{"session.start", "message.model"})
	if _, ok := HostRequest(session.Start{Agent: "demo", Project: "p", Text: "new", Model: "m", Effort: "high"}, insufficient); ok {
		t.Fatal("unnegotiated effort")
	}
	if _, ok := HostRequest(PermissionSet{SessionID: "s", Mode: "plan", Revision: "r", PlanExit: "confirm"}, o); ok {
		t.Fatal("unnegotiated exit")
	}
	if _, ok := HostRequest(session.Continue{Target: session.Target{SessionID: "s", TurnID: "a"}}, Offer{}); ok {
		t.Fatal("unnegotiated continuation")
	}
	roundTrip(t, session.Snapshot{Agent: "demo", Sessions: []session.Info{}, Models: []session.Model{{ID: "none"}}})
}

func TestFrameStrictnessAndOpaqueRouting(t *testing.T) {
	f := Frame{ID: "f", Agent: "future-agent", Body: SessionRead{SessionID: "s"}}
	data, err := f.Encode()
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(data)
	if err != nil || got.Agent != f.Agent {
		t.Fatal("opaque route lost")
	}
	for _, b := range []string{
		strings.Replace(string(data), `"v":1`, `"v":0`, 1),
		strings.Replace(string(data), `"v":1`, `"v":1,"v":1`, 1),
		strings.Replace(string(data), `"session_id"`, `"session_id":"other","session\u005fid"`, 1),
		strings.Replace(string(data), `"session_id"`, `"SESSION_ID":"other","session_id"`, 1),
		strings.Replace(string(data), `"offset":0`, `"offset":null`, 1),
		strings.Replace(string(data), `"step":0`, `"include_network":true`, 1),
		string(data) + "{}", strings.Repeat(" ", MaxBytes+1),
	} {
		if _, err := Decode([]byte(b)); err == nil {
			t.Fatal("invalid frame accepted")
		}
	}
	for _, p := range []Payload{(*SessionRead)(nil), session.Read{SessionID: "s"}, session.Result{},
		message.Send{SessionID: "s", Text: strings.Repeat("x", MaxBytes)}} {
		if _, err := (Frame{ID: "f", Body: p}).Encode(); err == nil {
			t.Fatalf("invalid encoding %T", p)
		}
	}
}

func TestReceiptCorrelationAndExplicitIntent(t *testing.T) {
	o := HostOffer([]string{"session.list", "session.history", "message.start-options", "permission.read", "permission.set", "permission.plan-exit", "model.read", "model.set", "session.stop.preview"})
	list := SessionList{Agent: "demo"}
	q, ok := list.HostRequest(o)
	if !ok || q.PrepareStart || q.IncludeStartModels {
		t.Fatal("listing initiated extra work")
	}
	list.Intent = "start-options"
	q, ok = list.HostRequest(o)
	if !ok || !q.IncludeStartModels || q.PrepareStart {
		t.Fatal("missing model query")
	}
	list.Intent = "prepare-start"
	if list.Valid() {
		t.Fatal("missing draft project")
	}
	for _, tc := range []struct{ q, reply Payload }{
		{SessionHistory{SessionID: "s"}, session.Page{SessionID: "s", Entries: []session.Entry{}}},
		{PermissionRead{SessionID: "s"}, permission.Snapshot{SessionID: "s", Mode: "plan", Revision: "r", Choices: []string{}, PlanExit: "request"}},
		{PermissionSet{SessionID: "s", Mode: "plan", Revision: "r", PlanExit: "request"}, permission.Snapshot{SessionID: "s", Mode: "plan", Revision: "r", Choices: []string{}, PlanExit: "waiting"}},
		{model.Read{SessionID: "s"}, model.Snapshot{SessionID: "s", Model: "x"}},
		{model.Set{SessionID: "s", Model: "x", Revision: "r"}, model.Snapshot{SessionID: "s", Model: "x"}},
		{session.PreviewStop{SessionID: "s"}, session.StopTarget{Target: session.Target{SessionID: "s", TurnID: "t"}}},
	} {
		req, ok := HostRequest(tc.q, o)
		if !ok {
			t.Fatalf("request %T", tc.q)
		}
		from, ok := HostReply(req, tc.reply, o)
		if !ok {
			t.Fatalf("receipt %T", tc.reply)
		}
		got, ok := ClientReply(req, roundTrip(t, from), o)
		if !ok || !reflect.DeepEqual(got, pointer(tc.reply)) {
			t.Fatalf("wrong receipt %T", tc.reply)
		}
	}
	if _, ok := HostReply(model.Read{SessionID: "s"}, model.Snapshot{SessionID: "different"}, o); ok {
		t.Fatal("receipt from another session")
	}
}

func TestApprovalDecisionCarriesOnlyReferenceAndOfferedScope(t *testing.T) {
	ref := approval.Ref{SessionID: "s", ApprovalID: "a", TurnID: "t", InstanceID: "i", CallID: "c"}
	for _, choice := range []string{"once", "deny", "directory_session", "session", "persistent"} {
		d := approval.Decision{Ref: ref, Choice: choice}
		if choice == "directory_session" {
			d.DirectoryLevels = 1
		}
		p := ApprovalDecision(d)
		back, ok := HostRequest(roundTrip(t, p), ClientOffer())
		if !ok || !reflect.DeepEqual(back, &d) {
			t.Fatal("altered decision")
		}
		_, ok = HostRequest(p, HostOffer([]string{"approval.decision"}))
		if ok != (choice == "once" || choice == "deny") {
			t.Fatal("scope outside negotiation")
		}
	}
	d := ApprovalDecision{Ref: ref, Choice: "deny", DirectoryLevels: 1}
	if d.Valid() {
		t.Fatal("directory grant hidden in a negative answer")
	}
}

func TestApprovalProjectionPreservesScope(t *testing.T) {
	ref := approval.Ref{SessionID: "s", TurnID: "t", CallID: "c", InstanceID: "i", ApprovalID: "a"}
	o := ClientOffer()
	q, ok := (SessionRead{SessionID: "s"}).HostRequest(o)
	if !ok {
		t.Fatal("session read")
	}
	for _, d := range []approval.Details{
		{Operation: "command", TargetKind: "project", Target: "work", Content: "program --option", AllowSession: true,
			PersistentScope: "user", PersistentArgv: []string{"program", "--option"}, OutsideSandbox: true},
		{Operation: "command", TargetKind: "project", Target: "work", Content: "program --option", AllowSession: true,
			SessionRule: "program", PersistentScope: "project", PersistentRule: "program"},
		{Operation: "network", TargetKind: "host", Target: "example.test", NetworkProtocol: "https", AllowSession: true},
		{Operation: "directory_read", TargetKind: "directory", Target: "/work/demo", AllowSession: true},
		{Operation: "directory_write", TargetKind: "directory", Target: "/work/demo", AllowSession: true},
		{Operation: "create", TargetKind: "file", Target: "/work/demo/demo.txt", SessionDirectory: "/work/demo", DirectoryAccess: "write"},
		{Operation: "read", TargetKind: "file", Target: "/work/demo/source.go", SessionDirectory: "/work/demo", DirectoryAccess: "read"},
		{Operation: "overwrite", TargetKind: "file", Target: "/work/demo/source.go", SessionDirectory: "/work/demo", DirectoryAccess: "write", Content: "updated"},
		{Operation: "patch", TargetKind: "changes", Changes: []approval.Change{{Path: "source.go", Kind: "update", Diff: "-x\n+y"}}},
	} {
		d.Negative = "decline"
		request := approval.Request{Ref: ref, HostManaged: true, Details: &d}
		p, ok := HostReply(q, request, o)
		if !ok {
			t.Fatalf("unmapped %s", d.Operation)
		}
		wire := roundTrip(t, p).(*ReadResult)
		r := wire.Approval
		if d.PersistentScope == "user" && !slices.Equal(r.Grants[len(r.Grants)-1].Rule.Prefix, []string{"program", "--option"}) {
			t.Fatal("opaque prefix")
		}
		if d.SessionDirectory != "" && r.Directory == nil {
			t.Fatal("missing directory")
		}
		for _, grant := range r.Grants {
			choice := ApprovalDecision{Ref: ref, Choice: grant.Choice}
			if !r.ValidateDecision(choice, 100) {
				t.Fatal("not offered")
			}
			choice.CallID = "other"
			if r.ValidateDecision(choice, 100) {
				t.Fatal("mismatched reference")
			}
		}
		back, ok := ClientReply(q, wire, o)
		if !ok || !reflect.DeepEqual(back, &request) {
			t.Fatalf("altered scope %s", d.Operation)
		}
	}
	timed := approval.Request{Ref: ref, ExpiresAtMS: 900, Details: &approval.Details{Operation: "command", TargetKind: "project", Target: "work", Content: "program", Negative: "decline"}}
	r, ok := HostApproval(timed)
	if !ok || r.Content != "program" || r.ValidateDecision(ApprovalDecision{Ref: ref, Choice: "session"}, 1) ||
		r.ValidateDecision(ApprovalDecision{Ref: ref, Choice: "once"}, 900) {
		t.Fatal("expiry or scope changed")
	}
	data, _ := json.Marshal(r)
	if bytes.Contains(data, []byte("summary")) {
		t.Fatal("opaque approval summary")
	}
	r.Grants = append(r.Grants, r.Grants[0])
	if r.Valid() {
		t.Fatal("duplicate grant")
	}
}

func TestSessionActionsRequireNegotiatedControlAndRoute(t *testing.T) {
	all := ClientOffer()
	read := HostOffer([]string{"agent.route", "session.start", "session.list", "session.archive"})
	for _, action := range []string{"archive", "delete"} {
		q := session.Manage{SessionID: "id", Project: "@general", Action: action, Confirmed: true}
		if _, ok := HostRequest(q, all); !ok {
			t.Fatalf("missing %s", action)
		}
		if _, ok := HostRequest(q, read); ok != (action == "archive") {
			t.Fatal("mismatched control")
		}
		if _, e := (Frame{ID: "q", Body: q}).Encode(); e == nil {
			t.Fatal("unrouted edit")
		}
		frame := Frame{ID: "q", Agent: "agy", Body: q}
		encoded, e := frame.Encode()
		if e != nil {
			t.Fatal(e)
		}
		if f, e := Decode(encoded); e != nil || !reflect.DeepEqual(f.Body, &q) {
			t.Fatal("bad control", e)
		}
		q.Confirmed = false
		if q.Valid() {
			t.Fatal("unconfirmed operation")
		}
	}
	start := session.Start{Agent: "agy", Project: "p", Permission: "review", Text: "hello"}
	if !start.Valid() {
		t.Fatal("valid start")
	}
	if _, ok := HostRequest(start, read); ok {
		t.Fatal("unnegotiated mode accepted")
	}
	if _, ok := HostRequest(start, all); !ok {
		t.Fatal("missing start permission")
	}
	start.Permission = "full-access"
	if start.Valid() {
		t.Fatal("foreign agent mode")
	}
	snap := session.Snapshot{Agent: "agy", Projects: []session.Project{{ID: "p", StartPermissions: []string{"review", "auto"}}}, Sessions: []session.Info{{ID: "id", Project: "p", CanDelete: true, CanArchive: true}}}
	v, ok := HostReply(session.List{Agent: "agy"}, snap, read)
	if !ok {
		t.Fatal("project snapshot")
	}
	got := v.(*session.Snapshot)
	if got.Sessions[0].CanDelete || !got.Sessions[0].CanArchive || len(got.Projects[0].StartPermissions) != 0 || !snap.Sessions[0].CanDelete || len(snap.Projects[0].StartPermissions) != 2 {
		t.Fatal("catalog was not projected per connection")
	}
}

func TestPendingDeleteOnlyOnNegotiatedClaudeLists(t *testing.T) {
	page := session.Snapshot{Agent: "cc", Sessions: []session.Info{
		{ID: "target", Project: "p", DeletePending: &session.DeletePending{Source: "source"}},
	}}
	for _, caps := range [][]string{
		{"agent.route", "session.list", "session.delete-pending"},
		{"agent.route", "session.list", "session.delete"},
		{"session.list", "session.delete-pending"},
	} {
		o := Negotiate(ClientOffer(), HostOffer(caps)).ForAgent("cc")
		q, ok := (SessionList{Agent: "cc"}).HostRequest(o)
		r, valid := HostReply(q, page, o)
		want := slices.Contains(caps, "session.delete-pending") && slices.Contains(caps, "agent.route")
		if !ok || !valid || q.IncludeDeletePending != want || (r.(*session.Snapshot).Sessions[0].DeletePending != nil) != want ||
			page.Sessions[0].DeletePending == nil {
			t.Fatalf("incorrect pending projection for %v", caps)
		}
	}
	page.Sessions[0].CanDelete = true
	if page.Valid() {
		t.Fatal("pending delete offered a second mutation")
	}
	page.Sessions[0].CanDelete = false
	page.Agent = "codex"
	if page.Valid() {
		t.Fatal("accepted a Claude-only hint on another provider")
	}
}

func TestKeepaliveIsDeviceScoped(t *testing.T) {
	host := device.Snapshot{Agents: []device.Agent{}}
	for _, client := range []Offer{{}, HostOffer([]string{"session.read"}), ClientOffer()} {
		snap, ok := HostSnapshot(host, client)
		if !ok || snap.Offer.Has("controls", "device.keepalive") != client.Has("controls", "device.keepalive") || snap.Offer.Has("controls", "session.read") {
			t.Fatal("wrong device capability", snap)
		}
		roundTrip(t, snap)
	}
}

func TestRenameRequiresDedicatedCapabilityAndConfirmedTitle(t *testing.T) {
	request := session.Manage{SessionID: "chat", Project: "project", Action: "rename", Title: "新的名称 ✨", Confirmed: true}
	active := HostOffer([]string{"agent.route", "session.list", "session.rename"})
	for _, o := range []Offer{HostOffer([]string{"session.rename"}), HostOffer([]string{"agent.route", "session.archive", "session.delete"})} {
		if _, ok := HostRequest(request, o); ok {
			t.Fatal("unnegotiated rename")
		}
		page := session.Snapshot{Agent: "cc", Sessions: []session.Info{{ID: "chat", CanRename: true}}}
		if projectSessionActions(&page, o).Sessions[0].CanRename || !page.Sessions[0].CanRename {
			t.Fatal("leaked capability")
		}
	}
	if _, ok := HostRequest(request, active); !ok {
		t.Fatal("missing rename")
	}
	for _, title := range []string{"", "   ", "x\ny", strings.Repeat("字", 257)} {
		bad := request
		bad.Title = title
		if bad.Valid() {
			t.Fatal("accepted invalid title")
		}
	}
	for _, action := range []string{"delete", "archive"} {
		bad := request
		bad.Action = action
		if bad.Valid() {
			t.Fatal("rename payload used on a different action")
		}
	}
}

func TestHistoryReplyProjectionPerConnection(t *testing.T) {
	page := session.Page{SessionID: "chat", Entries: []session.Entry{{Step: 2, Role: "user", Text: "Which?\nB", Replies: []session.QuestionReply{{Question: "Which?", Answer: "B"}}}}}
	for _, caps := range [][]string{{"session.history"}, {"session.history", "session.replies"}} {
		o := HostOffer(caps)
		h, ok := HostRequest(SessionHistory{SessionID: "chat"}, o)
		if !ok || h.(*session.History).IncludeReplies != (len(caps) == 2) {
			t.Fatal("negotiation")
		}
		v, ok := HostReply(h, &page, o)
		if !ok {
			t.Fatal("missing page")
		}
		e := v.(*session.Page).Entries[0]
		if len(e.Replies) != len(caps)-1 || e.Text != page.Entries[0].Text || len(page.Entries[0].Replies) != 1 {
			t.Fatal("cross-client reply projection")
		}
	}
}

func TestPromptHintIsAnOptionalFieldOfCompletedReads(t *testing.T) {
	caps := []string{"agent.route", "session.read", "session.prompt-suggestion"}
	enabled := HostOffer(caps)
	req := SessionRead{SessionID: "s", TurnID: "t", Step: -1}
	base := message.Delta{SessionID: "s", TurnID: "t", Step: -1, Final: true, State: "completed", PromptSuggestion: "帮我复查一下"}
	for _, tc := range []struct {
		o   Offer
		has bool
	}{
		{enabled.ForAgent("codex"), true},
		{enabled.ForAgent("cc"), true},
		{enabled.ForAgent("agy"), false},
		{HostOffer(caps[:2]), false},
		{HostOffer(caps[1:]), false},
	} {
		q, ok := req.HostRequest(tc.o)
		if !ok || q.IncludePromptSuggestion != tc.has {
			t.Fatal("negotiation mismatch", tc.o)
		}
		_, sent := HostReply(&q, base, tc.o)
		_, shown := ClientReply(&q, &ReadResult{Delta: &base}, tc.o)
		if sent != tc.has || shown != tc.has {
			t.Fatal("wrong read extension", tc.o, sent, shown)
		}
	}
	for _, bad := range []string{" /compact", "/compact", "／compact", "!cmd", "a\nb", "a\u2028b", "abc\u2067", strings.Repeat("你", 171)} {
		d := base
		d.PromptSuggestion = bad
		if d.Valid() {
			t.Fatal("invalid suggestion accepted")
		}
	}
	for _, adjust := range []func(*message.Delta){
		func(d *message.Delta) { d.TurnID = "idle" },
		func(d *message.Delta) { d.Final = false },
		func(d *message.Delta) { d.State = "failed" },
		func(d *message.Delta) { d.ApprovalExpired = true },
	} {
		d := base
		adjust(&d)
		if d.Valid() {
			t.Fatal("unexpected prompt suggestion")
		}
	}
}

func TestReplyIdentityNegotiation(t *testing.T) {
	caps := []string{"agent.route", "session.read", "session.history", "message.send", "session.prompt-suggestion", "session.reply-key"}
	page := session.Page{SessionID: "s", Entries: []session.Entry{{Role: "assistant", Text: "a", Step: 1, ReplyKey: "0123456789abcdef01234567"}}}
	for _, name := range []string{"codex", "cc", "agy"} {
		for _, n := range []int{5, 6} {
			o := HostOffer(caps[:n]).ForAgent(name)
			want := name == "codex" && n == 6
			h, _ := HostRequest(SessionHistory{SessionID: "s"}, o)
			r, ok := HostReply(h, &page, o)
			if !ok || (r.(*session.Page).Entries[0].ReplyKey != "") != want || page.Entries[0].ReplyKey == "" {
				t.Fatal("reply key projection")
			}
			read, _ := SessionRead{SessionID: "s"}.HostRequest(o)
			if read.IncludeReplyKey != want {
				t.Fatal("reply key read negotiation")
			}
			d := message.Delta{TurnID: "t", SessionID: "s", Final: true, State: "completed", ReplyKey: page.Entries[0].ReplyKey}
			if _, ok := HostReply(&read, d, o); ok != want {
				t.Fatal("unexpected reply key")
			}
		}
	}
}

func TestSteerPositionIsNegotiatedForClaudeHistory(t *testing.T) {
	caps := []string{"agent.route", "session.history", "session.step", "session.steer-position"}
	entry := session.Entry{Role: "user", Step: 2, Text: "guide", Steer: &session.SteerPosition{Turn: "T", Through: 12}}
	page := session.Page{SessionID: "s", Entries: []session.Entry{entry}}
	for _, name := range []string{"cc", "codex", "agy"} {
		for _, list := range [][]string{caps, caps[:3], {"agent.route", "session.history", "session.steer-position"}} {
			o := HostOffer(list).ForAgent(name)
			want := name == "cc" && len(list) == 4
			q, ok := HostRequest(SessionHistory{SessionID: "s"}, o)
			if !ok || q.(*session.History).IncludeSteerPosition != want {
				t.Fatal("history marker request", name, list)
			}
			reply, ok := HostReply(q, &page, o)
			if !ok || (reply.(*session.Page).Entries[0].Steer != nil) != want || page.Entries[0].Steer == nil {
				t.Fatal("history projection", name, list)
			}
		}
	}
	for _, mark := range []session.SteerPosition{{Turn: "T"}, {Turn: "T", Through: -1}, {Turn: "idle", Through: 3}, {Through: 1}, {Turn: "T", Through: 1 << 53}} {
		page.Entries[0].Steer = &mark
		if page.Valid() {
			t.Fatal("invalid boundary", mark)
		}
	}
	page.Entries[0] = entry
	page.Entries[0].Role = "assistant"
	if page.Valid() {
		t.Fatal("unexpected assistant boundary")
	}
}
