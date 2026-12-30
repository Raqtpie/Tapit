//go:build darwin && cgo

package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"tapit/protocol/session"
)

// Executed only in a dedicated, credential-free sandbox with a local model.
func TestDesktopBridgeTestChild(t *testing.T) {
	exe := os.Getenv("TAPIT_BRIDGE_FIXTURE")
	if exe == "" {
		t.Skip("isolated helper only")
	}
	root := filepath.Dir(filepath.Dir(exe))
	if exe != filepath.Join(root, "codex-dock", "codex") || filepath.Dir(root) != "/private/tmp" || os.Getenv("CODEX_HOME") != filepath.Join(root, "conf") {
		t.Fatal("not isolated")
	}
	d := dock{home: root, dir: filepath.Dir(exe)}
	plan := dockPlan{settings: settings{Socket: DefaultSocket(root), Generation: "fixture", Managed: true},
		Env: map[string]string{"TZ": "UTC", "HTTP_PROXY": "http://127.0.0.1:1", "HTTPS_PROXY": "http://127.0.0.1:1", "NO_PROXY": "localhost,127.0.0.1"}}
	desktop, socket := os.Getppid(), plan.Socket
	if os.Getenv("TAPIT_BRIDGE_ABORT") == "1" {
		// Simulate a GUI that exits before the listener is available to
		// the relay. The signed CLI is still our direct, isolated child.
		desktop, socket = 2147483646, filepath.Join(root, "unreachable.sock")
	}
	args, mode := bridgeArgs(desktopBridgeArgs(), socket)
	if mode != bridgeShare {
		t.Fatal("transport argument")
	}
	t.Fatal(d.startBridge(plan, desktop, os.Getppid(), desktopBridgeArgs(), args))
}

func TestDesktopBridgeRealServer(t *testing.T) {
	bin := os.Getenv("TAPIT_BRIDGE_BINARY")
	if bin == "" {
		t.Skip("set TAPIT_BRIDGE_BINARY to an absolute path to a built cmd/tapit")
	}
	r, err := os.MkdirTemp("/private/tmp", "tapit-bu-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(r)
	for _, d := range []string{"conf", "home", "tmp", "project", "codex-dock"} {
		if err := os.Mkdir(filepath.Join(r, d), 0700); err != nil {
			t.Fatal(err)
		}
	}
	// The child cannot access other user files, even during CLI initialization.
	copyBin := func(from, to string) {
		data, err := os.ReadFile(from)
		if err != nil {
			t.Fatal(err)
		}
		if e := os.WriteFile(filepath.Join(r, to), data, 0700); e != nil {
			t.Fatal(e)
		}
	}
	testbin, _ := os.Executable()
	copyBin(testbin, "fixture")
	copyBin(bin, "codex-dock/codex")
	fixture := &approvalFixture{dir: r + "/project"}
	model := httptest.NewServer(fixture)
	defer model.Close()
	cfg := "model_provider = \"offline\"\nmodel = \"gpt-6.3-astra\"\nweb_search = \"disabled\"\ncli_auth_credentials_store = \"file\"\ncheck_for_update_on_startup = false\n[features]\nshell_snapshot = false\nsystem_proxy_fallback = false\n[analytics]\nenabled = false\n[model_providers.offline]\nname = \"Local mock\"\nbase_url = \"" + model.URL + "/v1\"\nwire_api = \"responses\"\nrequires_openai_auth = false\n"
	if err := os.WriteFile(r+"/conf/config.toml", []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	const profile = `(version 1)(allow default)(deny network*)(allow network* (local unix-socket))(allow network-outbound (remote tcp "localhost:*"))(allow network-inbound (local tcp "localhost:*"))(allow network-bind (local tcp "localhost:*"))(deny file-read* file-write* (subpath "/Users"))(deny mach-lookup (global-name-regex #"^com[.]apple[.](security|trustd|authd|accountsd|akd|secd)"))`
	exe := r + "/codex-dock/codex"
	env := []string{"TAPIT_BRIDGE_FIXTURE=" + exe, "HOME=" + r + "/home", "CODEX_HOME=" + r + "/conf", "TMPDIR=" + r + "/tmp", "PATH=/usr/bin:/bin:/usr/sbin:/sbin", "CODEX_CLI_PATH=" + exe}
	check := exec.CommandContext(t.Context(), "/usr/bin/sandbox-exec", "-p", profile, exe, "--version")
	check.Dir, check.Env = r+"/project", env
	if out, e := check.Output(); e != nil || !bytes.Contains(out, []byte("codex-cli")) {
		t.Fatalf("non-server command was not passed to the signed CLI: %v", e)
	}
	for iteration := range 2 {
		runBridgeFixture(t, r, profile, env, iteration == 0)
	}
	t.Run("startup cancellation", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		cmd := bridgeFixtureCommand(ctx, r, profile, append(slices.Clone(env), "TAPIT_BRIDGE_ABORT=1"))
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		defer in.Close()
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		// Keeping the input open excludes normal EOF cleanup.
		err = cmd.Wait()
		if ctx.Err() != nil || err != nil {
			t.Fatalf("signed server survived cancellation or failed to drain: %v", err)
		}
		if _, err := os.Lstat(r + "/codex-dock/peer.json"); !os.IsNotExist(err) || !bridgeSocketFree(ctx, filepath.Join(r, "unreachable.sock")) {
			t.Fatal("aborted handshake left a peer or live endpoint")
		}
	})
	t.Run("busy socket preserves private Desktop", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		sock := DefaultSocket(r)
		listener, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: sock})
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		if err := os.Chmod(sock, 0600); err != nil {
			t.Fatal(err)
		}
		before, err := os.Lstat(sock)
		if err != nil {
			t.Fatal(err)
		}
		cmd := bridgeFixtureCommand(ctx, r, profile, env)
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() {
			_ = in.Close()
			if err := cmd.Wait(); err != nil {
				t.Errorf("private CLI shutdown: %v", err)
			}
		}()
		req := object{"method": "initialize", "id": 1, "params": object{"clientInfo": object{"name": "fixture", "version": "1.0"}}}
		if err := json.NewEncoder(in).Encode(req); err != nil {
			t.Fatal(err)
		}
		var hello struct{ Result struct{ CodexHome string } }
		if err := json.NewDecoder(out).Decode(&hello); err != nil || hello.Result.CodexHome != r+"/conf" {
			t.Fatalf("Desktop did not retain its original stdio protocol: %v", err)
		}
		after, err := os.Lstat(sock)
		if err != nil || !os.SameFile(before, after) {
			t.Fatal("replaced an existing listener")
		}
		if _, err := os.Lstat(r + "/codex-dock/peer.json"); !os.IsNotExist(err) {
			t.Fatal("private invocation published a peer")
		}
	})
}

func bridgeFixtureCommand(ctx context.Context, r, profile string, env []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", "-p", profile, r+"/fixture", "-test.run=^TestDesktopBridgeTestChild$")
	cmd.Env, cmd.Dir, cmd.WaitDelay = env, r+"/project", 2*time.Second
	return cmd
}

func runBridgeFixture(t *testing.T, r, profile string, env []string, exercise bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 28*time.Second)
	defer cancel()
	cmd := bridgeFixtureCommand(ctx, r, profile, env)
	var logs bytes.Buffer
	cmd.Stderr = &logs
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = in.Close()
		if t.Failed() {
			cancel()
		}
		if err := cmd.Wait(); err != nil {
			t.Errorf("App Server did not exit cleanly on Desktop EOF: %v", err)
		}
		if _, err := os.Lstat(r + "/codex-dock/peer.json"); !os.IsNotExist(err) || !bridgeSocketFree(ctx, DefaultSocket(r)) {
			t.Error("Desktop EOF left a peer or an active socket")
		}
		if paths, _ := filepath.Glob(r + "/codex-dock/hint-*.sock"); len(paths) != 0 {
			t.Error("Desktop EOF left a sampling endpoint")
		}
		if t.Failed() {
			t.Log(logs.String())
		}
	}()
	d := dock{home: r, dir: r + "/codex-dock"}
	for deadline := time.Now().Add(5 * time.Second); ; {
		peer, err := d.readPeer()
		if err == nil && peer.Server == cmd.Process.Pid && peer.Relay == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("missing pending peer before initialization")
		}
		time.Sleep(20 * time.Millisecond)
	}
	enc, dec := json.NewEncoder(in), json.NewDecoder(out)
	call := func(id int, method string, params object) object {
		t.Helper()
		req := object{"method": method, "params": params}
		if id > 0 {
			req["id"] = id
		}
		if err := enc.Encode(req); err != nil {
			t.Fatal(err)
		}
		if id == 0 {
			return nil
		}
		for {
			var reply object
			if err := dec.Decode(&reply); err != nil {
				t.Fatalf("%s response: %v", method, err)
			}
			if reply["id"] != float64(id) {
				continue
			}
			if reply["error"] != nil {
				t.Fatalf("%s rejected: %v", method, reply["error"])
			}
			result, _ := reply["result"].(object)
			return result
		}
	}
	hello := call(1, "initialize", object{"clientInfo": object{"name": "tapit_desktop_bridge", "version": "0.0.1"}, "capabilities": object{"experimentalApi": true}})
	if hello["codexHome"] != r+"/conf" {
		t.Fatal("wrong home")
	}
	call(0, "initialized", object{})
	sock := DefaultSocket(r)
	pid := cmd.Process.Pid
	if bridgeSocketFree(ctx, sock) {
		t.Fatal("accepted an active listener")
	}
	c, err := bridgeClient(ctx, settings{Socket: sock, Managed: true, DiscoverProjects: true}, pid)
	if err != nil {
		t.Fatal("Tapit dial", err)
	}
	defer c.shutdown()
	peer, err := d.readPeer()
	// The first stdio reply is observable before the relay publishes its
	// receipt. Wait for that specific transition, as the launcher does.
	for until := time.Now().Add(2 * time.Second); err == nil && peer.Relay == 0 && time.Now().Before(until); {
		time.Sleep(10 * time.Millisecond)
		peer, err = d.readPeer()
	}
	if err != nil || peer.Generation != "fixture" || peer.Boot != bootTime() || peer.Server != pid || !c.connected() || !serverChild(pid, peer.Relay) ||
		desktopExecutable(peer.Relay) != r+"/codex-dock/codex" || !serverChild(os.Getpid(), pid) {
		t.Fatalf("bad bridge receipt: read=%v server=%v live=%v relay=%d child=%v executable=%v desktop=%v", err, peer.Server == pid, c.connected(), peer.Relay, serverChild(pid, peer.Relay), desktopExecutable(peer.Relay) == r+"/codex-dock/codex", serverChild(os.Getpid(), pid))
	}
	t.Log("both transports verified against one bundled CLI")
	if !exercise {
		t.Log("second Desktop launch verified after EOF")
		return
	}
	call(199, "project/create", object{"name": "Bridge", "roots": []object{{"path": cmd.Dir}}, "idempotencyKey": "local-test"})
	thread := call(2, "thread/start", object{"cwd": cmd.Dir, "model": "gpt-6.3-astra", "modelProvider": "offline", "sandbox": "read-only", "approvalPolicy": "on-request"})
	id := thread["thread"].(object)["id"].(string)
	if ids, e := c.loadedIDs(ctx); e != nil || !slices.Contains(ids, id) {
		t.Fatal("desktop thread not visible to Tapit", e)
	}
	send := object{"threadId": id, "input": []object{{"type": "text", "text": "local test"}}}
	call(3, "turn/start", send)
	waitTurn := func(turns int) {
		t.Helper()
		for i := 0; i < 120; i++ {
			reply := call(10+i, "thread/read", object{"threadId": id, "includeTurns": true})
			rows, _ := reply["thread"].(object)["turns"].([]any)
			if len(rows) >= turns && rows[turns-1].(object)["status"] == "completed" {
				return
			}
			time.Sleep(70 * time.Millisecond)
		}
		t.Fatal("fixture did not finish")
	}
	waitTurn(1)
	var resume threadResult
	if err := c.call(ctx, "thread/resume", object{"threadId": id, "excludeTurns": true, "initialTurnsPage": object{"limit": 1, "itemsView": "full", "sortDirection": "desc"}}, &resume); err != nil || resume.Thread.ID != id {
		t.Fatal("Tapit attach", err)
	}
	if err := c.call(ctx, "turn/start", send, nil); err != nil {
		t.Fatal("Tapit reply", err)
	}
	waitTurn(2)
	// Exercise the same catalog query used by the phone, not only a
	// transport handshake or the server's list of in-memory threads.
	visible := func() bool {
		snapshot, err := c.List(ctx, session.List{Agent: "codex"})
		if err != nil {
			t.Fatalf("phone catalog: %v", err)
		}
		return slices.ContainsFunc(snapshot.Sessions, func(item session.Info) bool {
			return item.ID == prefix+id
		})
	}
	for i := 0; !visible(); i++ {
		if i >= 25 {
			t.Fatal("the phone catalog did not show the Desktop thread")
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Log("Tapit catalog contains the Desktop thread")
	// Fork via the Desktop channel, send independently via the Tapit
	// channel, and make sure the reply reaches only the isolated side chat.
	fork := call(200, "thread/fork", object{"threadId": id, "attachToSource": true, "excludeTurns": true})["thread"].(object)
	sideID, _ := fork["id"].(string)
	if sideID == "" || sideID == id || fork["attachedToThreadId"] != id {
		t.Fatal("wrong side chat lineage")
	}
	side := object{"threadId": sideID, "input": []object{{"type": "text", "text": "only side"}}}
	if err := c.call(ctx, "turn/start", side, nil); err != nil {
		t.Fatalf("Tapit side reply: %v", err)
	}
	for i := 0; ; i++ {
		if i >= 60 {
			t.Fatal("side chat did not complete")
		}
		data := call(220+i, "thread/read", object{"threadId": sideID, "includeTurns": true})["thread"].(object)
		turns, _ := data["turns"].([]any)
		if len(turns) > 0 && turns[len(turns)-1].(object)["status"] == "completed" {
			raw, _ := json.Marshal(turns[len(turns)-1])
			if bytes.Contains(raw, []byte("only side")) {
				break
			}
		}
		time.Sleep(70 * time.Millisecond)
	}
	if turns, _ := call(300, "thread/read", object{"threadId": id, "includeTurns": true})["thread"].(object)["turns"].([]any); len(turns) != 2 {
		t.Fatal("side chat changed the parent conversation")
	}
	t.Log("isolated side chat and reply verified")
	if _, err = c.idle(ctx, nil); err != nil {
		t.Fatal("idle", err)
	}
	if bad, e := bridgeClient(ctx, settings{Socket: sock}, peer.Relay); bad != nil || e == nil {
		t.Fatal("accepted the relay as the owner of the socket")
	}
	t.Log("Desktop and Tapit completed consecutive turns on the same mock thread")
}
