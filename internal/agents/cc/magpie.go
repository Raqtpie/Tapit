package cc

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"tapit/internal/display"
	"tapit/protocol/session"
)

// Desktop's third-party picker routes through aliases. Keep the complete
// alias (including [1m]) on all commands. Only the local catalog lookup
// uses the bare alias. A label is never a routing key or an authorization.
// Match the same complete Desktop IDs as the Mod. In particular the
// .anthropic.claude-… suffix belongs to the route, not just its label.
var magpieAlias = regexp.MustCompile(`^(?:(?:mythos-)?magpie-[0-9]{1,12}|magpie-[0-9]{1,12}\.anthropic\.claude-(?:opus|sonnet|haiku|fable)-[0-9]+(?:-[0-9]+)*)(?:\[1m\])?$`)

// A verified deployment key is only compared locally. It need not be a
// selectable Desktop slug and must never become one through discovery.
func deploymentKey(id string) bool {
	return id != "" && len(id) <= 256 && !strings.ContainsRune(id, unicode.ReplacementChar) &&
		!strings.ContainsFunc(id, func(r rune) bool { return !unicode.IsGraphic(r) || unicode.IsSpace(r) })
}

// Accept ordinary printable punctuation, including spaced "@" variants.
// A missing, repeated or undisplayable label says nothing about the route.
var privateLabel = regexp.MustCompile(`(?i)(?:\S+@\S+\.\S+|://|(?:^|\s)(?:/|~/|\.\.?/)\S|\\)`)

func catalogLabel(id, label string) string {
	label = strings.TrimSpace(label)
	if label == "" || len(label) > 256 || strings.ContainsRune(label, unicode.ReplacementChar) ||
		strings.ContainsFunc(label, func(r rune) bool { return !unicode.IsPrint(r) }) ||
		privateLabel.MatchString(label) || privateModel.MatchString(label) || !display.SafeText(label) {
		return ""
	}
	if safeModelID(id) {
		label = concreteClaudeName(id, label)
	}
	return label
}

// Desktop spells the version in a provider-qualified Claude deployment
// with a dash. This is only a lookup candidate: the gateway must return
// the same concrete ID for the unmodified Desktop route (minus [1m]).
var desktopClaudeVersion = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9_-]*/claude-(?:opus|sonnet|haiku|fable)-[0-9]+)-([0-9]+)(-1m)?$`)

func publishedDeployment(bare string, entries map[string]magpieEntry) string {
	if _, exact := entries[bare]; exact {
		return bare
	}
	candidate := desktopClaudeVersion.ReplaceAllString(bare, "$1.$2$3")
	return entries[candidate].ID
}

type magpieEntry struct {
	ID     string   `json:"id"`
	Label  string   `json:"magpie_label"`
	Levels []string `json:"reasoning_levels"`
}

const (
	magpieRefresh  = 4 * time.Minute
	magpieLifetime = 5 * time.Minute
	magpieRetry    = 30 * time.Second
	magpieBatchGap = 2 * time.Second
	// Bound concurrent metadata lookups only. Further batches follow automatically.
	magpieBatchSize  = 128
	magpieWatchLimit = 8 * magpieBatchSize
)

type magpieWatch struct {
	seen, next, expires, missingUntil time.Time
}

type magpieCatalog struct {
	cache       map[string]magpieEntry
	watches     map[string]magpieWatch
	next, sweep time.Time
	loading     bool
}

// A missing response is not negative evidence. A successful detail that
// contradicts the listing, however, immediately retires that alias alone.
type magpieBatch struct {
	rows                    map[string]magpieEntry
	tried, invalid, missing map[string]bool
}

// A failed transport, malformed response or partial directory is never a
// negative model lookup. Only the individual route's HTTP 404 is conclusive.
func magpieGet(ctx context.Context, c *http.Client, url string, max int64, dst any) int {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0
	}
	req.Header.Set("anthropic-version", "2023-06-01")
	res, err := c.Do(req)
	if err != nil {
		return 0
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return res.StatusCode
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, max+1))
	if err != nil || int64(len(data)) > max || json.Unmarshal(data, dst) != nil {
		return 0
	}
	return http.StatusOK
}

// Only the local Magpie public models API. No redirection, HTTP proxy,
// cookies, authorization or requests to the provider. Alias and listing
// must agree on a unique concrete ID, independent of picker ordering.
func resolveMagpie(ctx context.Context, origin string, ids []string) map[string]magpieEntry {
	return queryMagpie(ctx, origin, ids).rows
}

func queryMagpie(ctx context.Context, origin string, ids []string) magpieBatch {
	if !ValidModelOrigin(origin) || !strings.HasPrefix(origin, "http://127.0.0.1:") || len(ids) == 0 || len(ids) > magpieBatchSize {
		return magpieBatch{}
	}
	tr := &http.Transport{MaxIdleConnsPerHost: 2}
	defer tr.CloseIdleConnections()
	c := &http.Client{Transport: tr, Timeout: 1500 * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var catalog struct {
		Data []magpieEntry
		More bool `json:"has_more"`
	}
	if magpieGet(ctx, c, origin+"/v1/models?limit=1000", 2<<20, &catalog) != http.StatusOK || catalog.More || len(catalog.Data) == 0 || len(catalog.Data) > 1000 {
		return magpieBatch{}
	}
	entries := map[string]magpieEntry{}
	for _, row := range catalog.Data {
		if _, ok := entries[row.ID]; ok {
			return magpieBatch{}
		}
		entries[row.ID] = row
	}
	out := magpieBatch{rows: map[string]magpieEntry{}, tried: map[string]bool{}, invalid: map[string]bool{}, missing: map[string]bool{}}
	// Only coalesce identical public URLs within this batch. The picker
	// IDs and cache keys always retain the original [1m] suffix.
	byURL := make(map[string][]string)
	var order []string
	for _, alias := range ids {
		bare := strings.TrimSuffix(alias, "[1m]")
		if builtinAlias(alias) {
			// Unlike provider deployments, check each literal engine alias,
			// including its context suffix. The two can resolve differently.
			bare = alias
		} else if !magpieAlias.MatchString(alias) {
			// A fallback picker may use the published deployment ID itself.
			// Never send a private engine-only name as a lookup to the gateway.
			if !customModelID(alias) {
				continue
			}
			if publishedDeployment(bare, entries) == "" {
				out.tried[alias], out.invalid[alias] = true, true
				continue
			}
		}
		if len(byURL[bare]) == 0 {
			order = append(order, bare)
		}
		byURL[bare] = append(byURL[bare], alias)
	}
	for _, bare := range order {
		if ctx.Err() != nil {
			break
		}
		for _, alias := range byURL[bare] {
			out.tried[alias] = true
		}
		var detail magpieEntry
		status := magpieGet(ctx, c, origin+"/v1/models/"+url.PathEscape(bare), 64<<10, &detail)
		if status != http.StatusOK {
			if status == http.StatusNotFound {
				for _, id := range byURL[bare] {
					out.missing[id] = true
				}
			}
			continue
		}
		row, ok := entries[detail.ID]
		routeMatches := builtinAlias(bare) || magpieAlias.MatchString(bare) || publishedDeployment(bare, entries) == detail.ID
		if !ok || !routeMatches || !deploymentKey(row.ID) {
			for _, alias := range byURL[bare] {
				out.invalid[alias] = true
			}
			continue
		}
		var levels []string
		for _, v := range effortLevels {
			if slices.Contains(row.Levels, v) && slices.Contains(detail.Levels, v) {
				levels = append(levels, v)
			}
		}
		row.Levels = levels
		row.Label = catalogLabel(row.ID, row.Label)
		for _, alias := range byURL[bare] {
			out.rows[alias] = row
		}
	}
	return out
}

// Alias sightings are a union of recent eligible engine heartbeats; one
// picker is never authoritative for the others. Bound both positive and
// negative entries, and let absent engines age out without refreshing them.
func (m *magpieCatalog) prune(now time.Time) {
	if now.Before(m.sweep) {
		return
	}
	m.sweep = now.Add(time.Second)
	full := len(m.watches) >= magpieWatchLimit
	for id, watch := range m.watches {
		if !now.Before(watch.expires) {
			delete(m.cache, id)
		}
		if now.Sub(watch.seen) > magpieRetry && (!now.Before(watch.expires) || full) {
			delete(m.watches, id)
			delete(m.cache, id)
		}
	}
}

func (m *magpieCatalog) due(now time.Time) []string {
	var ids []string
	for id, watch := range m.watches {
		if now.Sub(watch.seen) <= engineTTL && !now.Before(watch.next) {
			ids = append(ids, id)
		}
	}
	slices.SortFunc(ids, func(a, b string) int {
		if c := m.watches[a].next.Compare(m.watches[b].next); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	return ids[:min(len(ids), magpieBatchSize)]
}

func (m *magpieCatalog) merge(now time.Time, ids []string, result magpieBatch) {
	for _, id := range ids {
		watch, present := m.watches[id]
		if !present {
			continue
		}
		if row, ok := result.rows[id]; ok {
			m.cache[id] = row
			watch.missingUntil = time.Time{}
			watch.next, watch.expires = now.Add(magpieRefresh), now.Add(magpieLifetime)
		} else if result.missing[id] {
			delete(m.cache, id)
			watch.expires = time.Time{}
			watch.next, watch.missingUntil = now.Add(magpieRetry), now.Add(magpieLifetime)
		} else {
			// An empty/partial listing or a failed individual request
			// never extends the last verified five-minute lifetime.
			if result.invalid[id] || !now.Before(watch.expires) {
				delete(m.cache, id)
			}
			if result.rows == nil || result.tried[id] {
				watch.next = now.Add(magpieRetry)
			}
			// An unattempted detail stays due if the batch timed out.
		}
		m.watches[id] = watch
	}
	m.next = now.Add(magpieBatchGap)
	if result.rows == nil {
		m.next = now.Add(magpieRetry)
	}
}

// Allow simultaneous Desktop polls to join the first batch. Never hold
// b.mu during HTTP; only one bounded batch can be in flight per bridge.
func (b *bridge) refreshMagpie(origin string) {
	b.mu.Lock()
	m := &b.magpie
	ids := m.due(time.Now())
	if b.stopped || len(ids) == 0 {
		m.loading = false
		b.mu.Unlock()
		return
	}
	b.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result := queryMagpie(ctx, origin, ids)
	b.mu.Lock()
	defer b.mu.Unlock()
	m.loading = false
	if !b.stopped {
		m.merge(time.Now(), ids, result)
	}
}

func (m *magpieCatalog) verified(id string, now time.Time) (magpieEntry, bool) {
	row, ok := m.cache[id]
	if ok && !now.Before(m.watches[id].expires) {
		delete(m.cache, id)
		return magpieEntry{}, false
	}
	return row, ok
}

// Called with b.mu held. Polling, pending approvals and interruptions must
// not wait for model discovery. The cache is scoped to this bridge only.
func (b *bridge) observeMagpie(v *event) map[string][]string {
	if isCLI(v.ID) {
		return nil
	}
	origin := b.cfg.ModelOrigin
	bound := v.ModelState != nil && (magpieAlias.MatchString(v.ModelState.Model) ||
		v.ModelState.GatewayRoute && customModelID(v.ModelState.Model))
	if origin == "" && b.cfg.UserPlugin && bound {
		origin = "http://127.0.0.1:3425"
	}
	local := b.cfg.UserPlugin && v.ModelState != nil && strings.HasPrefix(origin, "http://127.0.0.1:") && ValidModelOrigin(origin)
	// Only a Magpie-backed session may borrow its deployment metadata.
	// The active ID itself must resolve against this same local catalog.
	direct := local && bound
	m := &b.magpie
	now := time.Now()
	m.prune(now)
	found, pending := false, false
	for _, row := range v.Models {
		if !magpieAlias.MatchString(row.ID) && !(direct && (customModelID(row.ID) || builtinAlias(row.ID))) {
			continue
		}
		found = true
		if !local {
			continue
		}
		if m.watches == nil {
			m.watches = make(map[string]magpieWatch)
			m.cache = make(map[string]magpieEntry)
		}
		watch, exists := m.watches[row.ID]
		if !exists && len(m.watches) >= magpieWatchLimit {
			continue
		}
		watch.seen = now
		m.watches[row.ID] = watch
		pending = pending || !now.Before(watch.next)
	}
	if !found && len(v.GatewayLevels) == 0 {
		return nil
	}
	if pending && !m.loading && !now.Before(m.next) && !b.stopped {
		m.loading = true
		time.AfterFunc(100*time.Millisecond, func() { b.refreshMagpie(origin) })
	}
	// Return only exact deployment matches to the same engine. The Mod
	// intersects these with modelSettings and the global policy ceiling.
	var verified map[string][]string
	active := false
	if direct {
		if _, ok := m.verified(v.ModelState.Model, now); ok {
			active = true
			for _, row := range v.Models {
				if magpieAlias.MatchString(row.ID) {
					continue
				}
				if entry, ok := m.verified(row.ID, now); ok {
					if verified == nil {
						verified = make(map[string][]string)
					}
					verified[row.ID] = entry.Levels
				}
			}
		}
	}
	// Only narrow the levels supplied by this engine, including any policy cap.
	// Never add a model to either the live menu or the first-turn offers.
	restrict := func(rows []session.Model) []session.Model {
		result := make([]session.Model, 0, len(rows))
		for _, r := range rows {
			if (active || local && magpieAlias.MatchString(r.ID)) && now.Before(m.watches[r.ID].missingUntil) {
				continue
			}
			levels, matched := verified[r.ID]
			if magpieAlias.MatchString(r.ID) {
				entry, _ := m.verified(r.ID, now)
				levels = entry.Levels
				matched = true
			}
			if matched || slices.Contains(v.GatewayLevels, r.ID) {
				r.Efforts = slices.DeleteFunc(slices.Clone(r.Efforts), func(s string) bool { return !slices.Contains(levels, s) })
			}
			result = append(result, r)
		}
		return result
	}
	v.Models = restrict(v.Models)
	v.StartModels = restrict(v.StartModels)
	return verified
}

// Desktop sometimes offers the active native alias and its provider ID in
// one menu. Keep the working alias for a fresh session only if every source
// offering the provider also offers that alias with the very same options.
// Saved picks and existing chats continue to use their original IDs.
func (m *magpieCatalog) firstPicker(rows []session.Model, parents []parentOffer) []session.Model {
	now := time.Now()
	hides := map[string]bool{}
	for _, p := range parents {
		alias := p.model
		if !magpieAlias.MatchString(alias) {
			continue
		}
		bound, ok := m.verified(alias, now)
		if !ok || bound.ID == "" {
			continue
		}
		direct := bound.ID
		if strings.HasSuffix(alias, "[1m]") {
			direct += "[1m]"
		}
		other, ok := m.verified(direct, now)
		if !ok || other.ID != bound.ID || direct == alias {
			continue
		}
		same := true
		for _, source := range parents {
			if source.model == direct {
				same = false
				break
			}
			i := slices.IndexFunc(source.models, func(r session.Model) bool { return r.ID == direct })
			if i < 0 {
				continue
			}
			j := slices.IndexFunc(source.models, func(r session.Model) bool { return r.ID == alias })
			if j < 0 || !slices.Equal(source.models[i].Efforts, source.models[j].Efforts) {
				same = false
				break
			}
		}
		if same {
			hides[direct] = true
		}
	}
	return slices.DeleteFunc(rows, func(r session.Model) bool { return hides[r.ID] })
}

func (b *bridge) displayModels(rows []session.Model, scoped bool) []session.Model {
	now := time.Now()
	for i, r := range rows {
		if !scoped && !magpieAlias.MatchString(r.ID) {
			continue
		}
		if entry, ok := b.magpie.verified(r.ID, now); ok && entry.Label != "" {
			rows[i].Name = entry.Label
		}
	}
	return rows
}
