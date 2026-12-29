package agy

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"tapit/internal/agents"
	"tapit/protocol"
	"tapit/protocol/session"
)

func TestWorktreeRequiresUpdatedProjectLink(t *testing.T) {
	q := session.Start{Agent: "agy", Project: uuid.NewString(), Text: "test", Worktree: &session.Worktree{Base: "main", Revision: strings.Repeat("a", 40)}}
	for _, c := range []*Client{
		{sessionID: "projects", CreateEnabled: true},
		{sessionID: uuid.NewString(), CreateEnabled: true, WorktreeEnabled: true},
		{sessionID: "projects", WorktreeEnabled: true},
	} {
		if _, err := c.Start(t.Context(), q); !errors.Is(err, agents.ErrStartNotDispatched) {
			t.Fatal("dispatched to incompatible Link", err)
		}
	}
}

// A rendered Link, a local throwaway Git repository and a fake AGY native
// endpoint exercise the entire prompt-release handshake. No actual host.
func TestWorktreeLink(t *testing.T) {
	type obj = map[string]any
	root, err := os.MkdirTemp("/private/tmp", "tapit-agy-tree-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	a := Adapter{Home: root}
	home := filepath.Join(root, "home")
	host := filepath.Join(home, ".gemini", "antigravity")
	projects := filepath.Join(home, ".gemini", "config", "projects")
	repo := filepath.Join(root, "git project")
	bin := filepath.Join(root, "bin")
	for _, d := range []string{a.root(), host, projects, repo, bin} {
		if e := os.MkdirAll(d, 0700); e != nil {
			t.Fatal(e)
		}
	}
	git := func(args ...string) string {
		cmd := exec.Command("/usr/bin/git", args...)
		cmd.Dir = repo
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
		b, e := cmd.CombinedOutput()
		if e != nil {
			t.Errorf("fixture git %s: %v %s", args[0], e, b)
		}
		return strings.TrimSpace(string(b))
	}
	git("init", "-b", "main")
	commit := func() {
		git("-c", "user.name=Fixture", "-c", "user.email=test@example.invalid", "commit", "--allow-empty", "-m", "fixture")
	}
	commit()
	base := git("rev-parse", "HEAD")
	git("branch", "feature/selected")
	commit()
	original := git("rev-parse", "HEAD")
	sibling := filepath.Join(root, "existing")
	git("worktree", "add", "--detach", sibling, base)
	project, owner := uuid.NewString(), uuid.NewString()
	uri := func(path string) string { return (&url.URL{Scheme: "file", Path: path}).String() }
	resource := func(path string) obj { return obj{"gitFolder": obj{"folderUri": uri(path), "allowWrite": true}} }
	item := obj{"id": project, "name": "Fixture", "backendType": "BACKEND_TYPE_LOCAL", "projectResources": obj{"resources": []obj{resource(repo)}}}
	descriptor := filepath.Join(projects, project+".json")
	cfg := access{Installation: newInstallation(a.root(), owner, "projects", "", false), Projects: []session.Project{{ID: project, Name: "Fixture", CanCreate: true}}}
	data, _ := json.Marshal(cfg)
	for n, b := range map[string]string{"owner": owner, "enabled": "projects", "scope.json": string(data)} {
		if err := save(filepath.Join(a.root(), n), []byte(b)); err != nil {
			t.Fatal(err)
		}
	}
	data, _ = json.Marshal(item)
	if err = os.WriteFile(descriptor, data, 0600); err != nil {
		t.Fatal(err)
	}
	plugin := filepath.Join(a.root(), "plugin")
	if err = renderPlugin(a.root(), plugin, owner, "projects", "", false); err != nil {
		t.Fatal(err)
	}
	stub := "#!/usr/bin/python3 -I\nimport json,sys\nwith open('sent','a') as f: print(json.dumps(sys.argv[1:]), file=f)\n"
	if err = os.WriteFile(filepath.Join(bin, "agentapi"), []byte(stub), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(host, "conversation_summaries.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TABLE conversation_summaries(conversation_id,project_id,source,nesting_depth,killed,step_count,status,not_fully_idle,title,last_modified_time,raw_summary,workspace_uris)"); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var mode, sid, child, env string
	var creates, binds, starts int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var b obj
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			t.Error(err)
			return
		}
		answer := obj{}
		switch filepath.Base(r.URL.Path) {
		case "ReadProjects":
			answer = obj{"projects": []obj{item}}
			if mode == "multi" || mode == "remote" {
				copy := obj{"id": project, "name": "Fixture", "projectResources": obj{"resources": []obj{resource(repo)}}}
				if mode == "multi" {
					copy["projectResources"] = obj{"resources": []obj{resource(repo), resource(sibling)}}
				} else {
					copy["backendType"] = "BACKEND_TYPE_REMOTE_CONTROL"
				}
				answer = obj{"projects": []obj{copy}}
			}
		case "GetProjectTrustStatus":
			answer = obj{"status": obj{"isProjectTrusted": mode != "untrusted"}}
		case "GetCascadeModelConfigData":
			answer = obj{"clientModelConfigs": []obj{{"modelId": "fixture-low", "modelOrAlias": obj{"model": "MODEL_EXAMPLE"}}}}
		case "CreateWorktree":
			creates++
			if b["repoUri"] != uri(repo) || b["baseBranchName"] != "feature/selected" || len(b) != 3 {
				t.Error("unexpected checkout arguments")
			}
			child = filepath.Join(root, b["worktreeName"].(string))
			start := base
			if mode == "wrong-base" {
				start = original
			}
			git("worktree", "add", "--detach", child, start)
			answer = obj{"worktreeDirUri": uri(child), "worktreeName": b["worktreeName"]}
			if mode == "reuse" {
				answer["worktreeDirUri"] = uri(sibling)
			}
			if mode == "same-folder" {
				answer["worktreeDirUri"] = uri(repo)
			}
		case "AddEnvironmentToProject":
			binds++
			e := b["environment"].(obj)
			env = e["id"].(string)
			if b["projectId"] != project {
				t.Error("wrong project")
			}
			if mode == "wrong-binding" {
				e["resources"] = obj{"resources": []obj{resource(repo)}}
			}
			item["environments"] = obj{"environments": []obj{e}}
		case "StartCascade":
			starts++
			conf := b["projectEnvConfig"].(obj)
			if len(conf) != 2 || conf["projectId"] != project || conf["environmentId"] != env || len(b) != 3 {
				t.Errorf("unsafe start: %v", b)
			}
			sid = uuid.NewString()
			dirs := []string{uri(child)}
			row := dirs
			if mode == "wrong-index" {
				row = []string{uri(repo)}
			}
			encoded, _ := json.Marshal(row)
			if _, e := db.Exec("INSERT INTO conversation_summaries VALUES(?,?,'',0,0,0,'CASCADE_RUN_STATUS_IDLE',0,'fixture',1,NULL,?)", sid, project, string(encoded)); e != nil {
				t.Error(e)
			}
			if mode == "default-env" {
				dirs = []string{uri(repo)}
			}
			answer = obj{"cascadeId": sid, "projectEnvInfo": obj{"environmentId": env, "workspaceUris": dirs}}
		case "GetConversationMetadata":
			if b["conversationId"] != sid {
				t.Error("wrong ID")
			}
			meta := obj{"rootConversationId": sid, "projectId": project, "environmentId": env, "workspaceUris": []string{uri(child)}}
			if mode == "redirect" {
				meta["environmentId"] = uuid.NewString()
			}
			if mode == "revoked" {
				if err := os.WriteFile(filepath.Join(a.root(), "owner"), []byte(uuid.NewString()), 0600); err != nil {
					t.Error(err)
				}
			}
			if mode == "moved-base" {
				git("branch", "-f", "feature/selected", original)
			}
			answer = obj{"trajectoryId": sid, "metadata": meta}
		default:
			t.Errorf("unexpected method %s", r.URL.Path)
			w.WriteHeader(400)
			return
		}
		if e := json.NewEncoder(w).Encode(answer); e != nil {
			t.Error(e)
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/python3", "-IB", "worker.py")
	cmd.Dir = filepath.Join(plugin, "sidecars", "link")
	cmd.Env = []string{"HOME=" + home, "TMPDIR=" + root, "PATH=" + bin, "ANTIGRAVITY_LS_ADDRESS=" + server.URL, "ANTIGRAVITY_CSRF_TOKEN=synthetic"}
	cmd.Stderr = os.Stderr
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	var c *Client
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); {
		runtime, e := a.Open(ctx)
		if e == nil {
			c = runtime.(*Client)
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if c == nil || !c.WorktreeEnabled {
		t.Fatal("worktree Link not available")
	}
	defer c.Close()
	q := session.WorkspaceRead{Agent: "agy", Project: project}
	available, err := c.Workspace(ctx, q)
	if err != nil || available.Current != "main" || !slices.Contains(available.Branches, session.Branch{Name: "feature/selected", Revision: base}) {
		t.Fatalf("workspace: %+v, %v", available, err)
	}
	for _, id := range []string{session.GeneralProject, uuid.NewString()} {
		if _, e := c.Workspace(ctx, session.WorkspaceRead{Agent: "agy", Project: id}); e == nil {
			t.Fatal("unauthorized workspace")
		}
	}
	req := session.Start{Agent: "agy", Project: project, Model: "fixture-low", Text: "sample", Worktree: &session.Worktree{Base: "feature/selected", Revision: base}}
	for _, tc := range []struct {
		name string
		want string
	}{
		{"multi", "0/0/0"}, {"remote", "0/0/0"}, {"reuse", "1/0/0"}, {"revoked", "1/1/1"},
		{"untrusted", "0/0/0"}, {"stale", "0/0/0"}, {"same-folder", "1/0/0"}, {"wrong-base", "1/0/0"},
		{"wrong-binding", "1/1/0"}, {"default-env", "1/1/1"}, {"wrong-index", "1/1/1"}, {"redirect", "1/1/1"},
		{"moved-base", "1/1/1"}, {"success", "1/1/1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mu.Lock()
			mode = tc.name
			creates, binds, starts = 0, 0, 0
			mu.Unlock()
			req.Worktree.Revision = base
			if tc.name == "stale" {
				req.Worktree.Revision = original
			}
			if tc.name == "success" {
				git("branch", "-f", "feature/selected", base)
			}
			info, err := c.Start(ctx, req)
			if tc.name == "revoked" {
				if e := os.WriteFile(filepath.Join(a.root(), "owner"), []byte(owner), 0600); e != nil {
					t.Fatal(e)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if counts := fmt.Sprintf("%d/%d/%d", creates, binds, starts); counts != tc.want {
				t.Fatalf("operations %s, want %s, %v", counts, tc.want, err)
			}
			data, _ := os.ReadFile(filepath.Join(cmd.Dir, "sent"))
			if tc.name != "success" {
				if err == nil || len(data) != 0 {
					t.Fatal("unsafe send", err)
				}
				return
			}
			if err != nil || info.ID != sid || info.Project != project || !info.Created {
				t.Fatalf("creation: %+v, %v", info, err)
			}
			var argv []string
			if json.Unmarshal(data, &argv) != nil || !slices.Equal(argv, []string{"send-message", "--as-user", "--model=fixture-low", "--", sid, "sample"}) {
				t.Fatal("expected one message to verified session")
			}
		})
	}
	mu.Lock()
	defer mu.Unlock()
	// After the first turn, only changes in the new tree can be surfaced.
	field := func(tag int, value string) string {
		p := binary.AppendUvarint(nil, uint64(tag<<3|2))
		p = binary.AppendUvarint(p, uint64(len(value)))
		return string(p) + value
	}
	row := func(environment string) {
		metadata := field(6, sid) + field(7, uri(child)) + field(18, project) + field(19, environment)
		raw := []byte(field(4, sid) + field(17, metadata))
		if _, e := db.Exec("UPDATE conversation_summaries SET raw_summary=? WHERE conversation_id=?", raw, sid); e != nil {
			t.Fatal(e)
		}
	}
	row(env)
	descriptorData, _ := json.Marshal(item)
	if e := os.WriteFile(descriptor, descriptorData, 0600); e != nil {
		t.Fatal(e)
	}
	for _, file := range []string{filepath.Join(repo, "outside.txt"), filepath.Join(child, "inside.txt")} {
		if e := os.WriteFile(file, []byte("example\n"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	read := protocol.ChangesRead{SessionID: sid, Scope: "workspace"}
	changes, err := c.Changes(ctx, read)
	if err != nil || len(changes.Files) != 1 || changes.Files[0].Path != "inside.txt" {
		t.Fatalf("child changes: %+v, %v", changes, err)
	}
	checkPanel := func(want bool) {
		t.Helper()
		panel, e := c.Panel(ctx, session.PanelRead{SessionID: sid, Project: project})
		if e != nil {
			t.Fatalf("project panel: %v", e)
		}
		current := slices.ContainsFunc(panel.Items, func(item session.PanelItem) bool {
			return item.Kind == "worktree" && item.Status == "current"
		})
		if current != want {
			t.Fatalf("panel worktree %t, expected %t: %+v", current, want, panel)
		}
	}
	checkPanel(true)
	row(uuid.NewString())
	if _, e := c.Changes(ctx, read); e == nil {
		t.Fatal("read after environment changed")
	}
	row(env)
	if e := os.WriteFile(descriptor, data, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := c.Changes(ctx, read); e == nil {
		t.Fatal("read after native project lost environment")
	}
	if e := os.WriteFile(descriptor, descriptorData, 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Rename(filepath.Join(child, ".git"), filepath.Join(child, ".old")); e != nil {
		t.Fatal(e)
	}
	if _, e := c.Changes(ctx, read); e == nil {
		t.Fatal("read after checkout unlinked")
	}
	checkPanel(false)
	if git("rev-parse", "HEAD") != original || git("branch", "--show-current") != "main" {
		t.Fatal("changed source checkout")
	}
}
