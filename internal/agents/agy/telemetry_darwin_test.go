package agy

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"tapit/protocol"
	"tapit/protocol/session"
)

// Exercise production rendering, a real Link process, the Go client, SQLite
// and a local Git repository with no network, AGY installation or login.
func TestLinkTelemetryRendered(t *testing.T) {
	tmp, err := os.MkdirTemp("/private/tmp", "tapit-observe-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmp)
	a := Adapter{Home: tmp}
	host, projectDir := filepath.Join(tmp, ".gemini", "antigravity"), filepath.Join(tmp, "sample project")
	sid, project, owner := uuid.NewString(), uuid.NewString(), uuid.NewString()
	plugin := filepath.Join(a.root(), "plugin")
	logs := filepath.Join(host, "brain", sid, ".system_generated", "logs")
	config := filepath.Join(tmp, ".gemini", "config", "projects")
	for _, dir := range []string{a.root(), filepath.Join(host, "conversations"), logs, config, projectDir} {
		if err = os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err = renderPlugin(a.root(), plugin, owner, "projects", "", false); err != nil {
		t.Fatal(err)
	}
	uri := (&url.URL{Scheme: "file", Path: projectDir}).String()
	write := func(path, value string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(a.root(), "enabled"), "projects")
	write(filepath.Join(a.root(), "owner"), owner)
	write(filepath.Join(a.root(), "scope.json"), fmt.Sprintf(`{"projects":[{"id":%q,"name":"demo","can_create":false}]}`, project))
	write(filepath.Join(config, project+".json"), fmt.Sprintf(`{"id":%q,"name":"demo","projectResources":{"resources":[{"gitFolder":{"folderUri":%q}}]}}`, project, uri))
	db, err := sql.Open("sqlite", filepath.Join(host, "conversation_summaries.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`CREATE TABLE conversation_summaries(conversation_id,project_id,source,nesting_depth,
		parent_conversation_id,killed,step_count,status,not_fully_idle,workspace_uris);
		INSERT INTO conversation_summaries VALUES(?,?,'',0,'',0,6,'CASCADE_RUN_STATUS_IDLE',0,?)`, sid, project, fmt.Sprintf("[%q]", uri)); err != nil {
		t.Fatal(err)
	}
	trace, err := sql.Open("sqlite", filepath.Join(host, "conversations", sid+".db"))
	if err != nil {
		t.Fatal(err)
	}
	defer trace.Close()
	if _, err = trace.Exec(`CREATE TABLE steps(idx,step_type,status,step_payload);
		INSERT INTO steps VALUES(0,14,3,NULL),(1,15,3,NULL),(2,132,3,NULL),(3,132,3,NULL),(4,132,3,NULL),(5,132,3,NULL)`); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(logs, "transcript.jsonl"), fmt.Sprintf(`{"step_index":0,"type":"USER_INPUT","status":"DONE"}
{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","thinking":"HIDDEN","input_tokens":7,"cache_read_tokens":300,"output_tokens":20,"tool_calls":[{"name":"write_file","args":{"Path":%q,"Content":"HIDDEN"}},{"name":"run_command","args":{"CommandLine":"go test ./...","toolSummary":"HIDDEN"}},{"name":"read_file","args":{"Path":%q}},{"name":"run_command","args":{"CommandLine":"go test"}}]}
{"step_index":2,"type":"GENERIC","status":"DONE","content":"HIDDEN"}
{"step_index":3,"type":"GENERIC","status":"DONE","content":"ok"}
{"step_index":4,"type":"GENERIC","status":"DONE","content":"package public_sample\n"}
{"step_index":5,"type":"GENERIC","status":"DONE","content":"header\npassword=HIDDEN"}
`, filepath.Join(projectDir, "one.go"), filepath.Join(projectDir, "two.go")))
	git := exec.Command("git", "init", "--quiet")
	git.Dir = projectDir
	git.Env = []string{"HOME=" + tmp, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_ALLOW_PROTOCOL="}
	if err = git.Run(); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(projectDir, "one.go"), "package sample\n")
	write(filepath.Join(projectDir, "two.go"), "package untouched\n")
	write(filepath.Join(projectDir, ".env"), "HIDDEN\n")
	if err = os.WriteFile(filepath.Join(tmp, "agentapi"), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/python3", "-IB", "worker.py")
	cmd.Dir = filepath.Join(plugin, "sidecars", "link")
	cmd.Env = []string{"HOME=" + tmp, "TMPDIR=" + tmp, "PATH=" + tmp}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	var client *Client
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); {
		if r, e := a.Open(ctx); e == nil {
			client = r.(*Client)
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if client == nil {
		t.Fatal("Link did not start")
	}
	defer client.Close()
	for _, capability := range []string{"session.step", "session.context", "session.changes", "message.steer", "session.panel"} {
		if !slices.Contains(client.Capabilities(), capability) || slices.Contains((&Client{}).Capabilities(), capability) {
			t.Fatal("unexpected capability", capability)
		}
	}
	panel, err := client.Panel(ctx, session.PanelRead{SessionID: sid, Project: project})
	if err != nil || !panel.Incomplete || len(panel.Items) != 1 || panel.Items[0].Kind != "environment" ||
		panel.Items[0].Title != "sample project" {
		t.Fatal("expected a partial panel from an older index without raw summaries", panel, err)
	}
	steps, err := client.Steps(ctx, protocol.StepsRead{SessionID: sid, TurnID: "0"})
	if err != nil || len(steps.Steps) != 4 || steps.Steps[0].Summary != "one.go" || steps.Steps[0].Tool != "write" || steps.Steps[0].DurationMS != nil {
		t.Fatal("invalid tool observation", steps, err)
	}
	if steps.Steps[1].Command != "go test ./..." || steps.Steps[1].Output != "ok" ||
		steps.Steps[2].Summary != "two.go" || steps.Steps[2].Output != "package public_sample\n" ||
		steps.Steps[3].Command != "go test" || steps.Steps[3].Output != "header\n[redacted]" {
		t.Fatal("public details unavailable or unsafe data exposed")
	}
	usage, err := client.Context(ctx, protocol.ContextRead{SessionID: sid})
	if err != nil || usage.UsedTokens == nil || *usage.UsedTokens != 327 || usage.LimitTokens != nil {
		t.Fatal("unexpected context", err)
	}
	changes, err := client.Changes(ctx, protocol.ChangesRead{SessionID: sid, Scope: "turn", TurnID: "0"})
	if err != nil || len(changes.Files) != 1 || changes.Files[0].Path != "one.go" || changes.Files[0].Diff == nil || !strings.Contains(*changes.Files[0].Diff, "+package sample") {
		t.Fatal("turn did not fetch its own observed path", changes, err)
	}
	branch, err := client.Changes(ctx, protocol.ChangesRead{SessionID: sid, Scope: "branch"})
	if err != nil || len(branch.Files) != 2 || branch.Scope != "workspace" {
		t.Fatal("expected workspace fallback", branch, err)
	}
	packet, _ := json.Marshal([]any{steps, usage, changes, branch})
	if strings.Contains(string(packet), "HIDDEN") || strings.Contains(string(packet), tmp) {
		t.Fatal("private data escaped Link")
	}
	if _, err = client.Steps(ctx, protocol.StepsRead{SessionID: sid, TurnID: "14"}); !errors.Is(err, ErrUnavailable) {
		t.Fatal("accepted a different turn", err)
	}
	// Exercise history through the real Link and both Go frame boundaries.
	// A malformed row must not turn the complete conversation into a denial.
	var history strings.Builder
	for i := 0; i < 23; i++ {
		text := "A" + strings.Repeat("中<>&\u2028\u2029😀", 1200) + "B"
		row, err := json.Marshal(map[string]any{"step_index": i, "type": "PLANNER_RESPONSE", "content": text, "thinking": "HIDDEN"})
		if err != nil {
			t.Fatal(err)
		}
		history.Write(row)
		history.WriteByte('\n')
	}
	history.WriteString(`{"step_index":23,"type":"PLANNER_RESPONSE","content":"a\ud800b"}` + "\n")
	history.WriteString(`{"step_index":9000000000000000000000,"type":"PLANNER_RESPONSE","content":"HIDDEN"}` + "\n")
	history.WriteString(`{"step_index":25,"type":"PLANNER_RESPONSE","content":"HIDDEN`)
	write(filepath.Join(logs, "transcript.jsonl"), history.String())
	if _, err = db.Exec("UPDATE conversation_summaries SET status='CASCADE_RUN_STATUS_RUNNING',not_fully_idle=1"); err != nil {
		t.Fatal(err)
	}
	verifyHistoryPages(t, client, sid)
	verifyInputImages(t, client, sid, trace, filepath.Join(logs, "transcript.jsonl"))
	if _, err = db.Exec("UPDATE conversation_summaries SET source='cli'"); err != nil {
		t.Fatal(err)
	}
	if _, err = client.History(ctx, session.History{SessionID: sid, Limit: 20}); !errors.Is(err, ErrUnavailable) {
		t.Fatal("stale history after revocation", err)
	}
	if _, err = client.Context(ctx, protocol.ContextRead{SessionID: sid}); !errors.Is(err, ErrUnavailable) {
		t.Fatal("scope revocation not observed", err)
	}
	if _, err = client.Changes(ctx, protocol.ChangesRead{SessionID: sid, Scope: "workspace"}); !errors.Is(err, ErrUnavailable) {
		t.Fatal("foreign root", err)
	}
}

func verifyInputImages(t *testing.T, c *Client, sid string, db *sql.DB, log string) {
	t.Helper()
	field := func(n int, value []byte) []byte {
		header := binary.AppendUvarint(nil, uint64(n<<3|2))
		return append(binary.AppendUvarint(header, uint64(len(value))), value...)
	}
	// Larger than the JSON reply limit. Only the private socket's binary
	// portion may carry this synthetic image, never a protocol frame.
	var encoded bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.NoCompression}
	if err := encoder.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 384, 384))); err != nil || encoded.Len() <= 256<<10 {
		t.Fatal("PNG fixture", err)
	}
	data := encoded.Bytes()
	media := append(field(1, []byte("image/png")), field(2, data)...)
	media = append(media, field(5, []byte("file:///PRIVATE_PATH"))...)
	payload := field(19, field(9, media))
	if _, err := db.Exec("ALTER TABLE steps ADD COLUMN metadata BLOB"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE steps SET metadata=?,step_payload=? WHERE idx=0", []byte{24, 4}, payload); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(log, []byte(`{"step_index":0,"type":"USER_INPUT","content":"<USER_REQUEST></USER_REQUEST>"}
{"step_index":1,"type":"PLANNER_RESPONSE","content":"ok"}
`), 0600); err != nil {
		t.Fatal(err)
	}
	page, err := c.History(t.Context(), session.History{SessionID: sid})
	if err != nil || !page.Valid() || len(page.Entries) != 2 {
		t.Fatal("image history", err)
	}
	user := page.Entries[0]
	if user.Text != "" || len(user.InputImages) != 1 || user.InputImages[0].Name != "image-1.png" ||
		!bytes.Equal(user.InputImages[0].Data, data) || len(page.Entries[1].InputImages) != 0 {
		t.Fatal("image not bound to user step")
	}
	wire, err := json.Marshal(page)
	if err != nil || len(wire) > 512 || bytes.Contains(wire, []byte("PRIVATE")) {
		t.Fatal("image entered page JSON")
	}
}

func verifyHistoryPages(t *testing.T, c *Client, sid string) {
	t.Helper()
	query := session.History{SessionID: sid, Limit: 20}
	expect := 23
	for {
		page, err := c.History(t.Context(), query)
		if err != nil || !page.Valid() || len(page.Entries) == 0 {
			t.Fatalf("lost history before %d: %v", query.Before, err)
		}
		wire, err := (protocol.Frame{ID: "page", ReplyTo: "read", Body: page}).Encode()
		if err != nil || len(wire) > protocol.MaxBytes || strings.Contains(string(wire), "HIDDEN") {
			t.Fatal("unsafe history frame", err)
		}
		if _, err = protocol.Decode(wire); err != nil {
			t.Fatal("history wire decoding failed", err)
		}
		for i := len(page.Entries) - 1; i >= 0; i-- {
			entry := page.Entries[i]
			if entry.Step != expect || expect == 23 && entry.Text != "a\ufffdb" || expect < 23 && !entry.Truncated {
				t.Fatal("history gap or unexpected entry", expect, entry.Step)
			}
			expect--
		}
		if !page.More {
			break
		}
		query.Before = page.Entries[0].Step
	}
	if expect != -1 {
		t.Fatal("short page walk", expect)
	}
}
