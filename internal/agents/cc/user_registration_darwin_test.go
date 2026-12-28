//go:build darwin && cc_offline

package cc

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"tapit/protocol/session"
)

// Official local plugin manager, native session engine, made-up HOME and
// test MCP/LLM only. No --plugin-dir, normal user plugin discovery required.
func TestUserPluginScope(t *testing.T) {
	binary, err := filepath.EvalSymlinks(os.Getenv("TAPIT_TEST_CC_BINARY"))
	if err != nil || !filepath.IsAbs(binary) {
		t.Fatal("set TAPIT_TEST_CC_BINARY to a trusted native cli")
	}
	root, err := os.MkdirTemp("/private/tmp", "tapit-user-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	dir := func(n string) string { p := filepath.Join(root, n); check(os.Mkdir(p, 0700)); return p }
	home := dir("home")
	cfgDir := dir("home/.claude")
	// A new user may have neither plugins/ nor any marketplace indices.
	// Existing synthetic account state must stay byte-for-byte unchanged.
	sentinel := []byte(`{"fixture":"unrelated"}`)
	for _, base := range []string{home, cfgDir} {
		check(os.WriteFile(filepath.Join(base, ".claude.json"), sentinel, 0600))
	}
	tmp := dir("tmp")
	settingsFile := filepath.Join(cfgDir, "settings.json")
	check(save(settingsFile, fixtureObject{"theme": "dark"}))
	t.Setenv("HOME", home)
	t.Setenv("TMPDIR", tmp)
	native := filepath.Join(root, "claude")
	check(exec.Command("/bin/cp", "-c", binary, native).Run())
	t.Setenv("PATH", root+":/usr/bin:/bin")
	p1, p2, p3 := dir("Alpha"), dir("Beta"), dir("Excluded")
	a := &Adapter{Home: dir("tapit"), Projects: []string{p1, p2}, UserPlugin: true, Redact: true}
	ctx, cancel := context.WithTimeout(t.Context(), 95*time.Second)
	defer cancel()
	check(a.Install(ctx))
	cfg, err := a.readConfig("enabled")
	check(err)
	if !cfg.UserPlugin || !cfg.Projects[0].Installed || cfg.Projects[1].Installed {
		t.Fatal("registration count")
	}
	plugin := "tapit-cc@" + cfg.Projects[0].Market
	verify := func(registered bool) {
		t.Helper()
		for _, base := range []string{home, cfgDir} {
			b, err := os.ReadFile(filepath.Join(base, ".claude.json"))
			if err != nil || string(b) != string(sentinel) {
				t.Fatal("manager changed unrelated state", err)
			}
		}
		data, err := os.ReadFile(settingsFile)
		check(err)
		var s struct {
			Theme          string
			EnabledPlugins map[string]bool
		}
		check(json.Unmarshal(data, &s))
		if s.Theme != "dark" || s.EnabledPlugins[plugin] != registered {
			t.Fatal("registration or prior preferences lost")
		}
		for _, p := range []string{p1, p2, p3} {
			if _, err = os.Lstat(filepath.Join(p, ".claude", "settings.local.json")); !os.IsNotExist(err) {
				t.Fatal("project settings touched")
			}
		}
	}
	verify(true)
	t.Log("one native user registration, project settings unchanged")
	_, n, err := a.Plugin(ctx, false)
	check(err)
	if n != 2 {
		t.Fatal("project scope")
	}
	runtime, err := a.Open(ctx)
	check(err)
	b := runtime.(*bridge)
	for i, p := range []string{p1, p2, p3} {
		func() {
			sid := uuid.NewString()
			h := &offlineHost{project: p, id: "local_" + sid, parent: "claude-sonnet-4-6"}
			server := httptest.NewServer(h)
			defer server.Close()
			mcp := root + "/mcp.json"
			check(save(mcp, fixtureObject{"mcpServers": fixtureObject{"ccd_session_mgmt": fixtureObject{"type": "http", "url": server.URL + "/mcp"}}}))
			profile := fmt.Sprintf(offlineProfile, server.Listener.Addr().(*net.TCPAddr).Port)
			c, stop := context.WithCancel(ctx)
			cmd := exec.CommandContext(c, "/usr/bin/sandbox-exec", "-D", "LAB="+root, "-D", "SOCKET="+cfg.Socket, "-p", profile, native,
				"-p", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json", "--strict-mcp-config", "--mcp-config", mcp,
				"--tools", "AskUserQuestion", "--permission-mode", "default", "--permission-prompt-tool", "stdio", "--allowedTools", "mcp__ccd_session_mgmt__get_session,mcp__ccd_session_mgmt__list_sessions",
				"--model", h.parent, "--session-id", sid)
			cmd.Dir = p
			cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home, "CLAUDE_CONFIG_DIR=" + cfgDir, "TMPDIR=" + tmp + "/", "USER=lab", "SHELL=/bin/sh", "LANG=en_US.UTF-8", "CLAUDE_CODE_TMPDIR=" + tmp,
				"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1", "ANTHROPIC_BASE_URL=" + server.URL, "ANTHROPIC_API_KEY=LOCAL_ONLY_NOT_A_KEY", "NO_PROXY=localhost,127.0.0.1"}
			in, err := cmd.StdinPipe()
			check(err)
			check(cmd.Start())
			defer func() { _ = in.Close(); stop(); _ = cmd.Wait() }()
			check(json.NewEncoder(in).Encode(fixtureObject{"type": "user", "session_id": sid, "parent_tool_use_id": nil, "message": fixtureObject{"role": "user", "content": "isolated demo"}}))
			deadline := time.Now().Add(8 * time.Second)
			var live bool
			for time.Now().Before(deadline) {
				b.mu.Lock()
				e := b.live(h.id)
				live = e != nil
				if live && i < 2 && e.project != cfg.Projects[i].ID {
					b.mu.Unlock()
					t.Fatal("wrong target")
				}
				b.mu.Unlock()
				if live || i == 2 && h.model.Load() != nil {
					break
				}
				time.Sleep(120 * time.Millisecond)
			}
			if i == 2 {
				time.Sleep(1200 * time.Millisecond)
				rows, err := b.List(ctx, session.List{Agent: "cc"})
				check(err)
				for _, r := range rows.Sessions {
					if r.ID == h.id {
						t.Fatal("excluded ID received")
					}
				}
				if live || h.model.Load() == nil {
					t.Fatal("expected excluded worker with no registration")
				}
			} else if !live {
				t.Fatal("missing engine", i)
			}
			t.Log(filepath.Base(p), "Tapit connected", live)
		}()
	}
	a.Shutdown()
	reopened, err := a.Open(ctx)
	check(err)
	cold := reopened.(*bridge)
	snapshot, err := cold.List(ctx, session.List{Agent: "cc", IncludeActivity: true})
	check(err)
	if len(snapshot.Sessions) == 0 || len(cold.engines) > 0 || cold.host() != "" {
		t.Fatal("expected only ID hints after all three engines quit")
	}
	for _, row := range snapshot.Sessions {
		if row.Activity != session.Unknown || row.Title == "Offline" || row.Created {
			t.Fatal("cold claim exposed")
		}
	}
	t.Log("after three engines and the listener quit: previous Desktop ID visible without a live grant")
	a.Shutdown()
	// Re-arm after the synthetic engine exits. Only registration is under test here.
	for _, base := range []string{home, cfgDir} {
		check(os.WriteFile(filepath.Join(base, ".claude.json"), sentinel, 0600))
	}
	check(a.Uninstall(ctx))
	verify(false)
	t.Log("uninstalled, unrelated user setting unchanged")
}
