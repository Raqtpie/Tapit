package agy

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"tapit/internal/agents"
	"tapit/protocol/session"
)

// Render the shipping Link and call Start over its private socket. The only
// host is a loopback fixture. Set TAPIT_TEST_AGY_SLOW_START=1 to exercise
// five independent HTTP calls whose total exceeds the former 16s deadline.
func TestLinkStartFromRenderedBundle(t *testing.T) {
	t.Run("legacy", func(t *testing.T) { testLinkStart(t, false) })
	if os.Getenv("TAPIT_TEST_AGY_SLOW_START") != "1" {
		t.Run("sidecar_metadata", func(t *testing.T) { testLinkStart(t, true) })
	}
}

func testLinkStart(t *testing.T, helper bool) {
	t.Helper()
	root, err := os.MkdirTemp("/private/tmp", "tapit-start-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	a := Adapter{Home: root}
	state := a.root()
	home := filepath.Join(root, "home")
	host := filepath.Join(home, ".gemini", "antigravity")
	bin := filepath.Join(root, "bin")
	for _, dir := range []string{state, host, bin} {
		if err = os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	project, sid, owner := uuid.NewString(), uuid.NewString(), uuid.NewString()
	scope, err := json.Marshal(access{Installation: newInstallation(state, owner, "projects", "", false),
		PermissionSwitch: true, PermissionModes: []string{"review", "auto"},
		Projects: []session.Project{{ID: project, Name: "fixture", CanCreate: true}}})
	if err != nil {
		t.Fatal(err)
	}
	for n, data := range map[string]string{"owner": owner, "enabled": "projects", "scope.json": string(scope)} {
		if err = save(filepath.Join(state, n), []byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	plugin := filepath.Join(state, "plugin")
	if err = renderPlugin(state, plugin, owner, "projects", "", false); err != nil {
		t.Fatal(err)
	}
	help := "  send-message"
	expectedCalls := int32(5)
	if helper {
		help += "\\n  get-conversation-metadata <conversation_id>"
		expectedCalls--
	}
	stub := `#!/usr/bin/python3 -I
import json,sys
if sys.argv[1:] == ["--help"]:
    print("` + help + `")
    sys.exit(0)
if sys.argv[1] == "get-conversation-metadata":
    assert sys.argv[2:] == ["` + sid + `"]
    meta = dict(rootConversationId=sys.argv[2], projectId="` + project + `", parentConversationId="", nestingDepth=0)
    print(json.dumps(dict(response=dict(conversationMetadata=dict(metadata=meta)))))
    sys.exit(0)
with open('argv','a') as f: print(json.dumps(sys.argv[1:]),file=f)
`
	if err = os.WriteFile(filepath.Join(bin, "agentapi"), []byte(stub), 0700); err != nil {
		t.Fatal(err)
	}
	index, err := sql.Open("sqlite", filepath.Join(host, "conversation_summaries.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	if _, err = index.Exec("CREATE TABLE conversation_summaries(conversation_id,project_id,source,nesting_depth,killed,step_count,status,not_fully_idle,title,last_modified_time,raw_summary)"); err != nil {
		t.Fatal(err)
	}
	var calls, starts, merges, deletes atomic.Int32
	summary := func(id, ann string) []byte {
		return []byte("\x22\x24" + id + "\x7a" + string(rune(len(ann))) + ann)
	}
	insert := func(id string) error {
		_, e := index.Exec("INSERT INTO conversation_summaries VALUES(?,?,'',0,0,0,'CASCADE_RUN_STATUS_IDLE',0,'fixture',1,?)", id, project, summary(id, ""))
		return e
	}
	presetID, failedID, archiveID, deleteID := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	renameID := uuid.NewString()
	slow := os.Getenv("TAPIT_TEST_AGY_SLOW_START") == "1"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if slow {
			time.Sleep(3350 * time.Millisecond)
		}
		var reply any
		var body struct {
			ConversationID string         `json:"conversationId"`
			CascadeID      string         `json:"cascadeId"`
			Merge          bool           `json:"mergeAnnotations"`
			Annotations    map[string]any `json:"annotations"`
		}
		if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
			t.Error(e)
		}
		switch filepath.Base(r.URL.Path) {
		case "ReadProjects":
			reply = map[string]any{"projects": []any{map[string]any{"id": project, "name": "fixture"}}}
		case "GetCascadeModelConfigData":
			reply = map[string]any{"clientModelConfigs": []any{map[string]any{"modelId": "fixture-low", "modelOrAlias": map[string]any{"model": "MODEL_EXAMPLE"}}}}
		case "StartCascade":
			id := sid
			switch starts.Add(1) {
			case 2:
				id = presetID
			case 3:
				id = failedID
			}
			if e := insert(id); e != nil {
				t.Error(e)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			reply = map[string]any{"cascadeId": id}
		case "GetConversationMetadata":
			id := body.ConversationID
			reply = map[string]any{"trajectoryId": id, "metadata": map[string]any{"rootConversationId": id, "projectId": project}}
		case "UpdateConversationAnnotations":
			merges.Add(1)
			ann := ""
			switch {
			case body.CascadeID == renameID && body.Annotations["title"] == "新标题":
				ann = "\x0a\x09新标题"
				if _, e := index.Exec("UPDATE conversation_summaries SET title=? WHERE conversation_id=?", body.Annotations["title"], renameID); e != nil {
					t.Error(e)
				}
			case body.CascadeID == archiveID && body.Annotations["archived"] == true:
				ann = "\x20\x01"
			case body.CascadeID == presetID && body.Annotations["permissionPreset"] == "AGENT_PERMISSION_PRESET_AUTO":
				ann = "\x98\x01\x06"
			case body.CascadeID == failedID:
				w.WriteHeader(http.StatusConflict)
				return
			}
			if !body.Merge || len(body.Annotations) != 1 || ann == "" {
				t.Error("unexpected annotation merge")
			}
			if _, e := index.Exec("UPDATE conversation_summaries SET raw_summary=? WHERE conversation_id=?", summary(body.CascadeID, ann), body.CascadeID); e != nil {
				t.Error(e)
			}
			reply = struct{}{}
		case "DeleteCascadeTrajectory":
			deletes.Add(1)
			if body.CascadeID != deleteID {
				t.Error("unexpected delete target")
			}
			if _, e := index.Exec("DELETE FROM conversation_summaries WHERE conversation_id=?", body.CascadeID); e != nil {
				t.Error(e)
			}
			reply = struct{}{}
		default:
			t.Errorf("unexpected host method %s", r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if e := json.NewEncoder(w).Encode(reply); e != nil {
			t.Error(e)
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/python3", "-IB", "worker.py")
	cmd.Dir = filepath.Join(plugin, "sidecars", "link")
	cmd.Env = []string{"HOME=" + home, "TMPDIR=" + root, "PATH=" + bin,
		"ANTIGRAVITY_LS_ADDRESS=" + server.URL, "ANTIGRAVITY_CSRF_TOKEN=synthetic"}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	var c *Client
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); {
		r, e := a.Open(ctx)
		if e == nil {
			c = r.(*Client)
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if c == nil {
		t.Fatal("sidecar never became available")
	}
	defer c.Close()
	start := session.Start{Agent: "agy", Project: "unavailable", Model: "fixture-low", Text: "- item\n- second"}
	var linkErr *LinkError
	if _, err = c.Start(ctx, start); !errors.As(err, &linkErr) || linkErr.Code != "project_unavailable" || calls.Load() != 0 {
		t.Fatalf("unexpected rejection: %v", err)
	}
	start.Project = project
	now := time.Now()
	info, err := c.Start(ctx, start)
	if err != nil || info.ID != sid || info.Project != project || !info.Created || starts.Load() != 1 || calls.Load() != expectedCalls {
		t.Fatalf("start: %v (%d calls, %d creations)", err, calls.Load(), starts.Load())
	}
	if slow && time.Since(now) < 16*time.Second {
		t.Fatal("slow path not exercised")
	}
	var args []string
	argBytes, err := os.ReadFile(filepath.Join(cmd.Dir, "argv"))
	if err != nil || json.Unmarshal(argBytes, &args) != nil || strings.Count(string(argBytes), "\n") != 1 ||
		!slices.Equal(args, []string{"send-message", "--as-user", "--model=fixture-low", "--", sid, start.Text}) {
		t.Fatal("agentapi did not get one intact message", err)
	}
	t.Logf("%d direct RPCs, 1 allocation and 1 recorded send in %s", calls.Load(), time.Since(now).Round(time.Millisecond))
	if slow {
		return
	}
	for _, name := range []string{"permission.start", "session.archive", "session.delete", "session.rename"} {
		if !slices.Contains(c.Capabilities(), name) {
			t.Fatal("missing", name)
		}
	}
	start.Permission = "turbo"
	if _, err = c.Start(ctx, start); !errors.Is(err, agents.ErrStartNotDispatched) || starts.Load() != 1 {
		t.Fatal("undelegated permission allocated a session", err)
	}
	start.Permission = "auto"
	if info, err = c.Start(ctx, start); err != nil || info.ID != presetID {
		t.Fatal("initial preset", err)
	}
	if _, err = c.Start(ctx, start); !errors.Is(err, agents.ErrStartNotDispatched) {
		t.Fatal("rejected preset was ambiguous", err)
	}
	argBytes, err = os.ReadFile(filepath.Join(cmd.Dir, "argv"))
	if err != nil || strings.Count(string(argBytes), "\n") != 2 || !strings.Contains(string(argBytes), presetID) || strings.Contains(string(argBytes), failedID) {
		t.Fatal("wrong recorded prompts", err)
	}
	if insert(renameID) != nil || insert(archiveID) != nil || insert(deleteID) != nil {
		t.Fatal("fixture")
	}
	snapshot, err := c.List(ctx, session.List{Agent: "agy"})
	if err != nil || len(snapshot.Projects) != 1 || !slices.Equal(snapshot.Projects[0].StartPermissions, []string{"review", "auto"}) {
		t.Fatal("project options", err)
	}
	for action, id := range map[string]string{"rename": renameID, "archive": archiveID, "delete": deleteID} {
		if !slices.ContainsFunc(snapshot.Sessions, func(row session.Info) bool { return row.ID == id && row.CanArchive && row.CanDelete && row.CanRename }) {
			t.Fatal("missing offer", action)
		}
		q := session.Manage{SessionID: id, Project: project, Action: action}
		if action == "rename" {
			q.Title = "新标题"
		}
		if c.Manage(ctx, q) == nil {
			t.Fatal("missing confirmation accepted")
		}
		q.Confirmed = true
		if err = c.Manage(ctx, q); err != nil || c.Manage(ctx, q) == nil {
			t.Fatal(action, err)
		}
	}
	if merges.Load() != 4 || deletes.Load() != 1 {
		t.Fatal("unexpected host mutation count")
	}
}
