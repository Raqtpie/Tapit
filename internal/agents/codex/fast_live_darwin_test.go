package codex

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tapit/protocol/message"
	"tapit/protocol/model"
	"tapit/protocol/session"
)

// Exercise an installed App Server with its own catalog. Only the responses
// endpoint is simulated. The server cannot read the user's home, contact a
// login service or use any TCP endpoint except this test's loopback listener.
type catalogRequest struct {
	Input     json.RawMessage
	Model     string
	Tier      string `json:"service_tier"`
	Reasoning struct{ Effort string }
}

func isolatedCatalogServer(t *testing.T, option string, release <-chan struct{}) (context.Context, *client, *client, <-chan catalogRequest) {
	t.Helper()
	cli := os.Getenv(option)
	if cli == "" {
		t.Skipf("set %s to an absolute bundled CLI path", option)
	}
	if !filepath.IsAbs(cli) {
		t.Fatal("absolute CLI required")
	}
	root, err := os.MkdirTemp("/private/tmp", "tapit-fast-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	sub := func(name string) string {
		p := filepath.Join(root, name)
		if e := os.Mkdir(p, 0700); e != nil {
			t.Fatal(e)
		}
		return p
	}
	home, conf, dir, tmp := sub("home"), sub("codex"), sub("project"), sub("tmp")
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	t.Cleanup(cancel)
	requests := make(chan catalogRequest, 12)
	fixture := &approvalFixture{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/v1/responses" {
			var v catalogRequest
			if json.NewDecoder(r.Body).Decode(&v) != nil {
				t.Error("bad model request")
			}
			select {
			case requests <- v:
			case <-ctx.Done():
				return
			}
		}
		if release != nil && r.Method == "POST" && r.URL.Path == "/v1/responses" {
			select {
			case <-release:
			case <-ctx.Done():
				return
			case <-r.Context().Done():
				return
			}
		}
		fixture.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	port, ok := strings.CutPrefix(server.URL, "http://127.0.0.1:")
	if !ok {
		t.Fatal("loopback required")
	}
	cfg := `model_provider = "offline"
web_search = "disabled"
approval_policy = "on-request"
default_permissions = ":read-only"
cli_auth_credentials_store = "file"
check_for_update_on_startup = false
[features]
shell_snapshot = false
system_proxy_fallback = false
[analytics]
enabled = false
[feedback]
enabled = false
[model_providers.offline]
name = "Local speed test"
base_url = "` + server.URL + `/v1"
wire_api = "responses"
requires_openai_auth = false
stream_max_retries = 0
request_max_retries = 0
`
	if err = os.WriteFile(filepath.Join(conf, "config.toml"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "test.sock")
	profile := `(version 1)(allow default)(deny network*)(allow network* (local unix-socket))(allow network-outbound (remote tcp "localhost:` + port + `"))(deny file-read* file-write* (subpath "/Users"))(deny mach-lookup (global-name-regex #"^com[.]apple[.](security|trustd|authd|accountsd|akd|secd)"))`
	cmd := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", "-p", profile, cli, "app-server", "--strict-config", "--listen", "unix://"+path)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "HOME=" + home, "XDG_CONFIG_HOME=" + home, "ZDOTDIR=" + home, "CODEX_HOME=" + conf, "TMPDIR=" + tmp, "NO_PROXY=localhost,127.0.0.1"}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); _ = cmd.Wait() })
	for until := time.Now().Add(8 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err = socket(path); err == nil {
			break
		}
		if time.Now().After(until) {
			t.Fatal("isolated socket unavailable")
		}
	}
	cfgLive := settings{Socket: path, Create: true}
	peer, err := dial(ctx, cfgLive)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(peer.shutdown)
	if peer.serverHome != conf {
		t.Fatal("unexpected home")
	}
	var created struct{ Project nativeProject }
	if err = peer.call(ctx, "project/create", object{"name": "Fast", "idempotencyKey": "speed", "roots": []object{{"path": dir}}}, &created); err != nil {
		t.Fatal(err)
	}
	cfgLive.Projects = []project{{Dir: dir, ID: "project", Native: created.Project.ID}}
	c, err := dial(ctx, cfgLive)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.shutdown)
	return ctx, c, peer, requests
}

func TestIsolatedCodexFast(t *testing.T) {
	ctx, c, peer, requests := isolatedCatalogServer(t, "TAPIT_CODEX_FAST_CLI", nil)
	list, err := c.List(ctx, session.List{Agent: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	name, effort := "", ""
	for _, m := range list.Models {
		if m.Fast && len(m.Efforts) > 0 {
			name, effort = m.ID, m.Efforts[0]
			break
		}
	}
	if name == "" {
		t.Fatal("local catalog advertises no Fast model")
	}
	on, off := true, false
	first := session.Start{Agent: "codex", Project: "project", Text: "synthetic speed fixture", Model: name, Effort: effort, Fast: &on}
	chat, err := c.Start(ctx, first)
	if err != nil {
		t.Fatal("start", err)
	}
	id := chat.ID
	wait := func(tier string, setting bool) model.Snapshot {
		t.Helper()
		select {
		case v := <-requests:
			if v.Model != name || v.Tier != tier || v.Reasoning.Effort != effort {
				t.Fatalf("unexpected model request %+v", v)
			}
			t.Logf("received model=%s effort=%s tier=%q", v.Model, v.Reasoning.Effort, v.Tier)
		case <-ctx.Done():
			t.Fatal("no model request")
		}
		for until := time.Now().Add(4 * time.Second); ; time.Sleep(25 * time.Millisecond) {
			d, e := c.Read(ctx, session.Read{SessionID: id, Step: -1})
			if e != nil {
				t.Fatal("read fixture turn", e)
			}
			if delta, ok := d.(message.Delta); !ok || !delta.Final || delta.State != "completed" {
				if time.Now().After(until) {
					t.Fatal("fixture did not finish")
				}
				continue
			}
			v, e := c.ModelSettings(ctx, model.Read{SessionID: id})
			if e == nil && v.Writable && v.Fast != nil && *v.Fast == setting && v.Model == name && v.Effort == effort {
				return v
			}
			if time.Now().After(until) {
				t.Fatalf("unconfirmed session setting: %v %v %v %v", v.Fast, v.Writable, v.Effort, e)
			}
		}
	}
	send := func(fast *bool) {
		t.Helper()
		q := message.Send{SessionID: id, Text: "synthetic next request", Fast: fast}
		if fast != nil {
			q.Model, q.Effort = name, effort
		}
		if err := c.Send(ctx, q); err != nil {
			t.Fatal("send", err)
		}
	}
	set := func(v model.Snapshot, fast bool) model.Snapshot {
		t.Helper()
		res, err := c.SetModelSettings(ctx, model.Set{SessionID: id, Model: v.Model, Effort: v.Effort, Fast: &fast, Revision: v.Revision})
		if err != nil || res.Fast == nil || *res.Fast != fast || res.Revision == v.Revision {
			t.Fatal("setting unconfirmed", err)
		}
		return res
	}
	wait("priority", true)
	send(&off)
	wait("", true)
	send(nil)
	v := wait("priority", true)
	set(v, false)
	send(&on)
	wait("priority", false)
	send(nil)
	v = wait("", false)
	set(v, true)
	send(nil)
	v = wait("priority", true)
	if err := peer.call(ctx, "thread/resume", object{"threadId": nativeID(id), "excludeTurns": true}, nil); err != nil {
		t.Fatal(err)
	}
	if err := peer.call(ctx, "thread/settings/update", object{"threadId": nativeID(id), "serviceTier": "default"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SetModelSettings(ctx, model.Set{SessionID: id, Model: v.Model, Effort: v.Effort, Fast: &on, Revision: v.Revision}); err == nil {
		t.Fatal("ignored peer change")
	}
	send(nil)
	wait("", false)
	first.Fast = &off
	chat, err = c.Start(ctx, first)
	if err != nil {
		t.Fatal("standard speed first request", err)
	}
	id = chat.ID
	wait("", false)
	if len(requests) != 0 {
		t.Fatal("extra model request")
	}
}
