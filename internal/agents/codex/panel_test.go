package codex

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"tapit/protocol"
	"tapit/protocol/session"
)

func TestPanelAttachmentIdentityAndBoundaries(t *testing.T) {
	b := panelBuilder{Panel: session.Panel{SessionID: prefix + tid, Project: "p"}}
	attach := func(kind, key string, fields object) {
		t.Helper()
		raw, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		b.attachment(panelAttachment{AttachmentType: kind, IdentityKey: key, Payload: raw})
	}
	for n := range 82 {
		attach("worktree", fmt.Sprintf("sensitive-key-%d", n), object{"root": fmt.Sprintf("/not-an-authorized-path/worktrees/%d", n), "workspaceRoot": "/outside/repo", "managed": false, "hostId": "local"})
	}
	attach("worktree", "sensitive-key-0", object{"root": "/outside/duplicate"})
	if len(b.Items) != 82 || b.Items[0].Title != "0" || b.Items[0].Branch != "" || b.Items[0].Detail != "repo" {
		t.Fatal("lost worktrees or inferred a checkout")
	}
	attach("pull_request", "private-id", object{"url": "https://github.com/owner/project/pull/43?token=PRIVATE", "root": nil, "headBranch": nil})
	attach("pull_request", "another-id", object{"url": "https://github.com/OWNER/project/pull/43#comment"})
	attach("pull_request", "different", object{"url": "https://github.com/owner/other/pull/43", "headBranch": "feature/name"})
	if len(b.Items) != 84 || b.Items[82].Title != "owner/project#43" || b.Items[82].URL != "https://github.com/owner/project/pull/43" || b.Items[82].Status != "" || b.Items[83].Branch != "feature/name" {
		t.Fatal("PR normalization or evidence")
	}
	for _, bad := range []string{
		"https://github.com/owner/project/issues/43", "https://github.com/owner/project/pull/43/files", "https://user:PRIVATE@github.com/owner/project/pull/43",
		"https://github.com.other.invalid/owner/project/pull/43", "http://github.com/owner/project/pull/43", "https://github.com/owner/../pull/43",
	} {
		attach("pull_request", "bad", object{"url": bad})
	}
	attach("browser_preview", "preview", object{"url": "http://127.0.0.1:1234/private"})
	if len(b.Items) != 85 || b.Items[84].Kind != "source" || b.Items[84].URL != "" || !b.Incomplete || !b.Valid() {
		t.Fatal("invalid link admitted or preview counted as an output")
	}
	for _, it := range b.Items {
		if it.CanOpen || it.CanSend || it.SessionID != "" || it.Project != "" {
			t.Fatal("metadata granted access")
		}
	}
	raw, _ := json.Marshal(b.Panel)
	for _, x := range []string{"PRIVATE", "private-id", "sensitive-key-", "not-an-authorized", "/outside", "127.0.0.1"} {
		if strings.Contains(string(raw), x) {
			t.Errorf("leaked %s", x)
		}
	}
}

func TestPanelMetadataProvenance(t *testing.T) {
	b := panelBuilder{Panel: session.Panel{SessionID: prefix + tid, Project: "p"}}
	add := func(r object) {
		t.Helper()
		var m panelMetadata
		body, _ := json.Marshal(object{"turnId": "t", "sourceItemId": "i", "record": r})
		if err := json.Unmarshal(body, &m); err != nil {
			t.Fatal(err)
		}
		b.metadata(m)
	}
	add(object{"type": "webSearch", "query": "PRIVATE", "viewedUrl": "https://docs.example.org/a#source", "links": []object{{"url": "https://docs.example.org/a", "title": "Docs"}, {"url": "file:///private/key"}, {"url": "https://docs.example.org/b"}}})
	add(object{"type": "mcpToolCall", "hasExplicitResourceActivities": true, "card": object{"type": "browserTool", "pageUrl": "https://example.org/PRIVATE"}, "resources": []object{{
		"activities": []string{"read", "updated", "created"}, "url": "https://docs.example.org/a", "title": "A",
	}}})
	add(object{"type": "toolCard", "card": object{"type": "page", "activity": "created", "pageId": "opaque", "title": "Report"}})
	add(object{"type": "attachment", "path": "/outside/folder/report.pdf"})
	add(object{"type": "generatedImage", "status": "completed", "failure": nil, "savedPath": "/outside/PRIVATE.png"})
	for _, kind := range []string{"command", "reasoning", "commentary", "steerInlineImage", "fileEdits", "agent"} {
		add(object{"type": kind, "text": "PRIVATE"})
	}
	add(object{"type": "generatedImage", "status": "failed", "failure": "PRIVATE"})
	add(object{"type": "toolCard", "card": object{"type": "environmentSetup", "secretNames": []string{"PRIVATE"}}})
	if !b.Valid() || len(b.Items) != 6 || b.Items[0].Title != "Docs" || b.Items[2].Kind != "artifact" || b.Items[3].Title != "Report" || b.Items[4].Title != "report.pdf" || b.Items[5].Kind != "artifact" {
		t.Fatalf("wrong classifications %+v", b.Items)
	}
	raw, _ := json.Marshal(b.Panel)
	if strings.Contains(string(raw), "PRIVATE") || strings.Contains(string(raw), "/outside") {
		t.Fatal("unapproved data on the wire")
	}
}

func TestPanelCurrentPlanOnly(t *testing.T) {
	c, s := example(t)
	s.syncTurn(turn{ID: "now", Status: "inProgress"})
	event := func(id, step, status string) {
		sendEvent(c, "turn/plan/updated", object{"threadId": tid, "turnId": id, "plan": []object{{"step": step, "status": status}}}, "")
	}
	event("now", "Run tests", "inProgress")
	event("other", "STALE", "pending")
	event("now", "IGNORE", "missing")
	q := protocol.StepsRead{SessionID: prefix + tid, TurnID: "now"}
	page, err := c.Steps(t.Context(), q)
	if err != nil || !page.Valid() || len(page.Plan) != 1 || page.Plan[0].Text != "Run tests" || page.Plan[0].State != "in_progress" {
		t.Fatal("live checklist", err, page.Plan)
	}
	event("now", "Run tests", "completed")
	if page.Plan[0].State != "in_progress" {
		t.Fatal("mutated a previously returned plan")
	}
	s.syncTurn(turn{ID: "next", Status: "inProgress"})
	event("now", "STALE", "completed")
	if len(s.telemetry.plan) != 0 {
		t.Fatal("checklist leaked to the next turn")
	}
}

func TestPanelScopeAndOptionalData(t *testing.T) {
	for _, mode := range []string{"dormant", "loaded", "revoked", "moved", "wrong-project"} {
		t.Run(mode, func(t *testing.T) {
			f := newSessionFixtureWithCatalog(t, true)
			p := f.project
			q := session.PanelRead{SessionID: prefix + tid, Project: p.ID}
			if mode == "wrong-project" {
				q.Project = "other"
			}
			finished := make(chan struct{})
			var out session.Panel
			var err error
			go func() { out, err = f.client.Panel(t.Context(), q); close(finished) }()
			checked, metadata := 0, 0
			timeout := time.After(3 * time.Second)
			for {
				select {
				case <-finished:
					if mode == "revoked" || mode == "moved" || mode == "wrong-project" {
						if !errors.Is(err, errUnavailable) || len(out.Items) > 0 {
							t.Fatal("no authorization", err, out)
						}
						return
					}
					if err != nil || !out.Valid() || !out.Incomplete || checked < 2 || metadata != 2 {
						t.Fatal("snapshot", err, out, checked, metadata)
					}
					counts := map[string]int{}
					for _, v := range out.Items {
						counts[v.Kind]++
					}
					if counts["pr"] != 1 || counts["branch"] != 1 || counts["source"] != 1 || counts["goal"] != 1 || counts["terminal"] != map[bool]int{true: 1}[mode == "loaded"] {
						t.Fatal(counts)
					}
					return
				case call := <-f.calls:
					var req struct {
						ThreadID, Cursor  string
						IncludeTurns      bool
						IncludedThreadIDs []string
					}
					if json.Unmarshal(call.Params, &req) != nil || req.IncludeTurns || req.ThreadID != "" && req.ThreadID != tid {
						t.Fatal("unsafe metadata scope", call.Method)
					}
					switch call.Method {
					case "thread/list":
						rows := []thread{}
						if len(req.IncludedThreadIDs) > 0 {
							checked++
							if checked == 1 || mode != "revoked" {
								rows = append(rows, f.row(tid))
							}
						}
						call.reply(object{"data": rows})
					case "thread/read":
						cwd, state := p.Dir, "notLoaded"
						if mode == "moved" {
							cwd += "/other"
						}
						if mode == "loaded" {
							state = "idle"
						}
						call.reply(object{"thread": object{"id": tid, "cwd": cwd, "projectId": p.Native, "source": "appServer", "status": object{"type": state}, "gitInfo": object{"branch": "main"}}})
					case "thread/goal/get":
						call.reply(object{"goal": object{"threadId": tid, "objective": "Run tests", "status": "active"}})
					case "thread/attachment/list":
						call.reply(object{"data": []object{{"attachmentType": "pull_request", "identityKey": "key", "payload": object{"url": "https://github.com/owner/repo/pull/1"}}}})
					case "thread/backgroundTerminals/list":
						if mode != "loaded" {
							t.Fatal("probed dormant terminal")
						}
						call.reply(object{"data": []object{{"cwd": p.Dir, "processId": "process", "command": "PRIVATE"}}})
					case "thread/metadata/list":
						metadata++
						if req.Cursor == "" {
							call.reply(object{"data": []object{}, "nextCursor": "next", "unavailableTurnIds": []string{"gap"}})
						} else {
							call.reply(object{"data": []object{{"turnId": "turn", "record": object{"type": "webSearch", "viewedUrl": "https://example.org"}}}, "nextCursor": "next"})
						}
					default:
						t.Fatal("unexpected operation", call.Method)
					}
				case <-timeout:
					t.Fatal("metadata read did not terminate")
				}
			}
		})
	}
}

func TestPanelBranchAndWorktreeLabels(t *testing.T) {
	f, _ := checkoutFixture(t)
	b := panelBuilder{Panel: session.Panel{SessionID: prefix + tid, Project: f.project.ID}}
	b.environment(t.Context(), f.project, thread{}, "release")
	if !b.Valid() || len(b.Items) != 2 || b.Items[0].Status != "current" || b.Items[0].Branch != "main" || b.Items[1].Status == "current" || b.Items[1].Branch != "release" {
		t.Fatal("creation snapshot replaced the live branch", b.Items)
	}
	// A binding is resolved before presentation. Do not inspect its main
	// repository to infer a branch for a linked or detached checkout.
	b = panelBuilder{Panel: session.Panel{SessionID: prefix + tid, Project: f.project.ID}}
	checkout := f.project.checkout(f.project.Dir + "-checkout")
	b.environment(t.Context(), checkout, thread{}, "")
	payload, _ := json.Marshal(object{"hostId": "local", "root": checkout.Dir})
	b.attachment(panelAttachment{ID: "link", AttachmentType: "worktree", Payload: payload})
	if !b.Valid() || len(b.Items) != 1 || b.Items[0].Kind != "worktree" || b.Items[0].Status != "current" || b.Items[0].Branch != "" {
		t.Fatal("duplicated or mislabeled linked checkout", b.Items)
	}
}

func TestPanelDisplayAndFrameLimits(t *testing.T) {
	for _, value := range []string{"https://foo.local/", "http://[::1]/", "https://host:99999/", "http://user:pass@host/", "https://example.org/a%0afoo", "javascript:void(0)", "https://example.org/.env"} {
		if link, _ := panelLink(value); link != "" {
			t.Errorf("unsafe link %q", link)
		}
	}
	for _, title := range []string{"Example", strings.Repeat("山", 300)} {
		b := panelBuilder{Panel: session.Panel{SessionID: prefix + tid, Project: "p"}}
		for n := range 320 {
			b.add("source", fmt.Sprint(n), panelText(title), "", "", "")
		}
		if !b.Incomplete || !b.Valid() {
			t.Fatal("bad overfull panel", len(b.Items))
		}
		if _, err := (protocol.Frame{ID: "panel", ReplyTo: "read", Body: b.Panel}).Encode(); err != nil {
			t.Fatal("panel exceeded frame", err)
		}
	}
}
