//go:build darwin && cgo

package codex

import (
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"tapit/internal/agents"
)

func TestDockLaunchEnv(t *testing.T) {
	d := dock{home: t.TempDir(), dir: t.TempDir()}
	if err := os.Chmod(d.dir, 0700); err != nil {
		t.Fatal(err)
	}
	s := settings{Managed: true, Generation: "fixture", Socket: DefaultSocket(d.home)}
	write := func(v any) {
		t.Helper()
		if err := atomicRecord(d.file("plan.json"), v); err != nil {
			t.Fatal(err)
		}
	}
	write(s)
	legacy, err := d.readPlan()
	if err != nil || legacy.Generation != s.Generation || len(legacy.Env) > 0 {
		t.Fatal("could not read old registration", err)
	}
	t.Setenv("HTTPS_PROXY", "https://ambient.invalid")
	t.Setenv("TZ", "UTC")
	t.Setenv("TAPIT_TEST_ONLY", "fixture")
	for _, s := range legacy.serverEnv() {
		if strings.HasPrefix(s, "HTTPS_PROXY=") || strings.HasPrefix(s, "TZ=") || strings.Contains(s, "TAPIT_TEST_ONLY") {
			t.Fatal("implicit environment inheritance")
		}
	}
	env := agents.LaunchEnv{"TZ": "Asia/Shanghai", "HTTP_PROXY": "http://localhost:8080", "NO_PROXY": "localhost,127.0.0.1"}
	write(dockPlan{settings: s, Env: env})
	p, err := d.readPlan()
	if err != nil || !maps.Equal(p.Env, env) {
		t.Fatal("failed to reload", err)
	}
	if p.checkEnv(nil) != nil || p.checkEnv(env) != nil || p.checkEnv(agents.LaunchEnv{"TZ": "UTC"}) == nil {
		t.Error("environment conflict handling")
	}
	if strings.Contains(string(d.manifest()), env["HTTP_PROXY"]) {
		t.Error("proxy value in launch agent")
	}
	raw, err := json.Marshal(p.settings)
	if err != nil || strings.Contains(string(raw), env["TZ"]) {
		t.Error("environment in live registration")
	}
	addr := "ws+unix://localhost" + p.Socket + ":/rpc"
	data, err := desktopEnvironment(addr, p.Env)
	var desktop map[string]string
	if err != nil || json.Unmarshal([]byte(data), &desktop) != nil || desktop[variable] != addr {
		t.Fatal("Desktop missing socket", err)
	}
	delete(desktop, variable)
	if !maps.Equal(desktop, env) || !maps.Equal(p.Env, env) {
		t.Fatal("Desktop environment mismatch")
	}
	server := p.serverEnv()
	for name, val := range env {
		if !slices.Contains(server, name+"="+val) {
			t.Errorf("missing %s", name)
		}
	}
	if os.Getenv("TZ") != "UTC" || os.Getenv("HTTPS_PROXY") != "https://ambient.invalid" {
		t.Fatal("modified parent environment")
	}
	if data, err := desktopEnvironment("", env); err != nil || data != "" {
		t.Error("kept overrides on rollback")
	}
}

func TestSavedEnvironmentIsNotTrusted(t *testing.T) {
	d := dock{home: t.TempDir(), dir: t.TempDir()}
	if err := os.Chmod(d.dir, 0700); err != nil {
		t.Fatal(err)
	}
	p := dockPlan{settings: settings{Managed: true, Generation: "test", Socket: DefaultSocket(d.home)}}
	for _, env := range []agents.LaunchEnv{
		{variable: "overridden"},
		{"HTTP_PROXY": "http://unused:invalid@example.invalid"},
		{"PATH": "/tmp"},
		{"TZ": "UTC\nHOME=/tmp"},
	} {
		p.Env = env
		if err := atomicRecord(d.file("plan.json"), p); err != nil {
			t.Fatal(err)
		}
		if _, err := d.readPlan(); err == nil {
			t.Fatal("invalid saved env passed admission")
		}
		if _, err := desktopEnvironment(d.url+"ws", env); err == nil {
			t.Fatal("passed invalid value to AppKit")
		}
	}
	p.Env = nil
	if err := atomicRecord(d.file("plan.json"), p); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(d.file("plan.json"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := d.readPlan(); err == nil {
		t.Fatal("accepted non-private plan")
	}
}
