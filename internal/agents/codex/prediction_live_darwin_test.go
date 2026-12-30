//go:build darwin && cgo

package codex

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Count field names only. A match warrants checking a new host contract. It
// does not prove a suggestion exists, belongs to this turn or was displayed.
type predictionFields int

func (n *predictionFields) UnmarshalJSON(data []byte) error {
	*n = 0
	switch data[0] {
	case '{':
		var fields map[string]predictionFields
		if err := json.Unmarshal(data, &fields); err != nil {
			return err
		}
		for name, children := range fields {
			key := strings.ToLower(name)
			if strings.Contains(key, "predict") || strings.Contains(key, "suggest") ||
				strings.Contains(key, "ghosttext") || strings.Contains(key, "composer") {
				*n += 1
			}
			*n += children
		}
	case '[':
		var items []predictionFields
		if err := json.Unmarshal(data, &items); err != nil {
			return err
		}
		for _, children := range items {
			*n += children
		}
	}
	return nil
}

// The host includes name and preview even on metadata-only reads. Shadow
// those fields so neither value is decoded into the thread.
type predictionThread struct {
	thread
	Name, Preview predictionFields
}

func TestPredictionFieldsIgnoreValues(t *testing.T) {
	var count predictionFields
	data := []byte(`{"preview":"prediction and suggestions","extra":{"inputSuggestion":null},"data":[{"prediction":{}}]}`)
	if json.Unmarshal(data, &count) != nil || count != 2 {
		t.Fatal("expected only the two metadata keys")
	}
	var row predictionThread
	if json.Unmarshal(data, &row) != nil || row.thread.Preview != "" {
		t.Fatal("unexpected conversation preview")
	}
}

// Use an existing, verified Desktop registration. Never subscribe, resume,
// read message items, request a prediction or log any response or identifier.
func TestLiveCodexPredictionMetadata(t *testing.T) {
	home := os.Getenv("TAPIT_CODEX_PREDICTION_HOME")
	if home == "" {
		t.Skip("set TAPIT_CODEX_PREDICTION_HOME to an existing managed Tapit home")
	}
	if !filepath.IsAbs(home) {
		t.Fatal("expected an absolute managed Tapit home")
	}
	a := Adapter{Home: home}
	cfg, err := a.config()
	if err != nil || !cfg.Managed {
		t.Fatal("expected an existing Desktop registration")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	c, err := a.connect(ctx, cfg)
	if err != nil {
		t.Fatal("could not verify the Desktop App Server")
	}
	defer c.shutdown()
	scope, err := c.projectScope(ctx)
	if err != nil {
		t.Fatal("project lookup failed")
	}
	var fields, checked, idle, completed, idleCompleted int
	read := func(method string, params object, out any) {
		t.Helper()
		var raw json.RawMessage
		var keys predictionFields
		if c.call(ctx, method, params, &raw) != nil || json.Unmarshal(raw, out) != nil || json.Unmarshal(raw, &keys) != nil {
			t.Fatal("metadata lookup failed", method)
		}
		fields += int(keys)
	}
	index := c.indexFor(ctx, scope, "")
	params := object{"limit": 5, "currentAccountOnly": true, "sourceKinds": []string{"vscode", "appServer"},
		"modelProviders": []string{}, "archived": false, "sortKey": "updated_at", "useStateDbOnly": true}
	if !cfg.DiscoverProjects {
		if len(index.dirs) == 0 {
			t.Fatal("no authorized project roots")
		}
		params["cwd"] = index.dirs
	}
	var rows page[predictionThread]
	read("thread/list", params, &rows)
	for _, row := range rows.Data {
		p, ok := index.resolve(row.thread)
		if !ok {
			continue
		}
		var r struct{ Thread predictionThread }
		read("thread/read", object{"threadId": row.ID, "includeTurns": false}, &r)
		if r.Thread.ID != row.ID || !p.matches(r.Thread.thread) {
			t.Fatal("thread binding changed")
		}
		var latest page[struct {
			ID, Status string
			Items      []struct{}
		}]
		read("thread/turns/list", object{"threadId": row.ID, "itemsView": "notLoaded", "limit": 1, "sortDirection": "desc"}, &latest)
		if len(latest.Data) == 0 {
			continue
		}
		last := latest.Data[0]
		if len(latest.Data) != 1 || last.ID == "" || len(last.Items) != 0 {
			t.Fatal("expected one identified metadata-only turn")
		}
		checked++
		if r.Thread.Status.Type == "idle" {
			idle++
		}
		if last.Status == "completed" {
			completed++
			if r.Thread.Status.Type == "idle" {
				idleCompleted++
			}
		}
	}
	if checked == 0 {
		t.Fatal("no authorized conversations with verifiable metadata")
	}
	t.Logf("threads=%d idle=%d completed latest turns=%d idle+completed=%d prediction-related keys=%d",
		checked, idle, completed, idleCompleted, fields)
}
