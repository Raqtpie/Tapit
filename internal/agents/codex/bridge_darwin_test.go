//go:build darwin && cgo

package codex

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"tapit/internal/agents"
)

// Same option order as the Desktop UI, using local test settings only.
func desktopBridgeArgs() []string {
	return []string{"-c", "features.code_mode_host=true", "app-server", "--analytics-default-enabled",
		"-c", "analytics.enabled=false", "-c", "check_for_update_on_startup=false", "-c", "features.shell_snapshot=false"}
}

func TestDesktopBridgeArgs(t *testing.T) {
	for _, a := range [][]string{{"app-server"}, {"app-server", "--stdio"}, {"app-server", "--listen=stdio://"}, {"app-server", "--listen", "stdio://"}} {
		extra := []string{"-c", "demo.flag=true", "--analytics-default-enabled"}
		want := append(append([]string{"app-server"}, extra...), "--listen", "unix:///private/tmp/test.sock")
		got, mode := bridgeArgs(append(a, extra...), "/private/tmp/test.sock")
		if mode != bridgeShare || !slices.Equal(got, want) {
			t.Fatalf("unexpected args %q", got)
		}
	}
	base := desktopBridgeArgs()
	withCWD := append(slices.Clone(base), "--plugin-mcp-launch-cwd", "demo@local", "test", "/tmp/one folder",
		"--mcp-launch-cwd", "first", "/tmp/program", "/tmp", "--mcp-launch-cwd", "second", "/tmp/program", "/tmp")
	for _, a := range [][]string{base, withCWD, {"--config=features.code_mode_host=true", "app-server"}} {
		want := append(slices.Clone(a), "--listen", "unix:///private/tmp/test.sock")
		got, mode := bridgeArgs(a, "/private/tmp/test.sock")
		if mode != bridgeShare || !slices.Equal(got, want) {
			t.Fatalf("did not preserve Desktop launch arguments %q", got)
		}
	}
	for _, a := range [][]string{
		{"exec", "app-server"}, {"-c", "app-server"}, {"--config", "--startup-oauth", "app-server"},
		{"-c", "features.code_mode_host=true", "app-server", "--print-startup-config", "--startup-client-info", "{}"},
		{"-c", "features.code_mode_host=true", "app-server", "--startup-oauth"},
		{"app-server", "--mcp-launch-cwd", "tool", "/bin/node"},
		{"app-server", "--plugin-mcp-launch-cwd", "tool", "--startup-oauth", "/tmp"},
		{"app-server", "-c", "--startup-sign-out"}, {"app-server", "--config="},
		{"app-server", "-c", "app-server"}, {"app-server", "--config=--startup-oauth"},
	} {
		if got, mode := bridgeArgs(a, "/private/tmp/test.sock"); mode == bridgeShare || got != nil {
			t.Fatalf("took over a noninteractive call %q", a)
		}
	}
	for _, a := range [][]string{{"exec"}, {"app-server", "--startup-oauth"}, {"app-server", "--print-startup-config"}, {"app-server", "daemon", "start"}, {"app-server", "proxy"}, {"app-server", "--listen", "unix:///elsewhere"}, {"app-server", "--listen"}, {"app-server", "--stdio", "--listen", "stdio://"}, {"app-server", "-c"}, {"app-server", "--unknown"}} {
		if got, mode := bridgeArgs(a, "/private/tmp/test.sock"); mode == bridgeShare || got != nil {
			t.Fatalf("changed a different command %q", a)
		}
	}
}

func TestDesktopBridgeParent(t *testing.T) {
	helper := strings.Replace(uiHelper, "*", "159.0.1", 1)
	exe := func(pid int) string {
		return map[int]string{11: helper, 12: spotHelper, 13: helper, 14: "/tmp/Codex (Aperitif)"}[pid]
	}
	direct := func(root, pid int) bool { return root == 10 && pid != 13 }
	for _, pair := range [][2]int{{10, 10}, {10, 11}, {10, 12}, {10, 13}, {10, 14}, {0, 0}, {-1, -1}, {1, 11}, {15, 11}} {
		want := pair[0] == 10 && (pair[1] == 10 || pair[1] == 11)
		if bridgeParent(pair[0], pair[1], exe, direct) != want {
			t.Errorf("unexpected parent decision for %v", pair)
		}
	}
}

func TestDesktopBridgeEnvironment(t *testing.T) {
	const exe = "/custom profile/codex-dock/codex"
	inherited := []string{"PATH=/opt/local/bin:/usr/bin", "HTTP_PROXY=http://127.0.0.1:1", "TZ=UTC", "CODEX_HOME=/custom", cliVariable + "=" + exe}
	original := slices.Clone(inherited)
	saved := agents.LaunchEnv{"HTTP_PROXY": "http://127.0.0.1:3128", "HTTPS_PROXY": "http://127.0.0.1:3128", "NO_PROXY": "localhost", "TZ": "Asia/Shanghai"}
	got := bundledEnv(exe, inherited, saved)
	want := []string{inherited[0], inherited[3]}
	for key, value := range saved {
		want = append(want, key+"="+value)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) || !slices.Equal(inherited, original) {
		t.Fatal("did not limit overrides to the selected server")
	}
	if !slices.Equal(bundledEnv(exe, inherited, nil), inherited[:4]) {
		t.Fatal("changed a pass-through CLI environment")
	}
	if !slices.Equal(bundledEnv("/different/path", inherited, nil), inherited) {
		t.Fatal("changed another CLI's selector")
	}
}

func testBridgeDock(t *testing.T) dock {
	t.Helper()
	home, err := os.MkdirTemp("/private/tmp", "tapit-bridge-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	d := dock{home: home, dir: filepath.Join(home, "codex-dock")}
	if err := os.Mkdir(d.dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d.file("codex"), nil, 0700); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestDesktopBridgeReservation(t *testing.T) {
	d := testBridgeDock(t)
	p := bridgePeer{Desktop: 11, Parent: 12, Server: 2147483646, Boot: bootTime(), Generation: "A"}
	// The fake PID is absent so the lifetime lock is the only exclusion.
	results := make(chan *os.File, 10)
	for range cap(results) {
		go func() {
			lock, _ := d.reserveBridge(p)
			results <- lock
		}()
	}
	count := 0
	for range cap(results) {
		if lock := <-results; lock != nil {
			defer lock.Close()
			count++
		}
	}
	if count != 1 {
		t.Fatalf("%d simultaneous reservations", count)
	}
	cfg := settings{Managed: true, Socket: DefaultSocket(d.home), Generation: p.Generation}
	if got, ready := d.bridgePeer(cfg); got != p || ready {
		t.Fatal("uninitialized relay accepted")
	}
	next := p
	next.Generation = "B"
	if err := atomicRecord(d.file("peer.json"), next); err != nil {
		t.Fatal(err)
	}
	d.clearPeer(p)
	if got, err := d.readPeer(); err != nil || got != next {
		t.Fatal("late exit removed another registration's peer")
	}
	d.clearPeer(next)
	if _, err := d.readPeer(); !os.IsNotExist(err) {
		t.Fatal("peer not removed")
	}
}

func TestDesktopBridgeSocketFree(t *testing.T) {
	d := testBridgeDock(t)
	path := DefaultSocket(d.home)
	if !bridgeSocketFree(t.Context(), path) {
		t.Fatal("absent socket reported busy")
	}
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if bridgeSocketFree(t.Context(), path) {
		t.Fatal("ordinary file accepted")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "keep" {
		t.Fatal("ordinary file modified")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: path})
	if err != nil {
		t.Fatal(err)
	}
	l.SetUnlinkOnClose(false)
	defer l.Close()
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if bridgeSocketFree(t.Context(), path) {
		t.Fatal("active listener accepted")
	}
	if conn, err := bridgeConnect(t.Context(), path, os.Getpid()); err == nil || conn != nil {
		t.Fatal("non-vendor process accepted as the server")
	}
	l.Close()
	if !bridgeSocketFree(t.Context(), path) {
		t.Fatal("private refused socket did not qualify")
	}
	link := filepath.Join(d.home, "symlink")
	if err := os.Symlink(path, link); err != nil || bridgeSocketFree(t.Context(), link) {
		t.Fatal("followed an unrelated link")
	}
	if err := os.Chmod(path, 0660); err != nil || bridgeSocketFree(t.Context(), path) {
		t.Fatal("shared socket accepted")
	}
}

func TestDesktopBridgeStaleLink(t *testing.T) {
	d := testBridgeDock(t)
	sock := DefaultSocket(d.home)
	dir := "/private/tmp/codex-daemon-" + strconv.Itoa(os.Geteuid())
	name := strings.Repeat("0", 64)
	link := filepath.Join(dir, name)
	for _, other := range []string{"relative/" + name, dir + "/../" + name, dir + "2/" + name, link + "x", dir + "/" + strings.Repeat("z", 64)} {
		if bridgeDaemonLink(other) {
			t.Fatal("accepted a foreign endpoint")
		}
	}
	if err := os.Symlink(link, sock); err != nil {
		t.Fatal(err)
	}
	if !bridgeSocketFree(t.Context(), sock) {
		t.Fatal("reboot left a permanent conflict for the missing vendor socket")
	}
	if target, err := os.Readlink(sock); err != nil || target != link {
		t.Fatal("stale check modified the symlink")
	}
}

func TestDesktopBridgeFraming(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const request = "{\"method\":\"initialize\",\"id\":\"A\"}"
	const notification = "{\"method\":\"notice\"}"
	const failure = "{\"id\":\"B\",\"error\":{\"code\":1}}"
	const result = "{\"id\":\"A\",\"result\":{\"ok\":true}}"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.CloseNow()
		kind, raw, err := ws.Read(ctx)
		if err != nil || kind != websocket.MessageText || string(raw) != request {
			t.Error("request remapped or injected")
			return
		}
		for _, data := range []string{notification, failure, strings.ReplaceAll(result, ",", ",\n"), result} {
			if err := ws.Write(ctx, websocket.MessageText, []byte(data)); err != nil {
				t.Error(err)
				return
			}
		}
		_ = ws.Close(websocket.StatusNormalClosure, "")
	}))
	defer server.Close()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	in, hold := io.Pipe()
	defer hold.Close()
	defer in.Close()
	var out bytes.Buffer
	calls := 0
	prefix := notification + "\n" + failure + "\n" + result + "\n"
	err = frameBridge(ctx, ws, io.MultiReader(strings.NewReader(request+"\n"), in), &out, func() error {
		calls++
		if out.String() != prefix {
			t.Error("published before forwarding a successful reply")
		}
		return nil
	})
	if err != nil || calls != 1 || out.String() != prefix+result+"\n" {
		t.Fatalf("stdio framing failed: %v, readiness calls %d", err, calls)
	}
}
