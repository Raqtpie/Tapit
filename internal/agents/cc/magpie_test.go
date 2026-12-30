package cc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tapit/protocol/session"
)

func TestFirstPickerEquivalentVerifiedAlias(t *testing.T) {
	const alias = "mythos-magpie-1234567890[1m]"
	const provider = "workbuddy/flash"
	const direct = provider + "[1m]"
	entry := magpieEntry{ID: provider}
	w := magpieWatch{expires: time.Now().Add(time.Minute)}
	catalog := magpieCatalog{cache: map[string]magpieEntry{alias: entry, direct: entry}, watches: map[string]magpieWatch{alias: w, direct: w}}
	rows := []session.Model{{ID: alias, Efforts: []string{"high", "max"}}, {ID: direct, Efforts: []string{"high", "max"}}, {ID: provider}}
	source := parentOffer{model: alias, models: rows}
	got := catalog.firstPicker(slices.Clone(rows), []parentOffer{source})
	if len(got) != 2 || got[0].ID != alias || got[1].ID != provider || len(source.models) != 3 {
		t.Fatal("unexpected alias grouping", got)
	}
	for _, other := range []parentOffer{{model: direct, models: rows}, {models: rows[1:]}, {models: []session.Model{{ID: alias}, rows[1]}}} {
		if len(catalog.firstPicker(slices.Clone(rows), []parentOffer{source, other})) != 3 {
			t.Fatal("lost an independent choice")
		}
	}
	delete(catalog.cache, direct)
	if len(catalog.firstPicker(slices.Clone(rows), []parentOffer{source})) != 3 {
		t.Fatal("merged unverified rows")
	}
}

func TestMagpieRouteAndPresentationAreIndependent(t *testing.T) {
	levels := []string{"low", "medium", "high", "xhigh"}
	rows := []magpieEntry{
		{ID: "team/grok-4.7@500k", Label: "Grok 4.7 @ 500k · Team", Levels: levels},
		{ID: "team/grok-4.7@256k", Label: "Grok 4.7 @ 256k · Team", Levels: levels},
		{ID: "lab/next:beta", Label: "测试 [Beta] / v2 🚀", Levels: levels},
		{ID: "other/next", Label: "测试 [Beta] / v2 🚀", Levels: levels},
		{ID: "test/empty", Levels: levels},
		{ID: "test/hidden", Label: "private\u202einput", Levels: levels},
	}
	catalog := make(map[string]magpieEntry)
	var ids []string
	for i, row := range rows {
		alias := fmt.Sprintf("mythos-magpie-%d", i+1)
		ids = append(ids, alias+"[1m]")
		catalog[alias] = row
	}
	catalog[rows[0].ID] = rows[0]
	ids = append(ids, rows[0].ID+"[1m]")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			json.NewEncoder(w).Encode(map[string]any{"data": rows})
			return
		}
		row, ok := catalog[strings.TrimPrefix(r.URL.Path, "/v1/models/")]
		if !ok {
			t.Errorf("unexpected route %q", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		row.Levels = []string{"medium", "high", "max"}
		json.NewEncoder(w).Encode(row)
	}))
	defer srv.Close()
	batch := queryMagpie(t.Context(), srv.URL, ids)
	b := &bridge{cfg: settings{UserPlugin: true, ModelOrigin: srv.URL}, stopped: true}
	b.magpie = magpieCatalog{watches: map[string]magpieWatch{}, cache: map[string]magpieEntry{}}
	v := event{ID: "local_1", ModelState: &modelReport{Model: ids[0]}}
	for _, id := range ids {
		b.magpie.watches[id] = magpieWatch{seen: time.Now()}
		v.Models = append(v.Models, session.Model{ID: id, Efforts: []string{"high", "xhigh", "max"}})
	}
	b.magpie.merge(time.Now(), ids, batch)
	b.observeMagpie(&v)
	menu := b.displayModels(modelCatalog(v.Models), true)
	if len(menu) != len(ids) {
		t.Fatal("missing model")
	}
	for i, m := range menu {
		want := rows[i%len(rows)].Label
		if i == 4 || i == 5 {
			want = ids[i]
		}
		if m.ID != ids[i] || m.Name != want || !slices.Equal(m.Efforts, []string{"high"}) {
			t.Errorf("entry %d: %+v", i, m)
		}
	}
	for _, bad := range []string{"https://host", "key=value", "name@example.com", "/Users/person/file", "token: value", "name\nnew", strings.Repeat("x", 257)} {
		if catalogLabel("team/test", bad) != "" {
			t.Errorf("unexpected display of %q", bad)
		}
	}
}

func TestMagpieAlias(t *testing.T) {
	const a = "mythos-magpie-1234567890[1m]"
	const z = "mythos-magpie-9876543210"
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Method != "GET" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("X-Api-Key") != "" {
			t.Error("unexpected request")
		}
		var body string
		switch r.RequestURI {
		case "/v1/models/sonnet":
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		case "/v1/models?limit=1000":
			body = `{"data":[{"id":"pool/gpt","magpie_label":"Claude-Opus-4.8 (1M context) · Pool","reasoning_levels":["low","medium","high","xhigh"]},{"id":"team/hy4std","magpie_label":"Hy4 · Team","reasoning_levels":["high"]}]}`
		case "/v1/models/mythos-magpie-1234567890":
			body = `{"id":"team/hy4std","reasoning_levels":["low","high"]}`
		case "/v1/models/mythos-magpie-9876543210":
			body = `{"id":"pool/gpt","reasoning_levels":["none","low","high","xhigh"]}`
		case "/v1/models/magpie-1":
			http.Redirect(w, r, "/v1/models/mythos-magpie-1234567890", 302)
			return
		default:
			t.Errorf("unexpected path %s", r.RequestURI)
		}
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()
	b := &bridge{cfg: settings{UserPlugin: true, ModelOrigin: server.URL}}
	sample := func() event {
		rows := []session.Model{{ID: a, Efforts: effortLevels}, {ID: z, Efforts: []string{"low", "medium", "high"}}, {ID: "sonnet", Name: "Ignored", Efforts: []string{"high"}}}
		return event{ID: "local_1", ModelState: &modelReport{Model: a, Effort: "high", Writable: true, FirstGate: true}, CreateTargets: &[]string{"p"}, Models: rows, StartModels: rows}
	}
	b.mu.Lock()
	first := sample()
	b.observeMagpie(&first)
	b.mu.Unlock()
	if len(first.Models[0].Efforts) > 0 {
		t.Fatal("effort before resolution")
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		b.mu.Lock()
		if !b.magpie.loading {
			break
		}
		b.mu.Unlock()
		if time.Now().After(deadline) {
			t.Fatal("catalog timeout")
		}
		time.Sleep(time.Millisecond)
	}
	defer b.mu.Unlock()
	v := sample()
	b.observeMagpie(&v)
	e := &engine{}
	e.observeModels(v)
	for _, rows := range [][]session.Model{b.displayModels(modelCatalog(e.models), true), b.displayModels(e.firstModels(v.StartModels), true)} {
		if len(rows) != 3 || rows[0].ID != a || rows[0].Name != "Hy4 · Team" || !slices.Equal(rows[0].Efforts, []string{"high"}) || rows[1].Name != "Claude-Opus-4.8 (1M context) · Pool" || !slices.Equal(rows[1].Efforts, []string{"low", "high"}) || rows[2].Name != "Sonnet" {
			t.Fatalf("%+v", rows)
		}
	}
	if hits.Load() != 4 || !e.selection.Writable {
		t.Fatal("cache or settings")
	}
	if len(resolveMagpie(context.Background(), server.URL, []string{"magpie-1", "magpie-1/path"})) != 0 || hits.Load() != 6 {
		t.Fatal("redirect or untrusted path")
	}
	if resolveMagpie(context.Background(), "https://example.com", []string{a}) != nil {
		t.Fatal("external gateway")
	}
}

func TestMagpieQualifiedClaudeRoute(t *testing.T) {
	const bare = "magpie-1234567890.anthropic.claude-opus-5-5"
	const id = bare + "[1m]"
	for _, invalid := range []string{bare + ".example", bare + "?other=1", id + "[1m]", bare + "/extra", strings.Replace(bare, ".anthropic.", ".other.", 1)} {
		if safeModelID(invalid) || magpieAlias.MatchString(invalid) {
			t.Fatalf("accepted malformed alias %q", invalid)
		}
	}
	if !customModelID(id) || !customModelID(bare) || fixedModel.MatchString(id) {
		t.Fatal("qualified alias must be a distinct custom model")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.RequestURI {
		case "/v1/models?limit=1000":
			fmt.Fprint(w, `{"data":[{"id":"pool/claude-opus-5.5","magpie_label":"Claude Opus 5.5 · Pool","reasoning_levels":["low","high","xhigh","max"]}]}`)
		case "/v1/models/" + bare:
			fmt.Fprint(w, `{"id":"pool/claude-opus-5.5","reasoning_levels":["low","medium","xhigh","max"]}`)
		default:
			t.Errorf("unexpected alias lookup %s", r.RequestURI)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	b := &bridge{cfg: settings{UserPlugin: true, ModelOrigin: server.URL}}
	rows := []session.Model{{ID: id, Efforts: []string{"low", "medium", "high", "xhigh"}}}
	sample := func() event {
		return event{ID: "local_1", Models: rows, StartModels: rows, ModelState: &modelReport{Model: id, Effort: "low", FirstGate: true}, CreateTargets: &[]string{"p"}}
	}
	b.mu.Lock()
	v := sample()
	b.observeMagpie(&v)
	b.mu.Unlock()
	waitMagpieBatch(t, b)
	b.mu.Lock()
	defer b.mu.Unlock()
	v = sample()
	b.observeMagpie(&v)
	e := &engine{}
	e.observeModels(v)
	for _, menu := range [][]session.Model{b.displayModels(e.models, true), b.displayModels(e.firstModels(v.StartModels), true)} {
		if len(menu) != 1 || menu[0].Name != "Claude Opus 5.5 · Pool" || menu[0].ID != id || !slices.Equal(menu[0].Efforts, []string{"low", "xhigh"}) {
			t.Fatalf("bad route or effort intersection: %+v", menu)
		}
	}
	if !e.allows(id, "xhigh") || e.allows(bare, "xhigh") || e.allows(id, "max") {
		t.Fatal("lost the exact route or native effort ceiling")
	}
}

func TestMagpieDirectDeploymentOnlyUsesPublishedMatches(t *testing.T) {
	const alias = "mythos-magpie-4321[1m]"
	const direct = "team/claude-opus-5-5[1m]"
	const hidden = "elsewhere/unlisted"
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.RequestURI {
		case "/v1/models/sonnet":
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		case "/v1/models?limit=1000":
			fmt.Fprint(w, `{"data":[{"id":"team/claude-opus-5.5","magpie_label":"Opus 5.5 · Team","reasoning_levels":["low","medium","high","max"]},{"id":"team/current","magpie_label":"Current · Team","reasoning_levels":["low","high"]}]}`)
		case "/v1/models/team%2Fclaude-opus-5-5":
			fmt.Fprint(w, `{"id":"team/claude-opus-5.5","reasoning_levels":["high","medium","xhigh"]}`)
		case "/v1/models/mythos-magpie-4321":
			fmt.Fprint(w, `{"id":"team/current","reasoning_levels":["low","high"]}`)
		default:
			t.Errorf("only the alias and matched public ID can leave the bridge: %s", r.RequestURI)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	b := &bridge{cfg: settings{UserPlugin: true, ModelOrigin: server.URL}}
	sample := func() event {
		rows := []session.Model{{ID: alias, Efforts: effortLevels}, {ID: direct, Efforts: []string{"low", "medium", "xhigh"}}, {ID: hidden}, {ID: "sonnet", Efforts: []string{"low", "high"}}}
		return event{ID: "local_test", Models: rows, StartModels: rows, GatewayLevels: []string{direct}, ModelState: &modelReport{Model: alias}}
	}
	b.mu.Lock()
	v := sample()
	if b.observeMagpie(&v) != nil || len(v.Models[1].Efforts) != 0 {
		t.Fatal("unverified levels")
	}
	b.mu.Unlock()
	waitMagpieBatch(t, b)
	b.mu.Lock()
	defer b.mu.Unlock()
	v = sample()
	got := b.observeMagpie(&v)
	if hits.Load() != 4 || len(got) != 1 || !slices.Equal(got[direct], []string{"medium", "high"}) {
		t.Fatalf("unexpected matches: %v", got)
	}
	for _, menu := range [][]session.Model{v.Models, v.StartModels} {
		if len(menu) != 4 || !slices.Equal(menu[1].Efforts, []string{"medium"}) || len(menu[2].Efforts) > 0 || len(menu[3].Efforts) != 2 {
			t.Fatalf("levels not bounded: %+v", menu)
		}
	}
	v = sample()
	v.ModelState.Model = "sonnet"
	if b.observeMagpie(&v) != nil || len(v.Models[1].Efforts) != 0 {
		t.Fatal("borrowed a different engine's verified levels")
	}
	v = sample()
	v.ModelState.Model, v.ModelState.GatewayRoute = direct, true
	v.Models = v.Models[1:]
	if !slices.Equal(b.observeMagpie(&v)[direct], []string{"medium", "high"}) {
		t.Fatal("a confirmed child lost its deployment after the active model changed")
	}
	v = sample()
	watch := b.magpie.watches[direct]
	watch.expires = time.Now().Add(-time.Minute)
	b.magpie.watches[direct] = watch
	if b.observeMagpie(&v) != nil || len(v.Models[1].Efforts) != 0 {
		t.Fatal("expired effort survived")
	}
}

func waitMagpieBatch(t *testing.T, b *bridge) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		b.mu.Lock()
		loading := b.magpie.loading
		b.mu.Unlock()
		if !loading {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("alias lookup did not finish")
		}
		time.Sleep(time.Millisecond)
	}
}

func magpieSample(id, project string, first, count int) event {
	var rows []session.Model
	for i := first; i < first+count; i++ {
		rows = append(rows, session.Model{ID: fmt.Sprintf("mythos-magpie-%d", i), Efforts: []string{"low", "medium", "high"}})
	}
	return event{ID: id, Project: project, ModelState: &modelReport{Model: rows[0].ID, Effort: "high", FirstGate: true},
		Models: rows, StartModels: rows, CreateTargets: &[]string{project}}
}

// Three matching menus plus one different picker, sharing just one route.
// Every HTTP request is received by this fixture's anonymous loopback API.
func TestMagpieConcurrentDesktopMenus(t *testing.T) {
	var lists, details, empty atomic.Int32
	var records []string
	for i := 1; i <= 96; i++ {
		records = append(records, fmt.Sprintf(`{"id":"pool/model-%d","magpie_label":"Model %d","reasoning_levels":["low","high","max"]}`, i, i))
	}
	body := `{"data":[` + strings.Join(records, ",") + `]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() == "/v1/models?limit=1000" {
			lists.Add(1)
			if empty.Load() != 0 {
				_, _ = w.Write([]byte(`{"data":[]}`))
				return
			}
			_, _ = w.Write([]byte(body))
			return
		}
		n, ok := strings.CutPrefix(r.URL.Path, "/v1/models/mythos-magpie-")
		if !ok {
			t.Error("unrecognized detail")
			http.NotFound(w, r)
			return
		}
		details.Add(1)
		_, _ = fmt.Fprintf(w, `{"id":"pool/model-%s","reasoning_levels":["medium","high","max"]}`, n)
	}))
	defer server.Close()
	b := &bridge{cfg: settings{UserPlugin: true, ModelOrigin: server.URL}}
	sample := func(engine int) event {
		if engine == 4 {
			return magpieSample("local_four", "different", 41, 56)
		}
		return magpieSample(fmt.Sprintf("local_%d", engine), "shared", 1, 41)
	}
	poll := func(engine int) event {
		v := sample(engine)
		b.mu.Lock()
		defer b.mu.Unlock()
		b.observeMagpie(&v)
		v.Models = b.displayModels(modelCatalog(v.Models), true)
		return v
	}
	for i := 1; i <= 3; i++ {
		poll(i)
	}
	waitMagpieBatch(t, b)
	if lists.Load() != 1 || details.Load() != 41 {
		t.Fatal("did not coalesce matching pickers", lists.Load(), details.Load())
	}
	// Avoid a wall-clock delay in the test without changing any alias TTL.
	b.mu.Lock()
	b.magpie.next = time.Time{}
	b.mu.Unlock()
	fourth := poll(4)
	if fourth.Models[0].Name != "Model 41" || len(fourth.Models[1].Efforts) != 0 {
		t.Fatal("unverified effort or lost shared alias")
	}
	waitMagpieBatch(t, b)
	check := func(engine int) {
		v := poll(engine)
		if len(v.Models) != len(sample(engine).Models) || len(v.StartModels) != len(v.Models) {
			t.Error("menus were combined for display")
			return
		}
		for i, m := range v.Models {
			want := "Model " + strings.TrimPrefix(m.ID, "mythos-magpie-")
			if m.Name != want || !slices.Equal(m.Efforts, []string{"high"}) || v.StartModels[i].ID != m.ID || !slices.Equal(v.StartModels[i].Efforts, m.Efforts) {
				t.Errorf("lost or widened an alias in %s: %+v", v.Project, m)
				return
			}
		}
	}
	var wg sync.WaitGroup
	for i := 1; i <= 4; i++ {
		wg.Go(func() {
			for range 20 {
				check(i)
			}
		})
	}
	wg.Wait()
	if lists.Load() != 2 || details.Load() != 96 {
		t.Fatal("re-requested a fresh alias", lists.Load(), details.Load())
	}
	// A fifth, unresolved menu encounters an empty API. Previous complete
	// entries remain available without extending their lifetime.
	empty.Store(1)
	b.mu.Lock()
	b.magpie.next = time.Time{}
	unresolved := magpieSample("local_five", "other", 97, 1)
	b.observeMagpie(&unresolved)
	b.mu.Unlock()
	waitMagpieBatch(t, b)
	check(1)
	check(4)
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.magpie.cache) != 96 || details.Load() != 96 || lists.Load() != 3 || b.magpie.loading ||
		b.magpie.next.Before(time.Now().Add(20*time.Second)) {
		t.Fatal("empty listing erased or repeatedly refreshed the union")
	}
}

func TestMagpieExpiryPartialAndContradiction(t *testing.T) {
	const a, extended, b, c = "mythos-magpie-1", "mythos-magpie-1[1m]", "magpie-2", "magpie-3"
	var details atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			_, _ = w.Write([]byte(`{"data":[{"id":"team/alpha","magpie_label":"Verified","reasoning_levels":["high"]}]}`))
			return
		}
		details.Add(1)
		switch r.URL.Path {
		case "/v1/models/mythos-magpie-1":
			_, _ = w.Write([]byte(`{"id":"team/alpha","reasoning_levels":["high","max"]}`))
		case "/v1/models/magpie-2":
			http.Error(w, "busy", 503)
		case "/v1/models/magpie-3":
			_, _ = w.Write([]byte(`{"id":"team/conflict","reasoning_levels":["high"]}`))
		default:
			t.Error("unknown URL")
		}
	}))
	defer server.Close()
	ids := []string{a, extended, b, c}
	result := queryMagpie(t.Context(), server.URL, ids)
	if details.Load() != 3 || len(result.rows) != 2 || result.rows[a].Label != "Verified" || result.rows[extended].Label != "Verified" ||
		!result.invalid[c] || result.invalid[b] || !result.tried[b] {
		t.Fatal("incorrect alias or failure classification")
	}
	now := time.Now()
	m := magpieCatalog{cache: map[string]magpieEntry{}, watches: map[string]magpieWatch{}}
	for _, id := range ids {
		m.watches[id] = magpieWatch{seen: now, expires: now.Add(time.Minute)}
		m.cache[id] = magpieEntry{ID: "team/previous", Label: "Previous", Levels: []string{"low"}}
	}
	m.merge(now, ids, result)
	if len(m.cache) != 3 || m.cache[b].Label != "Previous" || m.cache[c].Label != "" || !slices.Equal(m.cache[a].Levels, []string{"high"}) ||
		m.watches[b].expires != now.Add(time.Minute) || m.watches[b].next != now.Add(magpieRetry) {
		t.Fatal("partial refresh widened or erased unrelated aliases")
	}
	if _, ok := m.verified(b, now.Add(time.Minute)); ok {
		t.Fatal("transient failure extended an expired mapping")
	}
	m.merge(now.Add(magpieRefresh), []string{a, extended}, magpieBatch{})
	if _, ok := m.verified(a, now.Add(magpieLifetime-time.Second)); !ok {
		t.Fatal("stale while still valid")
	}
	if _, ok := m.verified(a, now.Add(magpieLifetime)); ok {
		t.Fatal("old route survived hard expiry")
	}
	m.prune(now.Add(magpieLifetime + time.Second))
	if len(m.cache) != 0 || len(m.watches) != 0 {
		t.Fatal("retired aliases retained")
	}
}

func TestMagpieBoundedRecentAliases(t *testing.T) {
	now := time.Now()
	m := magpieCatalog{watches: map[string]magpieWatch{}, cache: map[string]magpieEntry{}}
	for i := 0; i < magpieBatchSize+10; i++ {
		m.watches[fmt.Sprintf("magpie-%d", i)] = magpieWatch{seen: now}
	}
	m.watches["magpie-000"] = magpieWatch{seen: now.Add(-2 * engineTTL)}
	first := m.due(now)
	if len(first) != magpieBatchSize || slices.Contains(first, "magpie-000") {
		t.Fatal("batch exceeded bound or included stale engines")
	}
	partial := magpieBatch{rows: map[string]magpieEntry{}, tried: map[string]bool{first[0]: true}}
	m.merge(now, first, partial)
	next := m.due(now.Add(magpieBatchGap))
	if slices.Contains(next, first[0]) || !slices.Contains(next, first[1]) {
		t.Fatal("a timeout starved unattempted aliases")
	}
	for _, s := range []settings{{}, {UserPlugin: true, ModelOrigin: "https://example.com"}, {ModelOrigin: "http://127.0.0.1:1234"}} {
		b := &bridge{cfg: s}
		v := magpieSample("local_1", "p", 1, 2)
		b.observeMagpie(&v)
		if b.magpie.loading || len(b.magpie.watches) > 0 || len(v.Models[0].Efforts) > 0 {
			t.Fatal("unauthorized lookup or effort")
		}
	}
}

func TestMagpieBuiltinStatusAndVersionAreScoped(t *testing.T) {
	const active = "mythos-magpie-123"
	const fullID = "pool/claude-opus-5.6"
	var back atomic.Bool
	var probes atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"pool/current","magpie_label":"Other · Pool","reasoning_levels":["high"]},{"id":"pool/claude-opus-5.6","magpie_label":"Opus · Pool","reasoning_levels":["low","high"]}]}`)
		case "/v1/models/" + active:
			fmt.Fprint(w, `{"id":"pool/current","reasoning_levels":["high"]}`)
		case "/v1/models/opus", "/v1/models/opus[1m]":
			probes.Add(1)
			if r.URL.Path == "/v1/models/opus[1m]" && !back.Load() {
				http.NotFound(w, r)
				return
			}
			fmt.Fprint(w, `{"id":"pool/claude-opus-5.6","reasoning_levels":["medium","high"]}`)
		case "/v1/models/sonnet":
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		case "/v1/models/best":
			http.Error(w, "not permitted", http.StatusForbidden)
		default:
			t.Errorf("unknown probe %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer s.Close()
	b := &bridge{cfg: settings{UserPlugin: true, ModelOrigin: s.URL}}
	sample := func() event {
		rows := []session.Model{{ID: active, Efforts: effortLevels}, {ID: "opus", Efforts: effortLevels}, {ID: "opus[1m]", Efforts: effortLevels}, {ID: "sonnet", Efforts: effortLevels}, {ID: "best", Efforts: effortLevels}}
		return event{ID: "local_1", ModelState: &modelReport{Model: active}, Models: rows, StartModels: rows}
	}
	poll := func(v event) event {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.observeMagpie(&v)
		return v
	}
	poll(sample())
	waitMagpieBatch(t, b)
	v := poll(sample())
	if probes.Load() != 2 {
		t.Fatal("context variants must resolve independently")
	}
	for _, list := range [][]session.Model{v.Models, v.StartModels} {
		menu := b.displayModels(modelCatalog(list), true)
		if len(menu) != 4 || offered(menu, "opus[1m]", "") || !offered(menu, "sonnet", "low") || !offered(menu, "best", "low") || menu[1].ID != "opus" || menu[1].Name != "Claude Opus 5.6 · Pool" || !slices.Equal(menu[1].Efforts, []string{"high"}) {
			t.Fatalf("unexpected model list: %+v", menu)
		}
	}
	other := sample()
	other.ModelState.Model = "sonnet"
	other = poll(other)
	if !offered(other.Models, "opus[1m]", "low") || b.displayModels(modelCatalog(other.Models), false)[1].Name != "Opus" {
		t.Fatal("unrelated engine changed")
	}
	if got := b.magpie.cache["opus"].ID; got != fullID {
		t.Fatal(got)
	}
	back.Store(true)
	b.mu.Lock()
	w := b.magpie.watches["opus[1m]"]
	w.next = time.Time{}
	b.magpie.watches["opus[1m]"] = w
	b.magpie.next = time.Time{}
	b.mu.Unlock()
	poll(sample())
	waitMagpieBatch(t, b)
	if !offered(poll(sample()).Models, "opus[1m]", "high") {
		t.Fatal("recovered route still hidden")
	}
}

func TestConcreteClaudeVersionComesOnlyFromID(t *testing.T) {
	for id, want := range map[string]string{
		"opus": "Opus", "claude-opus-5-5": "Claude Opus 5.5", "claude-sonnet-5-6[1m]": "Claude Sonnet 5.6 [1m]",
		"team/claude-haiku-5.5":     "Claude Haiku 5.5 · team",
		"vendor/claude-opus-4-8-1m": "Claude Opus 4.8 [1m] · vendor",
		"claude-sonnet-4-20250514":  "Claude Sonnet 4",
	} {
		actual := modelCatalog([]session.Model{{ID: id}})
		if len(actual) != 1 || actual[0].ID != id || actual[0].Name != want {
			t.Errorf("id=%s: %+v want %s", id, actual, want)
		}
	}
}
