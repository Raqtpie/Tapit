package agy

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"tapit/protocol/device"
)

// The rendered Python sidecar and daemon client run against an isolated
// loopback host. No account, AGY installation or actual agent is needed.
func TestLinkUsage(t *testing.T) {
	home, err := os.MkdirTemp("/private/tmp", "tapit-usage-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	adapter := Adapter{Home: home}
	plugin := filepath.Join(adapter.root(), "plugin")
	owner := uuid.NewString()
	if err := renderPlugin(adapter.root(), plugin, owner, "projects", "", false); err != nil {
		t.Fatal(err)
	}
	for name, contents := range map[string]string{"owner": owner, "enabled": "projects", "scope.json": "{}"} {
		if err := save(filepath.Join(adapter.root(), name), []byte(contents)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, "agentapi"), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}

	reset := time.Now().UTC().Add(15*time.Hour + 20*time.Minute)
	later := reset.Add(28*time.Hour + 40*time.Minute)
	type response struct{ method, body string }
	const summary, catalog = "RetrieveUserQuotaSummary", "GetCascadeModelConfigData"
	host := []response{
		{summary, fmt.Sprintf(`{"response":{"description":"private","groups":[
			{"displayName":"Gemini Models","buckets":[
				{"window":"weekly","remainingFraction":0.8,"resetTime":%q,"bucketId":"private"},
				{"window":"5h","remainingFraction":1}]},
			{"displayName":"Claude and GPT models","buckets":[
				{"displayName":"Weekly limit remaining","remainingFraction":0.95,"resetTime":%q},
				{"window":"18000s","remainingFraction":1}]}]}}`,
			reset.Format(time.RFC3339Nano), later.Format(time.RFC3339Nano))},
		{summary, ""}, // older desktop
		{catalog, fmt.Sprintf(`{"clientModelConfigs":[
			{"modelId":"one","label":"Model A","quotaInfo":{"remainingFraction":0,"resetTime":%q}},
			{"modelId":"two","label":"Model B","quotaInfo":{"remainingFraction":0}},
			{"modelId":"three","disabled":true,"quotaInfo":{"remainingFraction":0.8}},
			{"modelId":"four","quotaInfo":{"resetTime":%q}}]}`, reset.Format(time.RFC3339), later.Format(time.RFC3339))},
		{summary, `{"response":{"groups":[
			{"displayName":" Family A","buckets":[{"window":"weekly","remainingFraction":0.7}]},
			{"displayName":"Family A ","buckets":[{"window":"5h","remainingFraction":0.2}]},
			{"displayName":"Ambiguous","buckets":[{"window":"5h","remainingFraction":0.4},{"window":"5-hour","remainingFraction":0.5}]},
			{"displayName":"\u202edirection","buckets":[{"remainingFraction":0.5}]},
			{"displayName":"Unknown","buckets":[{"window":"unspecified","remainingFraction":0.145}]},
			{"displayName":"Invalid","buckets":[{"window":"daily","remainingFraction":1.1},
				{"window":"1h","remainingFraction":true},{"window":"7d","remainingAmount":50},
				{"window":"2h","remainingFraction":0.5,"disabled":true},
				{"window":"3h","remainingFraction":0.5,"resetTime":"2000-01-01T00:00:00Z"},
				{"window":"4h","remainingFraction":0.5,"resetTime":"invalid"}]}]}}`},
		{summary, `{"response":{"groups":[
			{"displayName":"Family B","buckets":[{"window":"weekly","remainingFraction":0.7}]},
			{"displayName":"Family B","buckets":[{"window":"5h","remainingFraction":0.2}]}]}}`},
		{catalog, `{"clientModelConfigs":[{"label":"Model C","quotaInfo":{"remainingFraction":0.6}}]}`},
		{summary, `{"response":{"groups":[]}}`},
		{catalog, `{"errorMessage":"private","clientModelConfigs":[{"label":"A","quotaInfo":{"remainingFraction":1}}]}`},
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		index := int(calls.Add(1)) - 1
		if index >= len(host) || r.URL.Path != "/exa.language_server_pb.LanguageServerService/"+host[index].method ||
			r.Method != http.MethodPost || r.Header.Get("x-codeium-csrf-token") != "synthetic" {
			t.Errorf("unexpected host read %d: %s", index, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		want := map[string]any{}
		if host[index].method == summary {
			want = map[string]any{"request": map[string]any{}, "forceRefresh": false}
		}
		var got map[string]any
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("unexpected quota request: %v, %v", got, err)
		}
		if host[index].body == "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(host[index].body))
	}))
	defer server.Close()
	ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
	defer stop()
	cmd := exec.CommandContext(ctx, "/usr/bin/python3", "-IB", "worker.py")
	cmd.Dir = filepath.Join(plugin, "sidecars", "link")
	cmd.Env = []string{"HOME=" + home, "TMPDIR=" + home, "PATH=" + home,
		"ANTIGRAVITY_LS_ADDRESS=" + server.URL, "ANTIGRAVITY_CSRF_TOKEN=synthetic"}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	var c *Client
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); {
		if r, err := adapter.Open(ctx); err == nil {
			c = r.(*Client)
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if c == nil || c.UsageSource() == "" {
		t.Fatal("Link did not advertise a quota reader")
	}
	defer c.Close()
	next, err := adapter.Open(ctx)
	if err != nil || next.(*Client).UsageSource() != c.UsageSource() {
		t.Fatal("unstable Link generation", err)
	}
	defer next.Close()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	stale := *c
	stale.usageSource = uuid.NewString()
	legacy := *c
	legacy.usageSource = ""
	if legacy.Usage(ctx) != nil || stale.Usage(ctx) != nil || c.Usage(cancelled) != nil || calls.Load() != 0 {
		t.Fatal("unexpected quota read before a current, bound request")
	}
	check := func(want ...device.UsageWindow) {
		t.Helper()
		got := c.Usage(ctx)
		if got == nil || !slices.Equal(got.Windows, want) {
			t.Fatalf("usage = %+v, want %+v", got, want)
		}
	}
	check(
		device.UsageWindow{Model: "Gemini Models", WindowMinutes: 10080, Remaining: 80, ResetsAt: reset.Unix()},
		device.UsageWindow{Model: "Gemini Models", WindowMinutes: 300, Remaining: 100},
		device.UsageWindow{Model: "Claude and GPT models", WindowMinutes: 10080, Remaining: 95, ResetsAt: later.Unix()},
		device.UsageWindow{Model: "Claude and GPT models", WindowMinutes: 300, Remaining: 100},
	)
	check(device.UsageWindow{Model: "Model A", Remaining: 0, ResetsAt: reset.Unix()},
		device.UsageWindow{Model: "Model B", Remaining: 0})
	check(device.UsageWindow{Model: "Unknown", Remaining: 15})
	check(device.UsageWindow{Model: "Model C", Remaining: 60})
	if c.Usage(ctx) != nil || int(calls.Load()) != len(host) {
		t.Fatal("unavailable data produced usage or unexpected host calls")
	}
}
