package cc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"tapit/internal/agents"
	"tapit/internal/localipc"
	"tapit/protocol/session"
)

// CreationAttempts counts Desktop starts since this bridge opened. A
// dispatch is delivery to a Mod, not a promise that Desktop created a
// chat. Child/claim/release are milestones of the selected-model path.
type CreationAttempts struct {
	LastFailureStage string `json:"last_failure_stage,omitempty"`
	Dispatched       uint64 `json:"dispatched"`
	FirstGate        uint64 `json:"first_gate"`
	Child            uint64 `json:"child_confirmed"`
	Claimed          uint64 `json:"child_claimed"`
	Released         uint64 `json:"prompt_released"`
	Confirmed        uint64 `json:"confirmed"`
	NotDispatched    uint64 `json:"not_dispatched"`
	Unconfirmed      uint64 `json:"unconfirmed"`
}

func (b *bridge) recordStart(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case err == nil:
		b.starts.Confirmed++
	case errors.Is(err, agents.ErrStartNotDispatched):
		b.starts.NotDispatched++
	default:
		b.starts.Unconfirmed++
	}
}

// CreationReport has no session IDs, tool arguments, directory names or rule
// text. Projects follow the registration order. This is a local diagnostic,
// never a grant. Start must still recheck the exact input on the live host.
type CreationReport struct {
	PromptSuggestions *PromptSuggestionCounts `json:"prompt_suggestions,omitempty"`

	SideCatalogSessions  int               `json:"side_catalog_sessions"`
	GroupedSideChats     int               `json:"grouped_side_chats"`
	ChildCatalogSessions int               `json:"child_catalog_sessions"`
	GroupedChildChats    int               `json:"grouped_child_chats"`
	Attempts             *CreationAttempts `json:"attempts,omitempty"`
	SteerSessions        int               `json:"steer_sessions"`
	EffortSessions       int               `json:"effort_sessions"`
	Indexed              int               `json:"indexed_sessions"`
	ProjectTotals        []int             `json:"project_totals,omitempty"`

	ModeWritable   int               `json:"mode_writable_sessions,omitempty"`
	ModelWritable  int               `json:"model_writable_sessions,omitempty"`
	NativeModels   int               `json:"native_models,omitempty"` // Union of engine IDs, not a provider model count.
	Menus          []ModelMenuCounts `json:"picker_counts,omitempty"`
	ResolvedRoutes int               `json:"distinct_alias_targets,omitempty"`
	Aliases        int               `json:"native_aliases,omitempty"`
	Resolved       int               `json:"resolved_aliases,omitempty"`
	WithEffort     int               `json:"models_with_effort,omitempty"`
	Multiple       int               `json:"models_with_multiple_efforts,omitempty"`

	Status   string   `json:"status"`
	Live     int      `json:"desktop_sessions"`
	Idle     int      `json:"idle_sessions"`
	Projects []string `json:"projects,omitempty"`
}

// Count live Desktop sessions once per stage in their current binding.
// A read means the bridge returned a hint, not that a phone rendered it.
type PromptSuggestionCounts struct {
	Registered int `json:"registered_sessions"`
	Reporting  int `json:"reporting_sessions"`
	Callback   int `json:"callback_sessions"`
	Shown      int `json:"shown_sessions"`
	Accepted   int `json:"accepted_sessions"`
	Read       int `json:"read_sessions"`
}

func (c *PromptSuggestionCounts) observe(e *engine) {
	if !e.canPromptSuggestion {
		return
	}
	c.Registered++
	s := e.promptSignals
	if s.Epoch == "" || s.Epoch != e.startEpoch {
		return
	}
	c.Reporting++
	if s.Received {
		c.Callback++
	}
	if s.Shown {
		c.Shown++
	}
	if s.accepted {
		c.Accepted++
	}
	if s.read {
		c.Read++
	}
}

// These are counts, never IDs, user labels, project paths or session names.
// Separate per-engine observations from the union above. Desktop and the
// engine settings fallback can use different IDs for the same deployment.
type ModelMenuCounts struct {
	IDs         int `json:"ids"`
	Aliases     int `json:"aliases"`
	Builtins    int `json:"builtins"`
	Deployments int `json:"deployments"`
	Matched     int `json:"catalog_matches"`
	WithEffort  int `json:"with_effort"`
	StartIDs    int `json:"start_ids"`
}

func checkState(s string) bool {
	switch s {
	case "ready", "rule_ask", "ask", "denied", "restricted", "no_tool", "unknown":
		return true
	}
	return false
}

func (b *bridge) creationReport() CreationReport {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := CreationReport{Status: "no_session", PromptSuggestions: &PromptSuggestionCounts{}}
	if counts := b.starts; counts != (CreationAttempts{}) {
		out.Attempts = &counts
	}
	// A user may have multiple Desktop engines with different menus. Report
	// the union of observed IDs and the widest offer seen for each, without
	// using this diagnostic to construct any session's actual menu.
	widths := make(map[string]int)
	var idle []*engine
	for _, id := range b.order {
		if isCLI(id) {
			continue
		}
		if b.groupedChat(id) {
			if b.nested[id].kind == "side" {
				out.GroupedSideChats++
			} else {
				out.GroupedChildChats++
			}
		}
		e := b.live(id)
		if e == nil {
			continue
		}
		out.Live++
		out.PromptSuggestions.observe(e)
		if e.sideCatalog {
			out.SideCatalogSessions++
		}
		if e.childCatalog {
			out.ChildCatalogSessions++
		}
		if e.canSteer {
			out.SteerSessions++
		}
		if slices.ContainsFunc(e.models, func(m session.Model) bool { return len(m.Efforts) > 1 }) {
			out.EffortSessions++
		}
		if e.job == nil && e.current.State != "running" && (e.ask == nil || !e.ask.open()) && !e.hasQuestion() {
			idle = append(idle, e)
			if b.canSwitch(e) {
				out.ModeWritable++
			}
			if e.writableModel() {
				out.ModelWritable++
			}
		}
		menu := ModelMenuCounts{IDs: len(e.models), StartIDs: len(e.startModels)}
		for _, m := range e.models {
			switch {
			case magpieAlias.MatchString(m.ID):
				menu.Aliases++
			case modelID.MatchString(m.ID):
				menu.Builtins++
			default:
				menu.Deployments++
				if entry, ok := b.magpie.verified(m.ID, time.Now()); ok && entry.ID != "" {
					menu.Matched++
				}
			}
			if len(m.Efforts) > 0 {
				menu.WithEffort++
			}
			widths[m.ID] = max(widths[m.ID], len(m.Efforts))
		}
		out.Menus = append(out.Menus, menu)
	}
	out.NativeModels = len(widths)
	routes := make(map[string]bool)
	for id, width := range widths {
		if magpieAlias.MatchString(id) {
			out.Aliases++
			if entry, ok := b.magpie.verified(id, time.Now()); ok {
				out.Resolved++
				if entry.ID != "" {
					routes[entry.ID] = true
				}
			}
		}
		if width > 0 {
			out.WithEffort++
		}
		if width > 1 {
			out.Multiple++
		}
	}
	out.ResolvedRoutes = len(routes)
	for _, p := range b.discovered.projects(b.cfg) {
		n := 0
		for _, id := range b.order {
			if !isCLI(id) && b.index[id].Project == p.ID {
				n++
			}
		}
		out.Indexed += n
		out.ProjectTotals = append(out.ProjectTotals, n)
	}
	out.Idle = len(idle)
	switch {
	case !b.cfg.Create:
		out.Status = "disabled"
	case out.Live == 0:
	case out.Idle == 0:
		out.Status = "busy"
	default:
		out.Status = "checked"
		for _, p := range b.discovered.projects(b.cfg) {
			state := ""
			for _, e := range idle {
				if e.createTargets != nil && slices.Contains(e.createTargets, p.ID) {
					state = "ready"
					break
				}
				next := e.creationNotes[p.ID]
				if !checkState(next) || next == "ready" {
					next = "unknown"
				}
				if state == "" {
					state = next
				} else if state != next {
					state = "mixed"
				}
			}
			out.Projects = append(out.Projects, state)
		}
	}
	return out
}

// This read stays on the private Mod socket. A missing or older listener
// never starts Desktop, wakes a conversation or issues a trial tool call.
func CreationStatus(ctx context.Context, home string) *CreationReport {
	a := Adapter{Home: home}
	root := a.root()
	if _, err := os.Lstat(filepath.Join(root, "enabled")); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	unknown := &CreationReport{Status: "unavailable"}
	st, err := os.Lstat(root)
	if err != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return unknown
	}
	st, err = os.Lstat(filepath.Join(root, "enabled"))
	if err != nil || !st.Mode().IsRegular() || st.Size() > 1<<20 {
		return unknown
	}
	cfg, err := a.readConfig("enabled")
	if err != nil {
		return unknown
	}
	st, err = os.Lstat(cfg.Socket)
	if err != nil || st.Mode()&os.ModeSocket == 0 || st.Mode().Perm()&0077 != 0 {
		return unknown
	}
	tr := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return localipc.DialContext(ctx, cfg.Socket)
	}}
	client := http.Client{Timeout: 500 * time.Millisecond, Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost/creation-status", nil)
	if err != nil {
		return unknown
	}
	resp, err := client.Do(req)
	if err != nil {
		return unknown
	}
	defer resp.Body.Close()
	var report CreationReport
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, maxHintBytes)).Decode(&report) != nil ||
		report.Live < 0 || report.Idle < 0 || report.Idle > report.Live {
		return unknown
	}
	switch report.Status {
	case "checked":
		if report.Idle == 0 || len(report.Projects) < len(cfg.Projects) ||
			len(report.Projects) > len(cfg.Projects) && !(cfg.UserPlugin && cfg.DiscoverProjects) {
			return unknown
		}
		for _, s := range report.Projects {
			if !checkState(s) && s != "mixed" {
				return unknown
			}
		}
	case "no_session", "busy", "disabled":
		if len(report.Projects) != 0 {
			return unknown
		}
	default:
		return unknown
	}
	return &report
}
